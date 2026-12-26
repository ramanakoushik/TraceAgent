package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	collogs "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	colmetrics "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	coltrace "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"
	_ "google.golang.org/grpc/encoding/gzip"

	"traceagent/internal/event"
	"traceagent/internal/otlp"
	"traceagent/internal/redact"
)

const (
	batchSize   = 50
	pollEvery   = 50 * time.Millisecond
	refreshConf = 5 * time.Minute
	minBackoff  = 500 * time.Millisecond
	maxBackoff  = time.Minute
)

// Capture redacts an event and queues it. Nothing is recorded while paused.
func Capture(dir string, c *Config, e event.Envelope) error {
	if c.Paused {
		return nil
	}
	r, err := redact.New(c.Redaction, nil)
	if err != nil { // a pattern this version cannot compile must not disable redaction
		if r, err = redact.New(redact.Config{}, nil); err != nil {
			return err
		}
	}
	return NewQueue(dir).Push(r.Redact(e))
}

// httpClient never follows redirects: a redirect could carry the token elsewhere.
func httpClient(d time.Duration) *http.Client {
	return &http.Client{Timeout: d, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// Agent is the background process: it delivers the queue and receives
// OpenTelemetry from tools on this machine.
type Agent struct {
	Dir      string
	IdleExit time.Duration // 0 runs until stopped
	Client   *http.Client

	mu   sync.Mutex
	last time.Time
}

// ErrRunning means another agent already serves this configuration.
var ErrRunning = errors.New("the collector is already running")

func (a *Agent) touch() { a.mu.Lock(); a.last = time.Now(); a.mu.Unlock() }

func (a *Agent) idle() time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	return time.Since(a.last)
}

// Run serves until ctx ends or the agent has been idle for IdleExit.
func (a *Agent) Run(ctx context.Context) error {
	cfg, err := Load(a.Dir)
	if err != nil {
		return err
	}
	if a.Client == nil {
		a.Client = httpClient(30 * time.Second)
	}
	for {
		l, ok := acquire(a.Dir)
		if !ok {
			return ErrRunning
		}
		a.touch()
		err := a.serve(ctx, cfg, l)
		l.release()
		if err != nil || ctx.Err() != nil {
			return err
		}
		// A hook may have queued an event after the last look but before the lock
		// was released, and so not started a new agent.
		if names, _ := NewQueue(a.Dir).List(); len(names) == 0 {
			return nil
		}
	}
}

func (a *Agent) serve(ctx context.Context, cfg *Config, l *lock) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := a.listen(cfg)
	defer stop()
	go func() {
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if !l.refresh() {
					cancel() // another agent took over
					return
				}
			}
		}
	}()

	q := NewQueue(a.Dir)
	backoff := time.Duration(0)
	var synced time.Time
	for ctx.Err() == nil {
		if time.Since(synced) > refreshConf { // also the health check before a session starts
			if err := a.sync(ctx); err == nil {
				synced = time.Now()
			} else {
				synced = time.Now().Add(-refreshConf + 30*time.Second)
				slog.Warn("could not refresh settings", "error", err)
			}
		}
		names, err := q.List()
		if err != nil {
			return err
		}
		if len(names) == 0 {
			if a.IdleExit > 0 && a.idle() > a.IdleExit {
				return nil
			}
			if a.idle() > 30*time.Second { // quiet: look less often
				sleep(ctx, 5*pollEvery)
			} else {
				sleep(ctx, pollEvery)
			}
			continue
		}
		a.touch()
		names = q.Trim(names)
		err = a.deliver(ctx, q, names)
		if err == nil {
			backoff = 0
			continue
		}
		backoff = min(max(backoff*2, minBackoff), maxBackoff)
		slog.Warn("delivery failed, will retry", "error", err, "queued", len(names), "retry_in", backoff.String())
		sleep(ctx, backoff)
		for ctx.Err() == nil && !a.healthy(ctx) { // flush only once the backend is back
			if names, _ := q.List(); len(names) > maxQueued {
				q.Trim(names)
			}
			sleep(ctx, backoff)
			backoff = min(backoff*2, maxBackoff)
		}
	}
	return nil
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

func (a *Agent) request(ctx context.Context, method, path string, body []byte) (*http.Request, error) {
	c, err := Load(a.Dir) // re-read, so a new token takes effect at once
	if err != nil {
		return nil, err
	}
	r, err := http.NewRequestWithContext(ctx, method, c.Server+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Authorization", "Bearer "+c.Token)
	r.Header.Set("Content-Type", "application/json")
	return r, nil
}

func (a *Agent) healthy(ctx context.Context) bool {
	r, err := a.request(ctx, http.MethodGet, "/healthz", nil)
	if err != nil {
		return false
	}
	r.Header.Del("Authorization")
	res, err := a.Client.Do(r)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	return res.StatusCode == http.StatusOK
}

type remoteConfig struct {
	Consent   bool          `json:"consent"`
	Redaction redact.Config `json:"redaction"`
	Name      string        `json:"name"`
	OrgName   string        `json:"org_name"`
	ExpiresAt time.Time     `json:"token_expires_at"`
}

func (a *Agent) fetchConfig(ctx context.Context) (*remoteConfig, error) {
	r, err := a.request(ctx, http.MethodGet, "/api/collector/config", nil)
	if err != nil {
		return nil, err
	}
	res, err := a.Client.Do(r)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return nil, errors.New("the server rejected your token: it is wrong, expired or replaced")
	default:
		return nil, fmt.Errorf("the server answered %d", res.StatusCode)
	}
	var rc remoteConfig
	return &rc, json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&rc)
}

func (a *Agent) sync(ctx context.Context) error {
	rc, err := a.fetchConfig(ctx)
	if err != nil {
		return err
	}
	return update(a.Dir, func(c *Config) { c.Redaction = rc.Redaction })
}

// deliver sends the oldest batch. Files are removed only after the backend
// has stored their events.
func (a *Agent) deliver(ctx context.Context, q Queue, names []string) error {
	depth := len(names)
	names = names[:min(len(names), batchSize)]
	var batch []json.RawMessage
	size := 0
	sent := names[:0:0]
	for _, n := range names {
		b, err := q.Read(n)
		if err != nil {
			q.Remove([]string{n})
			q.addDropped(1)
			continue
		}
		if size += len(b); size > 8<<20 && len(batch) > 0 {
			break
		}
		batch, sent = append(batch, b), append(sent, n)
	}
	if len(batch) == 0 {
		return nil
	}
	body, err := json.Marshal(batch)
	if err != nil {
		return err
	}
	r, err := a.request(ctx, http.MethodPost, "/api/events", body)
	if err != nil {
		return err
	}
	dropped := q.Dropped()
	r.Header.Set("X-TraceAgent-Queue-Depth", strconv.Itoa(depth-len(sent)))
	r.Header.Set("X-TraceAgent-Dropped", strconv.FormatInt(dropped, 10))
	res, err := a.Client.Do(r)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	switch {
	case res.StatusCode == http.StatusAccepted:
		if bytes.Contains(msg, []byte(`"error"`)) {
			slog.Warn("some events were rejected", "response", string(msg))
		}
	case res.StatusCode == http.StatusBadRequest || res.StatusCode == http.StatusRequestEntityTooLarge:
		slog.Warn("events rejected as malformed", "response", string(msg)) // retrying cannot help
	case res.StatusCode == http.StatusForbidden && bytes.Contains(msg, []byte("consent_required")):
		slog.Warn("recording consent was withdrawn; discarding queued events")
	default:
		return fmt.Errorf("the server answered %d", res.StatusCode)
	}
	q.Remove(sent)
	if dropped > 0 {
		q.addDropped(-dropped)
	}
	return nil
}

// --- OpenTelemetry receiver ---

func (a *Agent) listen(cfg *Config) (stop func()) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/logs", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, otlp.MaxBody)
		req, isJSON, err := otlp.ReadLogs(r)
		if err != nil {
			code := http.StatusBadRequest
			if errors.Is(err, otlp.ErrMediaType) {
				code = http.StatusUnsupportedMediaType
			}
			http.Error(w, err.Error(), code)
			return
		}
		if err := a.receive(req); err != nil {
			http.Error(w, "could not queue events", http.StatusServiceUnavailable)
			return
		}
		otlp.WriteOK(w, isJSON)
	})
	ignore := func(w http.ResponseWriter, r *http.Request) {
		a.touch()
		otlp.WriteOK(w, strings.HasPrefix(r.Header.Get("Content-Type"), "application/json"))
	}
	mux.HandleFunc("POST /v1/metrics", ignore)
	mux.HandleFunc("POST /v1/traces", ignore)
	hs := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second}
	if ln, err := listenLoopback(cfg.OTLPHTTP); err != nil {
		slog.Warn("OTLP over HTTP is unavailable", "addr", cfg.OTLPHTTP, "error", err)
	} else {
		go hs.Serve(ln)
	}
	gs := grpc.NewServer(grpc.MaxRecvMsgSize(otlp.MaxBody))
	collogs.RegisterLogsServiceServer(gs, logsServer{a: a})
	colmetrics.RegisterMetricsServiceServer(gs, metricsServer{})
	coltrace.RegisterTraceServiceServer(gs, traceServer{})
	if ln, err := listenLoopback(cfg.OTLPGRPC); err != nil {
		slog.Warn("OTLP over gRPC is unavailable", "addr", cfg.OTLPGRPC, "error", err)
	} else {
		go gs.Serve(ln)
	}
	return func() { hs.Close(); gs.Stop() }
}

func listenLoopback(addr string) (net.Listener, error) {
	h, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if ip := net.ParseIP(h); ip == nil || !ip.IsLoopback() {
		return nil, errors.New("the receiver only listens on a loopback address")
	}
	return net.Listen("tcp", addr)
}

func (a *Agent) receive(req *collogs.ExportLogsServiceRequest) error {
	a.touch()
	c, err := Load(a.Dir)
	if err != nil {
		return err
	}
	for _, e := range otlp.Convert(req, time.Now().UTC()) {
		if e.Tool == "Claude Code" && c.Hooks && e.Event != event.KindRequest {
			continue // hooks already recorded it, in more detail
		}
		if err := Capture(a.Dir, c, e); err != nil {
			return err
		}
	}
	return nil
}

type logsServer struct {
	collogs.UnimplementedLogsServiceServer
	a *Agent
}

func (s logsServer) Export(_ context.Context, r *collogs.ExportLogsServiceRequest) (*collogs.ExportLogsServiceResponse, error) {
	return &collogs.ExportLogsServiceResponse{}, s.a.receive(r)
}

type metricsServer struct {
	colmetrics.UnimplementedMetricsServiceServer
}

func (metricsServer) Export(context.Context, *colmetrics.ExportMetricsServiceRequest) (*colmetrics.ExportMetricsServiceResponse, error) {
	return &colmetrics.ExportMetricsServiceResponse{}, nil
}

type traceServer struct {
	coltrace.UnimplementedTraceServiceServer
}

func (traceServer) Export(context.Context, *coltrace.ExportTraceServiceRequest) (*coltrace.ExportTraceServiceResponse, error) {
	return &coltrace.ExportTraceServiceResponse{}, nil
}

// LogFile is where the background agent writes its log.
func LogFile(dir string) string { return filepath.Join(dir, "agent.log") }
