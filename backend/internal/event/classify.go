package event

import (
	"path"
	"regexp"
	"strconv"
	"strings"
)

const (
	maxText      = 20000
	maxCommand   = 8000
	maxError     = 1000
	maxDiffLines = 400
	maxLine      = 500
)

// Classified is an envelope after classification, ready for rules and storage.
type Classified struct {
	Type      Type
	Action    string
	ToolUseID string
	Payload   map[string]any
}

// Classify determines the event type and builds the compact stored payload.
// It must run after redaction: it truncates text, and a truncated secret could
// otherwise escape the patterns.
func Classify(e Envelope) Classified {
	p := e.Payload
	if p == nil {
		p = map[string]any{}
	}
	out := map[string]any{}
	c := Classified{Payload: out}
	switch e.Event {
	case KindPrompt:
		c.Type, c.Action = TypePrompt, ActionPrompt
		text := str(p, "prompt")
		out["text"] = Truncate(text, maxText)
		if n, ok := num(p, "length"); ok {
			out["length"] = n
		} else {
			out["length"] = len([]rune(text))
		}
		if files := strSlice(p["attachments"]); len(files) > 0 {
			out["attachments"] = files
		}
	case KindResponse:
		c.Type, c.Action = TypeResponse, ActionResponse
		out["summary"] = Truncate(str(p, "text"), maxText)
		if e.Model != "" {
			out["model"] = e.Model
		}
	case KindRequest:
		c.Type, c.Action = TypeResponse, ActionRequest
		for _, k := range []string{"input_tokens", "output_tokens", "cache_read_tokens", "cache_creation_tokens", "duration_ms", "cost_usd"} {
			if n, ok := num(p, k); ok {
				out[k] = n
			}
		}
		if m := str(p, "model"); m != "" {
			out["model"] = CleanModel(m)
		}
		if q := str(p, "query_source"); q != "" {
			out["query_source"] = Truncate(q, 100)
		}
	default:
		classifyTool(e, p, &c)
	}
	return c
}

func classifyTool(e Envelope, p map[string]any, c *Classified) {
	out := c.Payload
	name := str(p, "tool_name")
	in := obj(p, "tool_input")
	res := obj(p, "result")
	c.ToolUseID = Truncate(str(p, "tool_use_id"), 200)
	out["tool_name"] = Truncate(name, 200)

	switch e.Event {
	case KindTool:
		out["status"] = "started"
	case KindToolResult:
		out["status"] = "success"
	case KindToolError:
		out["status"] = "error"
		if msg := str(p, "error"); msg != "" {
			out["error"] = Truncate(msg, maxError)
		}
	}
	if d, ok := num(p, "duration_ms"); ok {
		out["duration_ms"] = d
	}
	if a := str(p, "agent_type"); a != "" {
		out["agent_type"] = Truncate(a, 100)
	}

	switch strings.ToLower(name) {
	case "bash", "powershell", "run_shell_command", "shell":
		c.Type, c.Action = TypeTerminal, ActionTerminal
		cmd := str(in, "command")
		out["command"] = Truncate(cmd, maxCommand)
		if d := str(in, "description"); d != "" {
			out["description"] = Truncate(d, 500)
		}
		if dir := str(in, "workdir"); dir != "" { // OpenCode can run a command elsewhere
			out["cwd"] = Truncate(dir, 1000)
		} else if e.Cwd != "" {
			out["cwd"] = e.Cwd
		}
		if code, ok := exitCode(e.Event, p, res); ok {
			out["exit_code"] = code
		}
		deleted := countDeletions(cmd)
		if n, ok := num(res, "files_deleted"); ok && int(n) > deleted {
			deleted = int(n)
		}
		if deleted > 0 {
			out["files_deleted"] = deleted
		}
	case "read", "read_file", "read_many_files", "notebookread":
		c.Type, c.Action = TypeFile, ActionFileRead
		filePayload(out, in, "read")
		if n, ok := num(res, "size"); ok {
			out["size"] = n
		}
	case "write", "write_file":
		// Table 5.1 files Write under "file"; it still changes code, so rules
		// see code.edit and the dashboard shows its diff.
		c.Type, c.Action = TypeFile, ActionCodeEdit
		filePayload(out, in, "write")
		out["size"] = len(str(in, "content"))
		setDiff(out, res, []edit{{"", str(in, "content")}})
	case "edit", "multiedit", "notebookedit", "replace":
		c.Type, c.Action = TypeCode, ActionCodeEdit
		filePayload(out, in, "edit")
		setDiff(out, res, edits(in))
	default:
		c.Type, c.Action = TypeTool, ActionTool
		if len(in) > 0 {
			out["input"] = compact(in, 0)
		}
	}
}

func filePayload(out, in map[string]any, op string) {
	fp := str(in, "file_path", "absolute_path", "notebook_path", "path")
	if fp == "" {
		fp = strings.Join(strSlice(in["paths"]), ", ")
	}
	out["file_path"] = Truncate(fp, 1000)
	out["operation"] = op
	if l := Language(fp); l != "" {
		out["language"] = l
	}
}

var exitRe = regexp.MustCompile(`^Exit code (-?\d+)`)

func exitCode(kind string, p, res map[string]any) (int, bool) {
	if n, ok := num(res, "exit_code"); ok {
		return int(n), true
	}
	switch kind {
	case KindToolResult:
		return 0, true
	case KindToolError:
		if m := exitRe.FindStringSubmatch(str(p, "error")); m != nil {
			n, _ := strconv.Atoi(m[1])
			return n, true
		}
	}
	return 0, false
}

var rmRe = regexp.MustCompile(`(?:^|[\s;&|(])(?:rm|unlink|del|Remove-Item)((?:[ \t]+[^\s;&|()<>]+)+)`)

// countDeletions counts the files named by delete commands in a shell line.
func countDeletions(cmd string) int {
	n := 0
	for _, m := range rmRe.FindAllStringSubmatch(cmd, -1) {
		for _, a := range strings.Fields(m[1]) {
			if !strings.HasPrefix(a, "-") {
				n++
			}
		}
	}
	return n
}

type edit struct{ old, new string }

func edits(in map[string]any) []edit {
	if list, ok := in["edits"].([]any); ok {
		var es []edit
		for _, x := range list {
			if m, ok := x.(map[string]any); ok {
				es = append(es, edit{str(m, "old_string"), str(m, "new_string")})
			}
		}
		return es
	}
	return []edit{{str(in, "old_string"), str(in, "new_string", "new_source")}}
}

// setDiff stores diff hunks: the agent's own patch when the tool returned one
// (it has real line numbers), otherwise one built from the replaced text.
func setDiff(out, res map[string]any, es []edit) {
	budget := maxDiffLines
	hunks := []any{}
	add := func(oldStart, newStart int, lines []string) {
		if budget <= 0 || len(lines) == 0 {
			if len(lines) > 0 {
				out["diff_truncated"] = true
			}
			return
		}
		if len(lines) > budget {
			lines = lines[:budget]
			out["diff_truncated"] = true
		}
		budget -= len(lines)
		ls := make([]any, len(lines))
		for i, l := range lines {
			ls[i] = Truncate(l, maxLine)
		}
		hunks = append(hunks, map[string]any{"old_start": oldStart, "new_start": newStart, "lines": ls})
	}
	added, removed := 0, 0
	count := func(lines []string) {
		for _, l := range lines {
			if strings.HasPrefix(l, "+") {
				added++
			} else if strings.HasPrefix(l, "-") {
				removed++
			}
		}
	}
	if patch, ok := res["patch"].([]any); ok && len(patch) > 0 {
		for _, x := range patch {
			h, _ := x.(map[string]any)
			o, _ := num(h, "old_start")
			n, _ := num(h, "new_start")
			lines := strings.Split(str(h, "text"), "\n")
			count(lines)
			add(int(o), int(n), lines)
		}
	} else {
		for _, e := range es {
			lines := diffLines(e.old, e.new)
			count(lines)
			add(1, 1, lines)
		}
	}
	if len(hunks) > 0 {
		out["hunks"] = hunks
		out["lines_added"], out["lines_removed"] = added, removed
	}
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

func diffLines(old, new string) []string {
	a, b := splitLines(old), splitLines(new)
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	var out []string
	for _, l := range a[:pre] {
		out = append(out, " "+l)
	}
	for _, l := range a[pre : len(a)-suf] {
		out = append(out, "-"+l)
	}
	for _, l := range b[pre : len(b)-suf] {
		out = append(out, "+"+l)
	}
	for _, l := range a[len(a)-suf:] {
		out = append(out, " "+l)
	}
	return out
}

// compact bounds the size of an arbitrary tool input.
func compact(v any, depth int) any {
	switch x := v.(type) {
	case string:
		return Truncate(x, 2000)
	case map[string]any:
		if depth > 4 {
			return "…"
		}
		m, n := map[string]any{}, 0
		for k, e := range x {
			if n++; n > 40 {
				break
			}
			m[Truncate(k, 100)] = compact(e, depth+1)
		}
		return m
	case []any:
		if depth > 4 {
			return "…"
		}
		if len(x) > 40 {
			x = x[:40]
		}
		l := make([]any, len(x))
		for i, e := range x {
			l[i] = compact(e, depth+1)
		}
		return l
	}
	return v
}

func strSlice(v any) []string {
	var out []string
	switch x := v.(type) {
	case []string:
		return x
	case []any:
		for _, e := range x {
			if s, ok := e.(string); ok && len(out) < 50 {
				out = append(out, Truncate(s, 500))
			}
		}
	}
	return out
}

var languages = map[string]string{
	".go": "go", ".ts": "typescript", ".tsx": "typescript", ".js": "javascript", ".jsx": "javascript",
	".mjs": "javascript", ".py": "python", ".rb": "ruby", ".rs": "rust", ".java": "java", ".kt": "kotlin",
	".c": "c", ".h": "c", ".cc": "cpp", ".cpp": "cpp", ".cs": "csharp", ".php": "php", ".swift": "swift",
	".sql": "sql", ".sh": "shell", ".html": "html", ".css": "css", ".scss": "scss", ".json": "json",
	".yml": "yaml", ".yaml": "yaml", ".toml": "toml", ".md": "markdown", ".ipynb": "notebook", ".xml": "xml",
}

// Language guesses the language of a file from its extension.
func Language(p string) string { return languages[strings.ToLower(path.Ext(p))] }

// Base returns the last element of a slash or backslash separated path.
func Base(p string) string {
	p = strings.TrimRight(strings.ReplaceAll(p, `\`, "/"), "/")
	return p[strings.LastIndexByte(p, '/')+1:]
}
