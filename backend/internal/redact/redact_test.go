package redact

import (
	"encoding/json"
	"strings"
	"testing"

	"traceagent/internal/event"
)

func must(t *testing.T, c Config) *Redactor {
	t.Helper()
	r, err := New(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// UT-01
func TestPromptWithKey(t *testing.T) {
	key := "sk-" + strings.Repeat("a1B2", 8)
	e := must(t, Config{}).Redact(event.Envelope{Payload: map[string]any{"prompt": "use " + key + " please"}})
	if got := e.Payload["prompt"]; got != "use [REDACTED] please" || !e.SecretFound {
		t.Fatalf("got %q, found=%v", got, e.SecretFound)
	}
}

// UT-02
func TestPromptWithoutSecrets(t *testing.T) {
	in := "Add pagination to the users API. The key idea is cursors; see task-list and process.env.API_KEY."
	if got, found := must(t, Config{}).RedactText(in); got != in || found {
		t.Fatalf("got %q, found=%v", got, found)
	}
}

func TestSecretForms(t *testing.T) {
	r := must(t, Config{})
	x := strings.Repeat("Ab3", 20)
	for name, c := range map[string]struct{ in, secret string }{
		"aws":        {"id AKIA" + "ABCDEFGHIJKLMNOP", "ABCDEFGHIJKLMNOP"},
		"github":     {"ghp_" + x[:36], x[:36]},
		"password":   {"password: hunter2!", "hunter2"},
		"stripe":     {"sk_" + "live_" + x[:24], x[:24]},
		"jwt":        {"eyJ" + x[:20] + ".eyJ" + x[:20] + "." + x[:20], x[:20]},
		"bearer":     {"Authorization: Bearer " + x[:30], x[:30]},
		"url":        {"postgres://app:s3cr3tpw@db/app", "s3cr3tpw"},
		"json":       {`{"api_key": "` + x[:16] + `"}`, x[:16]},
		"env":        {"OPENAI_API_KEY=" + x[:20], x[:20]},
		"pem":        {"-----BEGIN RSA PRIVATE KEY-----\n" + x + "\n-----END RSA PRIVATE KEY-----", x},
		"pem cut":    {"-----BEGIN PRIVATE KEY-----\n" + x, x},
		"pem diff":   {"+-----BEGIN PRIVATE KEY-----\n+" + x + "\n+-----END PRIVATE KEY-----", x},
		"traceagent": {"ta_" + x[:43], x[:43]},
	} {
		got, found := r.RedactText(c.in)
		if !found || strings.Contains(got, c.secret) {
			t.Errorf("%s: got %q, found=%v", name, got, found)
		}
	}
}

func TestEveryFieldIsCleaned(t *testing.T) {
	key := "AKIA" + "ABCDEFGHIJKLMNOP"
	e := must(t, Config{}).Redact(event.Envelope{Tool: key, Cwd: "/x/" + key, Title: key, Model: key, Payload: map[string]any{
		"a": []any{key, map[string]any{"b": key, key: 1}}, "token": "short", "n": 1.5, "nul": "a\x00b\xff"}})
	b, _ := json.Marshal(e)
	if strings.Contains(string(b), key) || strings.Contains(string(b), "short") || strings.Contains(string(b), `\u0000`) {
		t.Fatalf("not clean: %s", b)
	}
}

func TestConfig(t *testing.T) {
	r := must(t, Config{Disabled: []string{"password_assignment"}, Custom: []Pattern{{Name: "internal", Pattern: `ik_\d+`}}})
	if got, _ := r.RedactText("password: x ik_42"); got != "password: x [REDACTED]" {
		t.Fatal(got)
	}
	for _, bad := range []Config{{Disabled: []string{"nope"}}, {Custom: []Pattern{{Name: "x", Pattern: "("}}}, {Custom: []Pattern{{Name: "x", Pattern: "a*"}}}, {Custom: []Pattern{{Pattern: "a"}}}} {
		if bad.Validate() == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}
