package collector

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"traceagent/internal/event"
)

func openCode(t *testing.T, kind, raw string) []event.Classified {
	t.Helper()
	es, err := FromOpenCode(kind, []byte(raw), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var out []event.Classified
	for _, e := range es {
		if err := e.Validate(time.Now()); err != nil {
			t.Fatal(err)
		}
		if e.Tool != "OpenCode" {
			t.Fatal(e.Tool)
		}
		out = append(out, event.Classify(e))
	}
	return out
}

// Inputs follow what OpenCode 1.18.31 sent in a real session.
func TestOpenCodeEvents(t *testing.T) {
	c := openCode(t, "tool_result", `{"session_id":"ses_1","tool":"edit","call_id":"c1","start":10,"end":15,"input":{"filePath":"/p/a.py","oldString":"b","newString":"c"},
		"diff":"Index: /p/a.py\n===\n--- /p/a.py\n+++ /p/a.py\n@@ -4,2 +4,2 @@\n x\n-b\n+c\n\\ No newline at end of file\n"}`)[0]
	j := string(must(json.Marshal(c.Payload)))
	if c.Action != event.ActionCodeEdit || c.ToolUseID != "c1" || !strings.Contains(j, `"lines":[" x","-b","+c"],"new_start":4`) || !strings.Contains(j, `"duration_ms":5`) || !strings.Contains(j, `"file_path":"/p/a.py"`) {
		t.Errorf("edit: %+v %s", c, j)
	}
	c = openCode(t, "tool_error", `{"session_id":"ses_1","cwd":"/p","tool":"bash","call_id":"c2","exit":2,"error":"boom","input":{"command":"false","workdir":"/q"}}`)[0]
	if c.Action != event.ActionTerminal || c.Payload["exit_code"] != 2 || c.Payload["cwd"] != "/q" || c.Payload["error"] != "boom" {
		t.Errorf("bash: %+v", c)
	}
	c = openCode(t, "tool", `{"session_id":"ses_1","tool":"read","call_id":"c3","input":{"filePath":"/p/.env"}}`)[0]
	if c.Action != event.ActionFileRead || c.Payload["file_path"] != "/p/.env" {
		t.Errorf("read: %+v", c)
	}
	c = openCode(t, "request", `{"session_id":"ses_1","model":"m","cost":0,"tokens":{"input":5,"output":2,"reasoning":1,"cache":{"read":7,"write":0}}}`)[0]
	if c.Action != event.ActionRequest || c.Payload["output_tokens"] != 3.0 || c.Payload["cache_read_tokens"] != 7.0 || c.Payload["model"] != "m" {
		t.Errorf("request: %+v", c)
	}
	es := must(FromOpenCode("request", []byte(`{"session_id":"ses_1","subagent":true,"model":"small"}`), time.Now()))
	if es[0].Model != "" {
		t.Error("a subagent's model became the session's model")
	}
	if _, err := FromOpenCode("prompt", []byte(`{}`), time.Now()); err == nil {
		t.Error("accepted input without a session")
	}
}

func TestOpenCodePatchBecomesOneEventPerFile(t *testing.T) {
	in := `{"session_id":"ses_1","tool":"apply_patch","call_id":"c","input":{"patchText":"*** Begin Patch\n*** Add File: new.py\n+a = 1\n*** Update File: package.json\n@@\n x\n-1\n+2\n*** Delete File: old.py\n*** End Patch"}}`
	before, after := openCode(t, "tool", in), openCode(t, "tool_result", in)
	if len(before) != 3 || len(after) != 3 {
		t.Fatal(len(before), len(after))
	}
	for i, want := range []string{"new.py", "package.json", "old.py"} {
		if after[i].Payload["file_path"] != want || after[i].Action != event.ActionCodeEdit || before[i].ToolUseID != after[i].ToolUseID {
			t.Errorf("%s: %+v", want, after[i])
		}
	}
	if after[1].Payload["lines_added"] != 1 || after[1].Payload["lines_removed"] != 1 || after[0].ToolUseID == after[1].ToolUseID {
		t.Errorf("%+v", after[1])
	}
}

func TestOpenCodePluginInstall(t *testing.T) {
	dir := t.TempDir()
	exe := `C:\my "tools"\traceagent-collector.exe`
	var p string
	for range 2 {
		p = must(ConfigureOpenCode(dir, exe))
	}
	got := string(must(os.ReadFile(p)))
	if !strings.Contains(got, `const COLLECTOR = "C:\\my \"tools\"\\traceagent-collector.exe"`) || strings.Contains(got, "__TRACEAGENT") {
		t.Fatal(got[:300])
	}
	if err := UnconfigureOpenCode(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(p)); !os.IsNotExist(err) {
		t.Error("plugin directory left behind")
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, []byte("// mine"), 0o644)
	if _, err := ConfigureOpenCode(dir, exe); err == nil {
		t.Error("replaced someone else's plugin")
	}
	if err := UnconfigureOpenCode(dir); err != nil || string(must(os.ReadFile(p))) != "// mine" {
		t.Error("removed someone else's plugin", err)
	}
}
