package event

import (
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
)

func tool(kind, name string, in map[string]any, extra map[string]any) Classified {
	p := map[string]any{"tool_name": name, "tool_input": in}
	for k, v := range extra {
		p[k] = v
	}
	return Classify(Envelope{Event: kind, Cwd: "/w", Payload: p})
}

// UT-03
func TestBashIsTerminal(t *testing.T) {
	c := tool(KindTool, "Bash", map[string]any{"command": "npm test"}, nil)
	if c.Type != TypeTerminal || c.Action != ActionTerminal || c.Payload["command"] != "npm test" || c.Payload["cwd"] != "/w" {
		t.Fatalf("%+v", c)
	}
	if _, ok := c.Payload["exit_code"]; ok {
		t.Fatal("a command that has not finished has no exit code")
	}
}

func TestTypes(t *testing.T) {
	for _, c := range []struct {
		name   string
		typ    Type
		action string
	}{{"Read", TypeFile, ActionFileRead}, {"Write", TypeFile, ActionCodeEdit}, {"Edit", TypeCode, ActionCodeEdit},
		{"replace", TypeCode, ActionCodeEdit}, {"run_shell_command", TypeTerminal, ActionTerminal}, {"mcp__x__y", TypeTool, ActionTool}} {
		if got := tool(KindToolResult, c.name, map[string]any{}, nil); got.Type != c.typ || got.Action != c.action {
			t.Errorf("%s: %s %s", c.name, got.Type, got.Action)
		}
	}
}

func TestExitCodes(t *testing.T) {
	if c := tool(KindToolResult, "Bash", nil, nil); c.Payload["exit_code"] != 0 {
		t.Fatal(c.Payload)
	}
	if c := tool(KindToolError, "Bash", nil, map[string]any{"error": "Exit code 127\nnot found"}); c.Payload["exit_code"] != 127 || c.Payload["status"] != "error" {
		t.Fatal(c.Payload)
	}
}

func TestDeletions(t *testing.T) {
	for cmd, want := range map[string]int{"rm a b c": 3, "rm -f a && rm b": 2, "git rm -r x": 1, "npm run farm x": 0, "rm -rf ./build > /dev/null": 1, "ls": 0} {
		if got := countDeletions(cmd); got != want {
			t.Errorf("%q: %d, want %d", cmd, got, want)
		}
	}
}

func TestDiff(t *testing.T) {
	c := tool(KindTool, "Edit", map[string]any{"file_path": "a.ts", "old_string": "a\nb\nc", "new_string": "a\nX\nY\nc"}, nil)
	h := c.Payload["hunks"].([]any)[0].(map[string]any)
	if !reflect.DeepEqual(h["lines"], []any{" a", "-b", "+X", "+Y", " c"}) || c.Payload["lines_added"] != 2 || c.Payload["lines_removed"] != 1 || c.Payload["language"] != "typescript" {
		t.Fatalf("%+v", c.Payload)
	}
	c = tool(KindToolResult, "Edit", nil, map[string]any{"result": map[string]any{"patch": []any{map[string]any{"old_start": 7.0, "new_start": 7.0, "text": "-a\n+b"}}}})
	if h := c.Payload["hunks"].([]any)[0].(map[string]any); h["old_start"] != 7 {
		t.Fatalf("%+v", h)
	}
}

func TestValidate(t *testing.T) {
	now := time.Now()
	ok := Envelope{EventID: uuid.NewString(), SessionID: uuid.NewString(), Tool: "Claude Code", Event: KindPrompt, OccurredAt: now.Add(time.Hour), Model: "claude-opus-5-6[1m]"}
	if err := ok.Validate(now); err != nil || ok.OccurredAt.After(now) || ok.Model != "claude-opus-5-6" {
		t.Fatal(err, ok)
	}
	for name, f := range map[string]func(*Envelope){
		"event id": func(e *Envelope) { e.EventID = "x" }, "session id": func(e *Envelope) { e.SessionID = "" }, "kind": func(e *Envelope) { e.Event = "x" },
		"tool": func(e *Envelope) { e.Tool = " " }, "time": func(e *Envelope) { e.OccurredAt = time.Time{} }, "tool name": func(e *Envelope) { e.Event = KindTool },
	} {
		e := ok
		f(&e)
		if e.Validate(now) == nil {
			t.Errorf("accepted a bad %s", name)
		}
	}
}
