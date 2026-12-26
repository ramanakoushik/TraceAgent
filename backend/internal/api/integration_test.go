package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"

	"traceagent/internal/event"
	"traceagent/internal/hub"
	"traceagent/internal/ingest"
	"traceagent/internal/samples"
	"traceagent/internal/store"
	"traceagent/internal/telemetry"
)

// These tests need PostgreSQL. Set TEST_DATABASE_URL to an empty database.
type env struct {
	t   *testing.T
	url string
	st  *store.Store
}

func start(t *testing.T) *env {
	t.Helper()
	db := os.Getenv("TEST_DATABASE_URL")
	if db == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithCancel(context.Background())
	st, err := store.Open(ctx, db, 20*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	tel, err := telemetry.New(ctx, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	h := hub.New(st)
	go h.Run(ctx)
	s := New(Config{Origins: []string{"http://localhost:3000"}, PublicURL: "http://x", AllowSignup: true, TokenTTL: time.Hour}, st, ingest.New(st, tel, nil), h, tel)
	s.limit.max, s.limit.rate = 1e6, 1e6
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() { cancel(); srv.Close(); st.Close() })
	return &env{t, srv.URL, st}
}

type user struct {
	*env
	Token    string         `json:"token"`
	Employee store.Employee `json:"employee"`
}

func (e *env) call(tok, method, path string, in any, want int, out any) {
	e.t.Helper()
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	r, _ := http.NewRequest(method, e.url+path, body)
	r.Header.Set("Authorization", "Bearer "+tok)
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != want {
		e.t.Fatalf("%s %s: got %d, want %d: %s", method, path, res.StatusCode, want, b)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			e.t.Fatalf("%s: %v: %s", path, err, b)
		}
	}
}

func (e *env) org() *user {
	u := &user{env: e}
	e.call("", "POST", "/api/orgs", map[string]any{"org_name": "Acme", "name": "Boss", "consent": true}, 201, u)
	return u
}

func (u *user) join(name string) *user {
	n := &user{env: u.env}
	u.call("", "POST", "/api/orgs/join", map[string]any{"org_id": u.Employee.OrgID, "name": name, "consent": true}, 201, n)
	return n
}

func (u *user) do(method, path string, in any, want int, out any) {
	u.t.Helper()
	u.call(u.Token, method, path, in, want, out)
}

func (u *user) send(sid, kind string, at time.Time, model string, p map[string]any) string {
	u.t.Helper()
	id := uuid.NewString()
	u.do("POST", "/api/events", event.Envelope{EventID: id, SessionID: sid, Tool: "Claude Code", Event: kind, OccurredAt: at, Cwd: "/w/shop", Model: model, Payload: p}, 202, nil)
	return id
}

func (u *user) events(sid string) []store.Event {
	u.t.Helper()
	var out struct{ Events []store.Event }
	u.do("GET", "/api/sessions/"+sid+"/events", nil, 200, &out)
	return out.Events
}

func (u *user) sessions(q string) []store.Session {
	u.t.Helper()
	var out struct {
		Sessions []store.Session
		Total    int
	}
	u.do("GET", "/api/sessions"+q, nil, 200, &out)
	if out.Total != len(out.Sessions) {
		u.t.Fatalf("total %d, listed %d", out.Total, len(out.Sessions))
	}
	return out.Sessions
}

func (u *user) alerts(q string) []store.Alert {
	u.t.Helper()
	var out struct{ Alerts []store.Alert }
	u.do("GET", "/api/alerts"+q, nil, 200, &out)
	return out.Alerts
}

func bash(id, cmd string) map[string]any {
	return map[string]any{"tool_name": "Bash", "tool_use_id": id, "tool_input": map[string]any{"command": cmd}}
}

// IT-01, IT-04, IT-05 and tenant isolation.
func TestVisibility(t *testing.T) {
	e := start(t)
	boss, other := e.org(), e.org()
	ann, bob := boss.join("Ann"), boss.join("Bob")
	a, b := uuid.NewString(), uuid.NewString()
	now := time.Now()
	ann.send(a, "prompt", now, "", map[string]any{"prompt": "Add the wishlist"})
	bob.send(b, "tool", now, "", bash("t", "rm -rf /"))
	if s := ann.sessions(""); len(s) != 1 || s[0].ID != a || s[0].Title != "Add the wishlist" || s[0].Project != "shop" || s[0].Developer != "Ann" {
		t.Fatalf("%+v", s)
	}
	if s := boss.sessions(""); len(s) != 2 {
		t.Fatalf("employer sees %d sessions", len(s))
	}
	if len(other.sessions("")) != 0 || len(other.alerts("")) != 0 || len(ann.alerts("")) != 0 || len(bob.alerts("")) != 1 {
		t.Fatal("data crossed a boundary")
	}
	id := boss.alerts("")[0].ID
	for _, u := range []*user{ann, other} {
		u.do("GET", "/api/sessions/"+b, nil, 404, nil)
		u.do("GET", "/api/sessions/"+b+"/events", nil, 404, nil)
		u.do("PUT", "/api/sessions/"+b+"/star", nil, 404, nil)
	}
	other.do("PATCH", "/api/alerts/"+id, map[string]string{"status": "resolved"}, 404, nil)
	other.do("PATCH", "/api/employees/"+ann.Employee.ID, map[string]string{"status": "disabled"}, 404, nil)
	other.do("POST", "/api/employees/"+ann.Employee.ID+"/token", nil, 404, nil)
	for _, p := range []string{"/api/employees", "/api/analytics", "/api/settings/rules", "/api/settings/redaction"} {
		bob.do("GET", p, nil, 403, nil)
	}
	bob.do("PATCH", "/api/alerts/"+id, map[string]string{"status": "resolved"}, 403, nil)
	// Nobody can add to a session that is not theirs.
	ann.do("POST", "/api/events", event.Envelope{EventID: uuid.NewString(), SessionID: b, Tool: "x", Event: "prompt", OccurredAt: now}, 400, nil)
	if n := len(boss.events(b)); n != 1 { // nothing was added
		t.Fatalf("%d events", n)
	}
	for _, q := range []string{"?q=wishlist", "?q=ann", "?risk=safe", "?emp_id=" + ann.Employee.ID, "?q=shop&risk=safe"} {
		if s := boss.sessions(q); len(s) != 1 || s[0].ID != a {
			t.Errorf("%s: %+v", q, s)
		}
	}
	bob.send(b, "tool", now, "", map[string]any{"tool_name": "Edit", "tool_input": map[string]any{"file_path": "a.ts", "new_string": `await db.users.findMany("<x>")`}})
	for _, q := range []string{"findmany", "users.find", "many(%22%3Cx%3E%22)"} {
		if s := boss.sessions("?q=" + q); len(s) != 1 || s[0].ID != b {
			t.Errorf("code search %s: %+v", q, s)
		}
	}
	if len(boss.sessions("?q=tool_input")) != 0 || len(boss.sessions("?q=file_path")) != 0 {
		t.Error("search matched field names")
	}
	if len(boss.sessions("?q=%25")) != 0 {
		t.Error("a wildcard was not escaped")
	}
	boss.do("PUT", "/api/sessions/"+a+"/star", nil, 204, nil)
	if len(boss.sessions("?starred=true")) != 1 || len(ann.sessions("?starred=true")) != 0 {
		t.Error("stars are personal")
	}
	var sum store.SessionSummary
	boss.do("GET", "/api/sessions/summary", nil, 200, &sum)
	if sum.Recorded != 2 || sum.Starred != 1 || sum.Ongoing != 2 || sum.Events != 3 {
		t.Errorf("%+v", sum)
	}
}

// IT-02, IT-03: risky events alert live, and employees get only their own.
func TestLive(t *testing.T) {
	e := start(t)
	boss := e.org()
	ann, bob := boss.join("Ann"), boss.join("Bob")
	dial := func(u *user) chan string {
		c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(e.url, "http")+"/ws", http.Header{"Authorization": {"Bearer " + u.Token}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		ch := make(chan string, 20)
		go func() {
			for {
				var m struct{ Type string }
				if c.ReadJSON(&m) != nil {
					return
				}
				if m.Type != "resync" {
					ch <- m.Type
				}
			}
		}()
		return ch
	}
	bc, ac, oc := dial(boss), dial(ann), dial(bob)
	time.Sleep(200 * time.Millisecond) // let the database listener start
	ann.send(uuid.NewString(), "tool", time.Now(), "", map[string]any{"tool_name": "Read", "tool_input": map[string]any{"file_path": ".env"}})
	for _, c := range []chan string{bc, ac} {
		for _, want := range []string{"alert", "event", "session"} {
			select {
			case got := <-c:
				if got != want {
					t.Fatalf("got %s, want %s", got, want)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("no live", want)
			}
		}
	}
	select {
	case m := <-oc:
		t.Fatal("another employee received", m)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestSecretsNeverStored(t *testing.T) {
	e := start(t)
	u := e.org()
	sid := uuid.NewString()
	u.send(sid, "prompt", time.Now(), "", map[string]any{"prompt": "use " + samples.FakeKey})
	u.send(sid, "tool", time.Now(), "", map[string]any{"tool_name": "x", "tool_input": map[string]any{"password": "opensesame", "y": []string{samples.FakeKey}}})
	var n int
	if err := e.st.Pool.QueryRow(context.Background(), `SELECT (SELECT count(*) FROM events e WHERE e::text LIKE '%'||$1||'%' OR e::text LIKE '%opensesame%')
		+ (SELECT count(*) FROM sessions s WHERE s::text LIKE '%'||$1||'%') + (SELECT count(*) FROM alerts a WHERE a::text LIKE '%'||$1||'%')`, samples.FakeKey).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if s := u.sessions("")[0]; s.Risk != "critical" || s.Title != "use [REDACTED]" {
		t.Fatalf("%+v", s)
	}
}

func TestToolCallsMerge(t *testing.T) {
	e := start(t)
	u := e.org()
	now := time.Now().Add(-time.Minute)
	for name, order := range map[string][]string{"in order": {"tool", "tool_error"}, "reversed": {"tool_error", "tool"}} {
		sid := uuid.NewString()
		for _, k := range order {
			p := bash("t1", "rm -rf x")
			at := now
			if k == "tool_error" {
				p["error"], p["duration_ms"], at = "Exit code 2", 50, now.Add(time.Second)
			}
			u.send(sid, k, at, "", p)
		}
		ev := u.events(sid)
		if len(ev) != 1 || ev[0].Payload["status"] != "error" || ev[0].Payload["exit_code"] != 2.0 || ev[0].Payload["duration_ms"] != 50.0 || !ev[0].RiskFlag || ev[0].Alert == nil || ev[0].OccurredAt.Sub(now).Abs() > time.Millisecond {
			t.Errorf("%s: %+v", name, ev)
		}
	}
	if n := len(u.alerts("")); n != 2 {
		t.Errorf("%d alerts, want one per call", n)
	}
}

func TestRetriesAreIgnored(t *testing.T) {
	u := start(t).org()
	ev := event.Envelope{EventID: uuid.NewString(), SessionID: uuid.NewString(), Tool: "x", Event: "prompt", OccurredAt: time.Now(), Payload: map[string]any{"prompt": "a"}}
	u.do("POST", "/api/events", []event.Envelope{ev, ev}, 202, nil)
	u.do("POST", "/api/events", ev, 202, nil)
	if n := len(u.events(ev.SessionID)); n != 1 || u.sessions("")[0].EventCount != 1 {
		t.Fatal(n)
	}
	bad := ev
	bad.EventID = "x"
	var out struct {
		Accepted int
		Rejected []rejection
	}
	u.do("POST", "/api/events", []event.Envelope{bad, ev}, 202, &out)
	if out.Accepted != 1 || len(out.Rejected) != 1 || out.Rejected[0].Index != 0 {
		t.Fatalf("%+v", out)
	}
	u.do("POST", "/api/events", bad, 400, nil)
}

func TestBurstsAndModelSwitch(t *testing.T) {
	u := start(t).org()
	sid, now := uuid.NewString(), time.Now().Add(-time.Hour)
	for i := range 35 {
		u.send(sid, "request", now.Add(time.Duration(i)*time.Second), "m1", map[string]any{"model": "m1", "input_tokens": 1})
	}
	u.send(sid, "request", now.Add(5*time.Minute), "m2", nil)
	u.send(sid, "request", now.Add(6*time.Minute), "m2", nil)
	var got []string
	for _, a := range u.alerts("") {
		got = append(got, a.Rule+": "+a.Description)
	}
	if strings.Join(got, "|") != "model_switch: Model changed from m1 to m2|excessive_requests: 31 requests within 1 minute" {
		t.Fatal(got)
	}
	// Deleting six files in one call is one alert, although start and result both name them.
	sid = uuid.NewString()
	u.send(sid, "tool", now, "", bash("d", "rm a b c"))
	u.send(sid, "tool_result", now, "", bash("d", "rm a b c"))
	if s := u.sessions("?risk=safe"); len(s) != 1 || s[0].ID != sid {
		t.Fatal("three deletions were counted twice")
	}
}

func TestSessionLifecycle(t *testing.T) {
	e := start(t)
	u := e.org()
	sid, now := uuid.NewString(), time.Now().Add(-3*time.Hour).Truncate(time.Millisecond)
	u.send(sid, "session_start", now, "m", nil)
	u.send(sid, "prompt", now.Add(10*time.Second), "", map[string]any{"prompt": "x"})
	u.send(sid, "session_end", now.Add(90*time.Second), "", nil)
	if s := u.sessions("")[0]; s.EndedAt == nil || s.DurationS != 90 || s.Model != "m" || s.EventCount != 1 {
		t.Fatalf("%+v", s)
	}
	u.send(sid, "request", now.Add(80*time.Second), "m", nil) // late telemetry
	if len(u.sessions("?ongoing=true")) != 0 {
		t.Fatal("late telemetry reopened the session")
	}
	u.send(sid, "prompt", now.Add(100*time.Second), "", nil)
	if len(u.sessions("?ongoing=true")) != 1 {
		t.Fatal("a resumed session is ongoing")
	}
	if _, err := e.st.CloseIdle(context.Background(), time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if len(u.sessions("?ongoing=true")) != 0 {
		t.Fatal("an idle session stayed open")
	}
}

func TestAccounts(t *testing.T) {
	e := start(t)
	boss := e.org()
	ann := boss.join("Ann")
	e.call("", "POST", "/api/orgs/join", map[string]any{"org_id": boss.Employee.OrgID, "name": "X"}, 400, nil)
	e.call("", "POST", "/api/orgs/join", map[string]any{"org_id": uuid.NewString(), "name": "X", "consent": true}, 404, nil)
	ev := func() event.Envelope {
		return event.Envelope{EventID: uuid.NewString(), SessionID: uuid.NewString(), Tool: "x", Event: "prompt", OccurredAt: time.Now()}
	}
	ann.do("PATCH", "/api/me", map[string]bool{"consent": false}, 200, nil)
	ann.do("POST", "/api/events", ev(), 403, nil)
	ann.do("PATCH", "/api/me", map[string]bool{"consent": true}, 200, nil)
	ann.do("POST", "/api/events", ev(), 202, nil)

	old := ann.Token
	ann.do("POST", "/api/me/token", nil, 200, ann)
	e.call(old, "GET", "/api/me", nil, 401, nil)
	ann.do("GET", "/api/me", nil, 200, nil)
	old = ann.Token
	boss.do("POST", "/api/employees/"+ann.Employee.ID+"/token", nil, 200, ann)
	e.call(old, "GET", "/api/me", nil, 401, nil)
	boss.do("PATCH", "/api/employees/"+ann.Employee.ID, map[string]string{"status": "disabled"}, 200, nil)
	ann.do("GET", "/api/me", nil, 401, nil)
	boss.do("PATCH", "/api/employees/"+boss.Employee.ID, map[string]string{"status": "disabled"}, 400, nil)
	var n int
	if err := e.st.Pool.QueryRow(context.Background(), `SELECT count(*) FROM employees WHERE token_hash LIKE 'ta\_%'`).Scan(&n); err != nil || n != 0 {
		t.Fatal("a token was stored in the clear", err)
	}
}

func TestSettings(t *testing.T) {
	u := start(t).org()
	u.do("PUT", "/api/settings/redaction", map[string]any{"disabled": []string{}, "custom": []map[string]string{{"name": "Internal", "pattern": `ik_\d{4}`}}}, 200, nil)
	u.do("PUT", "/api/settings/redaction", map[string]any{"custom": []map[string]string{{"name": "Bad", "pattern": `(`}}}, 400, nil)
	u.do("PUT", "/api/settings/rules", map[string]any{"rules": []map[string]any{{"id": "destructive_command", "enabled": true, "severity": "low", "patterns": []string{`terraform destroy`}}}}, 200, nil)
	u.do("PUT", "/api/settings/rules", map[string]any{"rules": []map[string]any{{"id": "nope", "severity": "low"}}}, 400, nil)
	sid := uuid.NewString()
	u.send(sid, "tool", time.Now(), "", bash("1", "terraform destroy ik_1234"))
	u.send(sid, "tool", time.Now(), "", bash("2", "rm -rf x"))
	al := u.alerts("")
	if len(al) != 1 || al[0].Severity != "low" || al[0].Description != "Command: terraform destroy [REDACTED]" {
		t.Fatalf("%+v", al)
	}
	u.do("PATCH", "/api/alerts/"+al[0].ID, map[string]string{"status": "investigating"}, 200, nil)
	u.do("PATCH", "/api/alerts/"+al[0].ID, map[string]string{"status": "x"}, 400, nil)
	if len(u.alerts("?status=investigating&severity=low")) != 1 {
		t.Fatal("status not saved")
	}
	var sum struct{ Current, Previous map[string]int }
	u.do("GET", "/api/alerts/summary", nil, 200, &sum)
	if sum.Current["low"] != 1 || sum.Previous["low"] != 0 {
		t.Fatalf("%+v", sum)
	}
}

// Every labelled sample action raises exactly its alert (section 7.4).
func TestSamplesAndAnalytics(t *testing.T) {
	u := start(t).org()
	want := map[string]string{}
	n, now := 0, time.Now()
	for _, s := range samples.Load() {
		var batch []event.Envelope
		for _, l := range s.Envelopes(now) {
			batch = append(batch, l.Envelope)
			want[l.EventID] = l.Expect
			if l.Event != "session_start" && l.Event != "session_end" {
				n++
			}
		}
		u.do("POST", "/api/events", batch, 202, nil)
	}
	got := 0
	for _, s := range u.sessions("") {
		for _, e := range u.events(s.ID) {
			got++
			rule := ""
			if e.Alert != nil {
				rule = e.Alert.Rule
			}
			if rule != want[e.ID] {
				t.Errorf("%s %v: got %q, want %q", e.Action, e.Payload, rule, want[e.ID])
			}
		}
	}
	if got != n {
		t.Errorf("stored %d of %d events", got, n)
	}
	var a store.Analytics
	u.do("GET", "/api/analytics?days=7&tz=Asia/Calcutta", nil, 200, &a)
	daily := 0
	for _, d := range a.Daily {
		daily += d.Count
	}
	if daily != 10 {
		t.Errorf("daily counts add up to %d", daily)
	}
	u.do("GET", "/api/analytics?tz=Etc/Unknown", nil, 200, nil)
	if a.Sessions != 10 || a.Events != n || len(a.Daily) != 7 || a.InputTokens == 0 || a.LinesAdded == 0 || len(a.ByDeveloper) != 1 || a.ByDeveloper[0].Sessions != 10 {
		t.Errorf("%+v", a)
	}
}

func TestOTLP(t *testing.T) {
	u := start(t).org()
	sid := uuid.NewString()
	at := time.Now().Add(-time.Minute).UnixNano()
	str := func(k, v string) string {
		b, _ := json.Marshal(v)
		return `{"key":"` + k + `","value":{"stringValue":` + string(b) + `}}`
	}
	num := func(k, v string) string { return `{"key":"` + k + `","value":{"intValue":"` + v + `"}}` }
	rec := func(i int64, a ...string) string {
		return `{"timeUnixNano":"` + json.Number(jsonInt(at+i*1e9)).String() + `","attributes":[` + strings.Join(append(a, str("session.id", sid)), ",") + `]}`
	}
	body := `{"resourceLogs":[{"resource":{"attributes":[` + str("service.name", "gemini-cli") + `]},"scopeLogs":[{"logRecords":[` + strings.Join([]string{
		rec(0, str("event.name", "gemini_cli.user_prompt"), str("prompt", "Hello"), num("prompt_length", "5")),
		rec(1, str("event.name", "gemini_cli.tool_call"), str("function_name", "run_shell_command"), str("function_args", `{"command":"cat .env"}`), `{"key":"success","value":{"boolValue":true}}`),
		rec(2, str("event.name", "gemini_cli.api_response"), str("model", "gemini-x"), num("input_token_count", "10"), num("output_token_count", "3")),
		rec(3, str("event.name", "gemini_cli.config"), str("model", "gemini-x")),
	}, ",") + `]}]}]}`
	for range 2 { // exporters may send a batch again
		r, _ := http.NewRequest("POST", u.url+"/v1/logs", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+u.Token)
		r.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(r)
		if err != nil || res.StatusCode != 200 {
			t.Fatal(res, err)
		}
		res.Body.Close()
	}
	ev := u.events(sid)
	if len(ev) != 3 || ev[0].Type != "prompt" || ev[1].Type != "terminal" || ev[1].Alert == nil || ev[2].Payload["input_tokens"] != 10.0 {
		t.Fatalf("%+v", ev)
	}
	if s := u.sessions("")[0]; s.Tool != "Gemini CLI" || s.Model != "gemini-x" {
		t.Fatalf("%+v", s)
	}
}

func jsonInt(n int64) string { b, _ := json.Marshal(n); return string(b) }
