package collector

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	collogs "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	common "go.opentelemetry.io/proto/otlp/common/v1"
	logs "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"traceagent/internal/event"
	"traceagent/internal/samples"
)

type backend struct {
	*httptest.Server
	mu     sync.Mutex
	events []event.Envelope
	status atomic.Int32 // response to /api/events; 0 accepts
	down   atomic.Bool
	drops  atomic.Int64
}

func newBackend(t *testing.T) *backend {
	b := &backend{}
	b.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if b.down.Load() {
			w.WriteHeader(503)
			return
		}
		switch r.URL.Path {
		case "/api/collector/config":
			fmt.Fprint(w, `{"consent":true,"redaction":{"custom":[{"name":"i","pattern":"ik_[0-9]+"}]}}`)
		case "/api/events":
			if s := b.status.Load(); s != 0 {
				w.WriteHeader(int(s))
				fmt.Fprint(w, `{"error":"consent_required"}`)
				return
			}
			var evs []event.Envelope
			if err := json.NewDecoder(r.Body).Decode(&evs); err != nil || r.Header.Get("Authorization") != "Bearer tok" {
				t.Error("bad request", err)
			}
			var n int64
			fmt.Sscan(r.Header.Get("X-TraceAgent-Dropped"), &n)
			b.drops.Add(n)
			b.mu.Lock()
			b.events = append(b.events, evs...)
			b.mu.Unlock()
			w.WriteHeader(202)
		}
	}))
	t.Cleanup(b.Close)
	return b
}

func (b *backend) count() int { b.mu.Lock(); defer b.mu.Unlock(); return len(b.events) }

func eventually(t *testing.T, what string, f func() bool) {
	t.Helper()
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if f() {
			return
		}
	}
	t.Fatal("timed out:", what)
}

func freeAddr(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func setupDir(t *testing.T, b *backend) (string, *Config) {
	dir := t.TempDir()
	c := &Config{Server: b.URL, Token: "tok", Hooks: true, OTLPHTTP: freeAddr(t), OTLPGRPC: freeAddr(t)}
	if err := c.Save(dir); err != nil {
		t.Fatal(err)
	}
	return dir, c
}

func run(t *testing.T, dir string) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = (&Agent{Dir: dir}).Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
}

func prompt(i int, text string) event.Envelope {
	e, _ := FromHook("prompt", []byte(`{"session_id":"s","prompt":`+string(must(json.Marshal(text)))+`}`), time.Now().Add(time.Duration(i)))
	return e
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func TestOfflineQueueKeepsOrder(t *testing.T) {
	b := newBackend(t)
	b.down.Store(true)
	dir, c := setupDir(t, b)
	run(t, dir)
	for i := range 120 {
		if err := Capture(dir, c, prompt(i, fmt.Sprint(i))); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(300 * time.Millisecond)
	if n, _ := NewQueue(dir).List(); len(n) != 120 {
		t.Fatalf("%d events queued while offline", len(n))
	}
	b.down.Store(false)
	eventually(t, "delivery after recovery", func() bool { return b.count() >= 120 })
	for i, e := range b.events {
		if e.Payload["prompt"] != fmt.Sprint(i) {
			t.Fatalf("event %d is %v", i, e.Payload["prompt"])
		}
	}
	eventually(t, "empty queue", func() bool { n, _ := NewQueue(dir).List(); return len(n) == 0 })
	if _, err := os.Stat(lockPath(dir)); err != nil {
		t.Fatal("no lock while running")
	}
	if err := (&Agent{Dir: dir}).Run(context.Background()); err != ErrRunning {
		t.Fatal("second agent:", err)
	}
}

func TestNoSecretsOnDiskAndPause(t *testing.T) {
	b := newBackend(t)
	dir, _ := setupDir(t, b)
	a := &Agent{Dir: dir, Client: http.DefaultClient}
	if err := a.sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	c := must(Load(dir))
	if err := Capture(dir, c, prompt(0, "use "+samples.FakeKey+" and ik_42")); err != nil {
		t.Fatal(err)
	}
	names := must(NewQueue(dir).List())
	raw := string(must(NewQueue(dir).Read(names[0])))
	if strings.Contains(raw, samples.FakeKey) || strings.Contains(raw, "ik_42") || !strings.Contains(raw, `"secret_found":true`) {
		t.Fatal(raw)
	}
	if st := must(os.Stat(filepath.Join(dir, "queue", names[0]))); st.Mode().Perm() != 0o600 {
		t.Fatal(st.Mode())
	}
	c.Paused = true
	if err := Capture(dir, c, prompt(1, "x")); err != nil || len(must(NewQueue(dir).List())) != 1 {
		t.Fatal("recorded while paused")
	}
}

func TestResponses(t *testing.T) {
	b := newBackend(t)
	dir, c := setupDir(t, b)
	a := &Agent{Dir: dir, Client: http.DefaultClient}
	q := NewQueue(dir)
	for _, x := range []struct {
		status int32
		left   int
	}{{401, 1}, {500, 1}, {400, 0}, {403, 0}} {
		q.Remove(must(q.List()))
		_ = Capture(dir, c, prompt(0, "x"))
		b.status.Store(x.status)
		err := a.deliver(context.Background(), q, must(q.List()))
		if n := len(must(q.List())); n != x.left || (err != nil) != (x.left == 1) {
			t.Errorf("status %d: %d left, err %v", x.status, n, err)
		}
	}
	b.status.Store(0)
	q.addDropped(3)
	_ = Capture(dir, c, prompt(0, "x"))
	if err := a.deliver(context.Background(), q, must(q.List())); err != nil || b.drops.Load() != 3 || q.Dropped() != 0 {
		t.Error("dropped count not reported", err)
	}
}

func TestReceiverOverGRPC(t *testing.T) {
	b := newBackend(t)
	dir, c := setupDir(t, b)
	run(t, dir)
	conn := must(grpc.NewClient(c.OTLPGRPC, grpc.WithTransportCredentials(insecure.NewCredentials())))
	defer conn.Close()
	kv := func(k, v string) *common.KeyValue {
		return &common.KeyValue{Key: k, Value: &common.AnyValue{Value: &common.AnyValue_StringValue{StringValue: v}}}
	}
	rec := func(n string, extra ...*common.KeyValue) *logs.LogRecord {
		return &logs.LogRecord{TimeUnixNano: uint64(time.Now().UnixNano()), Attributes: append(extra, kv("event.name", n), kv("session.id", "s"))}
	}
	req := &collogs.ExportLogsServiceRequest{ResourceLogs: []*logs.ResourceLogs{{ScopeLogs: []*logs.ScopeLogs{{LogRecords: []*logs.LogRecord{
		rec("claude_code.user_prompt", kv("prompt", "hi")), // the hook records this one
		rec("claude_code.api_request", kv("model", "m"), kv("input_tokens", "7"), kv("query_source", "agent:x")),
		rec("gemini_cli.user_prompt", kv("prompt", "hi")),
	}}}}}}
	if _, err := collogs.NewLogsServiceClient(conn).Export(context.Background(), req, grpc.WaitForReady(true)); err != nil {
		t.Fatal(err)
	}
	eventually(t, "two events", func() bool { return b.count() == 2 })
	for _, e := range b.events {
		if e.Event == "request" && (e.Model != "" || e.Payload["input_tokens"] != 7.0) {
			t.Errorf("%+v", e)
		}
	}
}

func TestHookKeepsOnlyWhatIsShown(t *testing.T) {
	e, err := FromHook("tool_result", []byte(`{"session_id":"s","agent_id":"a","model":"haiku","tool_name":"Read","tool_input":{"file_path":"/a"},
		"tool_response":{"type":"text","file":{"content":"private contents"},"stdout":"private output"}}`), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	j := string(must(json.Marshal(e)))
	if strings.Contains(j, "private") || !strings.Contains(j, `"size":16`) || e.Model != "" {
		t.Fatal(j)
	}
	e, _ = FromHook("tool_result", []byte(`{"session_id":"s","tool_name":"Edit","tool_input":{},"tool_response":{"originalFile":"private","structuredPatch":[{"oldStart":3,"newStart":3,"lines":["-a","+b"]}]}}`), time.Now())
	if j = string(must(json.Marshal(e))); strings.Contains(j, "private") || !strings.Contains(j, `"text":"-a\n+b"`) {
		t.Fatal(j)
	}
	if _, err := FromHook("prompt", []byte("{"), time.Now()); err == nil {
		t.Fatal("accepted bad JSON")
	}
}

func TestClaudeSettingsRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "settings.json")
	orig := `{"env":{"FOO":"1"},"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"mine.sh"}]}]},"model":"opus","n":12345678901234567890}`
	if err := os.WriteFile(p, []byte(orig), 0o640); err != nil {
		t.Fatal(err)
	}
	for range 2 { // running setup again must not duplicate hooks
		if ok, err := ConfigureClaude(p, "/opt/my tools/traceagent-collector", "127.0.0.1:4318"); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	got := string(must(os.ReadFile(p)))
	if strings.Count(got, "traceagent-collector") != len(claudeHooks) || !strings.Contains(got, "mine.sh") || !strings.Contains(got, `'/opt/my tools/traceagent-collector' --event prompt`) || !strings.Contains(got, "12345678901234567890") {
		t.Fatal(got)
	}
	if must(os.Stat(p)).Mode().Perm() != 0o640 {
		t.Fatal("permissions changed")
	}
	if err := UnconfigureClaude(p, "127.0.0.1:4318"); err != nil {
		t.Fatal(err)
	}
	var a, b any
	_ = json.Unmarshal([]byte(orig), &a)
	_ = json.Unmarshal(must(os.ReadFile(p)), &b)
	if fmt.Sprint(a) != fmt.Sprint(b) {
		t.Fatalf("not restored: %v", b)
	}
	_ = os.WriteFile(p, []byte(`{"env":{"OTEL_EXPORTER_OTLP_ENDPOINT":"http://corp"}}`), 0o600)
	if ok, err := ConfigureClaude(p, "/x/traceagent-collector", "127.0.0.1:4318"); err != nil || ok || !strings.Contains(string(must(os.ReadFile(p))), "http://corp") {
		t.Fatal("replaced the user's telemetry destination", err)
	}
	_ = os.WriteFile(p, []byte(`{broken`), 0o600)
	if _, err := ConfigureClaude(p, "/x/traceagent-collector", ""); err == nil || string(must(os.ReadFile(p))) != "{broken" {
		t.Fatal("damaged settings were overwritten")
	}
}

func TestCheckServer(t *testing.T) {
	for in, ok := range map[string]bool{"https://a.example/": true, "http://localhost:8080": true, "http://127.0.0.1:1": true, "http://a.example": false, "ftp://x": false, "a.example": false} {
		if _, err := CheckServer(in, false); (err == nil) != ok {
			t.Errorf("%s: %v", in, err)
		}
	}
	if _, err := CheckServer("http://10.0.0.2", true); err != nil {
		t.Error(err)
	}
}
