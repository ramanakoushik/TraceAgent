// Command server is the TraceAgent backend.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata"

	"traceagent/internal/api"
	"traceagent/internal/hub"
	"traceagent/internal/ingest"
	"traceagent/internal/redact"
	"traceagent/internal/store"
	"traceagent/internal/telemetry"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	switch {
	case len(os.Args) < 2:
		err = serve(ctx)
	case os.Args[1] == "healthcheck":
		err = healthcheck()
	case os.Args[1] == "employers":
		err = employers(ctx)
	case os.Args[1] == "reissue-token" && len(os.Args) == 3:
		err = reissue(ctx, os.Args[2])
	default:
		err = errors.New("usage: traceagent-server [healthcheck | employers | reissue-token <employee id>]")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envBool(k string, def bool) (bool, error) {
	v := os.Getenv(k)
	if v == "" {
		return def, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("%s must be true or false", k)
	}
	return b, nil
}

func envInt(k string, def int) (int, error) {
	v := os.Getenv(k)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%s must be a positive whole number", k)
	}
	return n, nil
}

func tokenTTL() (time.Duration, error) {
	d, err := envInt("TOKEN_TTL_DAYS", 90)
	return time.Duration(d) * 24 * time.Hour, err
}

func open(ctx context.Context) (*store.Store, error) {
	u := os.Getenv("DATABASE_URL")
	if u == "" {
		return nil, errors.New("DATABASE_URL is required")
	}
	return store.Open(ctx, u, 60*time.Second)
}

func serve(ctx context.Context) error {
	public := strings.TrimRight(env("PUBLIC_URL", "http://localhost:8080"), "/")
	pu, err := url.Parse(public)
	if err != nil || pu.Host == "" || (pu.Scheme != "http" && pu.Scheme != "https") {
		return errors.New("PUBLIC_URL must be an http or https address")
	}
	cfg := api.Config{PublicURL: public, SecureCookie: pu.Scheme == "https", DownloadsDir: os.Getenv("DOWNLOADS_DIR")}
	for _, o := range strings.Split(env("ALLOWED_ORIGINS", "http://localhost:3000"), ",") {
		if o = strings.TrimSpace(o); o == "*" {
			return errors.New("ALLOWED_ORIGINS must list exact origins, not *")
		} else if o != "" {
			cfg.Origins = append(cfg.Origins, o)
		}
	}
	if cfg.TrustProxy, err = envBool("TRUST_PROXY", false); err != nil {
		return err
	}
	if cfg.AllowSignup, err = envBool("ALLOW_SIGNUP", true); err != nil {
		return err
	}
	if cfg.TokenTTL, err = tokenTTL(); err != nil {
		return err
	}
	idle, err := envInt("SESSION_IDLE_MINUTES", 30)
	if err != nil {
		return err
	}
	var extra []redact.Pattern
	if v := os.Getenv("REDACTION_PATTERNS"); v != "" {
		if err := json.Unmarshal([]byte(v), &extra); err != nil {
			return errors.New(`REDACTION_PATTERNS must be JSON like [{"name":"Internal key","pattern":"ik_[a-z0-9]{20}"}]`)
		}
		if err := (redact.Config{Custom: extra}).Validate(); err != nil {
			return fmt.Errorf("REDACTION_PATTERNS: %w", err)
		}
	}

	tel, err := telemetry.New(ctx, os.Stdout)
	if err != nil {
		return err
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		tel.Shutdown(c)
	}()
	st, err := open(ctx)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		return err
	}
	h := hub.New(st)
	tel.SetGauges(telemetry.Gauges{QueueDepth: h.QueueDepth, WSClients: h.Clients, WSDropped: h.Dropped,
		DBInUse: func() int64 { return int64(st.Pool.Stat().AcquiredConns()) }, DBMax: func() int64 { return int64(st.Pool.Stat().MaxConns()) }})
	go tel.Run(ctx)
	go h.Run(ctx)
	go closeIdle(ctx, st, time.Duration(idle)*time.Minute)

	srv := &http.Server{Addr: env("LISTEN_ADDR", ":8080"), Handler: api.New(cfg, st, ingest.New(st, tel, extra), h, tel).Handler(),
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 60 * time.Second, WriteTimeout: 60 * time.Second, IdleTimeout: 120 * time.Second}
	internal := &http.Server{Addr: env("INTERNAL_ADDR", ":9090"), Handler: tel.Handler(), ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 2)
	cert, key := os.Getenv("TLS_CERT_FILE"), os.Getenv("TLS_KEY_FILE")
	go func() {
		if cert != "" && key != "" {
			errc <- srv.ListenAndServeTLS(cert, key)
		} else {
			errc <- srv.ListenAndServe()
		}
	}()
	go func() { errc <- internal.ListenAndServe() }()
	slog.Info("backend started", "addr", srv.Addr, "internal_addr", internal.Addr, "public_url", public)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	slog.Info("shutting down")
	c, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = internal.Shutdown(c)
	return srv.Shutdown(c)
}

func closeIdle(ctx context.Context, st *store.Store, idle time.Duration) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		if n, err := st.CloseIdle(ctx, time.Now().Add(-idle)); err != nil && ctx.Err() == nil {
			slog.Error("close idle sessions", "error", err)
		} else if n > 0 {
			slog.Info("closed idle sessions", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func healthcheck() error {
	addr := env("LISTEN_ADDR", ":8080")
	scheme := "http"
	if os.Getenv("TLS_CERT_FILE") != "" {
		return nil // the certificate names the public host, not loopback
	}
	c := http.Client{Timeout: 3 * time.Second}
	r, err := c.Get(scheme + "://127.0.0.1" + addr[strings.LastIndexByte(addr, ':'):] + "/healthz")
	if err != nil {
		return err
	}
	defer r.Body.Close()
	_, _ = io.Copy(io.Discard, r.Body)
	if r.StatusCode != http.StatusOK {
		return fmt.Errorf("health check returned %d", r.StatusCode)
	}
	return nil
}

// employers and reissue let the server's operator recover an employer who lost
// their token; nobody else in the organization can.
func employers(ctx context.Context) error {
	st, err := open(ctx)
	if err != nil {
		return err
	}
	defer st.Close()
	l, err := st.AllEmployers(ctx)
	if err != nil {
		return err
	}
	for _, e := range l {
		fmt.Printf("%s  %s  (%s)\n", e.ID, e.Name, e.OrgName)
	}
	return nil
}

func reissue(ctx context.Context, id string) error {
	st, err := open(ctx)
	if err != nil {
		return err
	}
	defer st.Close()
	e, err := st.EmployeeByID(ctx, id)
	if err != nil {
		return err
	}
	ttl, err := tokenTTL()
	if err != nil {
		return err
	}
	tok, hash := api.NewToken()
	if err := st.SetToken(ctx, e.ID, hash, time.Now().Add(ttl)); err != nil {
		return err
	}
	fmt.Printf("New token for %s (%s), shown once:\n%s\n", e.Name, e.OrgName, tok)
	return nil
}
