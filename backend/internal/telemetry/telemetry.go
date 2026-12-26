// Package telemetry is TraceAgent's observability of itself: OpenTelemetry
// metrics and logs, and the small internal dashboard built from them.
package telemetry

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	otelprom "go.opentelemetry.io/otel/exporters/prometheus"
	"go.opentelemetry.io/otel/metric"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
)

// Gauges are values read from other components at collection time.
type Gauges struct {
	QueueDepth, WSClients, WSDropped func() int64
	DBInUse, DBMax                   func() int64
}

// Telemetry records backend health.
type Telemetry struct {
	reg      *prometheus.Registry
	shutdown []func(context.Context) error

	httpDur, ingestDur, redactDur metric.Float64Histogram
	ingested, rejected, failed    metric.Int64Counter
	alerts                        metric.Int64Counter

	gauges             Gauges
	nIngest, nReject   atomic.Int64
	nFail, nAlert      atomic.Int64
	nCollectorDropped  atomic.Int64
	collectorDepth     sync.Map // emp id -> depthSample
	mu                 sync.Mutex
	httpLat, ingestLat []float64
	redactLat          []float64
	samples            []Sample
}

type depthSample struct {
	n  int64
	at time.Time
}

// Sample is one point on the internal dashboard.
type Sample struct {
	At             time.Time `json:"at"`
	Ingested       int64     `json:"ingested"`
	Rejected       int64     `json:"rejected"`
	Failed         int64     `json:"failed"`
	Alerts         int64     `json:"alerts"`
	HTTPP95        float64   `json:"http_p95_ms"`
	IngestP95      float64   `json:"ingest_p95_ms"`
	RedactP95      float64   `json:"redact_p95_ms"`
	QueueDepth     int64     `json:"queue_depth"`
	CollectorQueue int64     `json:"collector_queue_depth"`
	CollectorDrops int64     `json:"collector_dropped"`
	WSClients      int64     `json:"ws_clients"`
	WSDropped      int64     `json:"ws_dropped"`
	DBInUse        int64     `json:"db_in_use"`
	DBMax          int64     `json:"db_max"`
}

const (
	sampleEvery = 5 * time.Second
	keepSamples = 360 // 30 minutes
)

// New sets up metrics and structured logging. JSON logs always go to logOut;
// metrics and logs are also exported over OTLP when the standard
// OTEL_EXPORTER_OTLP_ENDPOINT variable is set.
func New(ctx context.Context, logOut io.Writer) (*Telemetry, error) {
	t := &Telemetry{reg: prometheus.NewRegistry()}
	res, err := resource.New(ctx, resource.WithFromEnv(), resource.WithAttributes(attribute.String("service.name", "traceagent-backend")))
	if err != nil {
		return nil, err
	}
	pe, err := otelprom.New(otelprom.WithRegisterer(t.reg))
	if err != nil {
		return nil, err
	}
	opts := []sdkmetric.Option{sdkmetric.WithResource(res), sdkmetric.WithReader(pe)}
	var h slog.Handler = slog.NewJSONHandler(logOut, nil)
	if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != "" {
		me, err := otlpmetrichttp.New(ctx)
		if err != nil {
			return nil, err
		}
		opts = append(opts, sdkmetric.WithReader(sdkmetric.NewPeriodicReader(me)))
		le, err := otlploghttp.New(ctx)
		if err != nil {
			return nil, err
		}
		lp := sdklog.NewLoggerProvider(sdklog.WithResource(res), sdklog.WithProcessor(sdklog.NewBatchProcessor(le)))
		t.shutdown = append(t.shutdown, lp.Shutdown)
		h = fanout{h, otelslog.NewHandler("traceagent", otelslog.WithLoggerProvider(lp))}
	}
	slog.SetDefault(slog.New(h))
	mp := sdkmetric.NewMeterProvider(opts...)
	t.shutdown = append(t.shutdown, mp.Shutdown)
	m := mp.Meter("traceagent")
	var errs []error
	hist := func(name, desc string) metric.Float64Histogram {
		x, err := m.Float64Histogram(name, metric.WithDescription(desc), metric.WithUnit("s"),
			metric.WithExplicitBucketBoundaries(.0001, .0005, .001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5))
		errs = append(errs, err)
		return x
	}
	count := func(name, desc string) metric.Int64Counter {
		x, err := m.Int64Counter(name, metric.WithDescription(desc))
		errs = append(errs, err)
		return x
	}
	t.httpDur = hist("http.server.request.duration", "HTTP request latency")
	t.ingestDur = hist("traceagent.ingest.duration", "Time to redact, classify, evaluate and store an event")
	t.redactDur = hist("traceagent.redaction.duration", "Time spent redacting an event")
	t.ingested = count("traceagent.events.ingested", "Events accepted")
	t.rejected = count("traceagent.events.rejected", "Malformed events rejected")
	t.failed = count("traceagent.events.store_failed", "Events that could not be stored")
	t.alerts = count("traceagent.alerts.raised", "Alerts raised")
	gauge := func(name, desc string, f func() int64) {
		_, err := m.Int64ObservableGauge(name, metric.WithDescription(desc), metric.WithInt64Callback(func(_ context.Context, o metric.Int64Observer) error {
			o.Observe(f())
			return nil
		}))
		errs = append(errs, err)
	}
	g := func(f func(Gauges) func() int64) func() int64 {
		return func() int64 {
			if fn := f(t.gauges); fn != nil {
				return fn()
			}
			return 0
		}
	}
	gauge("traceagent.queue.depth", "Changes waiting to be broadcast", g(func(x Gauges) func() int64 { return x.QueueDepth }))
	gauge("traceagent.collector.queue.depth", "Events waiting in collector queues, as last reported", t.collectorQueue)
	gauge("traceagent.collector.dropped", "Events dropped by collectors, as reported", t.nCollectorDropped.Load)
	gauge("traceagent.websocket.clients", "Connected dashboards", g(func(x Gauges) func() int64 { return x.WSClients }))
	gauge("traceagent.websocket.dropped", "Dashboards disconnected for falling behind", g(func(x Gauges) func() int64 { return x.WSDropped }))
	gauge("traceagent.db.connections.in_use", "Database connections in use", g(func(x Gauges) func() int64 { return x.DBInUse }))
	gauge("traceagent.db.connections.max", "Database connection limit", g(func(x Gauges) func() int64 { return x.DBMax }))
	return t, errors.Join(errs...)
}

// SetGauges connects the gauges. Call it before Run.
func (t *Telemetry) SetGauges(g Gauges) { t.gauges = g }

func (t *Telemetry) Shutdown(ctx context.Context) {
	for _, f := range t.shutdown {
		_ = f(ctx)
	}
}

func (t *Telemetry) observe(dst *[]float64, d time.Duration) {
	t.mu.Lock()
	if len(*dst) < 10000 {
		*dst = append(*dst, float64(d.Microseconds())/1000)
	}
	t.mu.Unlock()
}

func (t *Telemetry) HTTP(ctx context.Context, method, route string, status int, d time.Duration) {
	t.httpDur.Record(ctx, d.Seconds(), metric.WithAttributes(attribute.String("http.request.method", method),
		attribute.String("http.route", route), attribute.Int("http.response.status_code", status)))
	t.observe(&t.httpLat, d)
}

func (t *Telemetry) Ingested(ctx context.Context, typ string, d time.Duration) {
	t.ingested.Add(ctx, 1, metric.WithAttributes(attribute.String("type", typ)))
	t.ingestDur.Record(ctx, d.Seconds())
	t.nIngest.Add(1)
	t.observe(&t.ingestLat, d)
}

func (t *Telemetry) Redaction(ctx context.Context, d time.Duration) {
	t.redactDur.Record(ctx, d.Seconds())
	t.observe(&t.redactLat, d)
}

func (t *Telemetry) Rejected(ctx context.Context)    { t.rejected.Add(ctx, 1); t.nReject.Add(1) }
func (t *Telemetry) StoreFailed(ctx context.Context) { t.failed.Add(ctx, 1); t.nFail.Add(1) }
func (t *Telemetry) Alerted(ctx context.Context, rule string) {
	t.alerts.Add(ctx, 1, metric.WithAttributes(attribute.String("rule", rule)))
	t.nAlert.Add(1)
}

// CollectorReport records a collector's own queue depth and newly dropped events.
func (t *Telemetry) CollectorReport(emp string, depth, dropped int64) {
	t.collectorDepth.Store(emp, depthSample{depth, time.Now()})
	t.nCollectorDropped.Add(dropped)
}

func (t *Telemetry) collectorQueue() int64 {
	var n int64
	t.collectorDepth.Range(func(k, v any) bool {
		s := v.(depthSample)
		if time.Since(s.at) > 10*time.Minute {
			t.collectorDepth.Delete(k)
		} else {
			n += s.n
		}
		return true
	})
	return n
}

func p95(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	sort.Float64s(v)
	return v[(len(v)*95)/100]
}

// Run samples health for the internal dashboard until ctx ends.
func (t *Telemetry) Run(ctx context.Context) {
	tick := time.NewTicker(sampleEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			s := Sample{At: now.UTC(), Ingested: t.nIngest.Load(), Rejected: t.nReject.Load(), Failed: t.nFail.Load(), Alerts: t.nAlert.Load(),
				QueueDepth: t.gauges.QueueDepth(), WSClients: t.gauges.WSClients(), WSDropped: t.gauges.WSDropped(),
				DBInUse: t.gauges.DBInUse(), DBMax: t.gauges.DBMax(), CollectorQueue: t.collectorQueue(), CollectorDrops: t.nCollectorDropped.Load()}
			t.mu.Lock()
			s.HTTPP95, s.IngestP95, s.RedactP95 = p95(t.httpLat), p95(t.ingestLat), p95(t.redactLat)
			t.httpLat, t.ingestLat, t.redactLat = nil, nil, nil
			t.samples = append(t.samples, s)
			if len(t.samples) > keepSamples {
				t.samples = t.samples[len(t.samples)-keepSamples:]
			}
			t.mu.Unlock()
		}
	}
}

//go:embed internal.html
var page []byte

// Handler serves the internal dashboard, its data and Prometheus metrics. It
// is meant for a separate, non-public listener.
func (t *Telemetry) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(t.reg, promhttp.HandlerOpts{}))
	mux.HandleFunc("GET /samples", func(w http.ResponseWriter, _ *http.Request) {
		t.mu.Lock()
		s := append([]Sample{}, t.samples...)
		t.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(s)
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(page)
	})
	return mux
}

type fanout [2]slog.Handler

func (f fanout) Enabled(ctx context.Context, l slog.Level) bool {
	return f[0].Enabled(ctx, l) || f[1].Enabled(ctx, l)
}
func (f fanout) Handle(ctx context.Context, r slog.Record) error {
	return errors.Join(f[0].Handle(ctx, r.Clone()), f[1].Handle(ctx, r.Clone()))
}
func (f fanout) WithAttrs(a []slog.Attr) slog.Handler {
	return fanout{f[0].WithAttrs(a), f[1].WithAttrs(a)}
}
func (f fanout) WithGroup(n string) slog.Handler {
	return fanout{f[0].WithGroup(n), f[1].WithGroup(n)}
}
