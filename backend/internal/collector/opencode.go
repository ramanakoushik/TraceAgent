package collector

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"traceagent/internal/event"
)

//go:embed opencode.js
var openCodePlugin string

const (
	openCodeSlot   = `"__TRACEAGENT_COLLECTOR__"`
	openCodeMarker = "// TraceAgent plugin for OpenCode"
)

// OpenCodeDir is the user's OpenCode configuration directory. OpenCode uses
// the XDG location on every system.
func OpenCodeDir() (string, error) {
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "opencode"), nil
	}
	h, err := os.UserHomeDir()
	return filepath.Join(h, ".config", "opencode"), err
}

func openCodeFile(dir string) string { return filepath.Join(dir, "plugins", "traceagent.js") }

// ConfigureOpenCode installs the plugin that reports to this collector.
func ConfigureOpenCode(dir, exe string) (string, error) {
	p := openCodeFile(dir)
	old, err := os.ReadFile(p)
	if err == nil && !strings.HasPrefix(string(old), openCodeMarker) {
		return p, fmt.Errorf("%s was not written by TraceAgent, so it was left unchanged", p)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return p, err
	}
	q, err := json.Marshal(exe)
	if err != nil {
		return p, err
	}
	return p, writeFile(p, []byte(strings.Replace(openCodePlugin, openCodeSlot, string(q), 1)), 0o644)
}

// UnconfigureOpenCode removes the plugin if TraceAgent wrote it.
func UnconfigureOpenCode(dir string) error {
	p := openCodeFile(dir)
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) || (err == nil && !strings.HasPrefix(string(b), openCodeMarker)) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil {
		return err
	}
	_ = os.Remove(filepath.Dir(p)) // only if nothing else is in it
	return nil
}

// openCodeInput is the JSON the plugin passes on standard input. Times are in
// milliseconds.
type openCodeInput struct {
	At        int64          `json:"at"`
	SessionID string         `json:"session_id"`
	Subagent  bool           `json:"subagent"`
	Summary   bool           `json:"summary"`
	Cwd       string         `json:"cwd"`
	Title     string         `json:"title"`
	Model     string         `json:"model"`
	Agent     string         `json:"agent"`
	Text      string         `json:"text"`
	Files     []any          `json:"files"`
	Tool      string         `json:"tool"`
	CallID    string         `json:"call_id"`
	Input     map[string]any `json:"input"`
	Start     float64        `json:"start"`
	End       float64        `json:"end"`
	Exit      *float64       `json:"exit"`
	Error     string         `json:"error"`
	Diff      string         `json:"diff"`
	Cost      *float64       `json:"cost"`
	Tokens    struct {
		Input     float64 `json:"input"`
		Output    float64 `json:"output"`
		Reasoning float64 `json:"reasoning"`
		Cache     struct {
			Read  float64 `json:"read"`
			Write float64 `json:"write"`
		} `json:"cache"`
	} `json:"tokens"`
}

// FromOpenCode converts what the plugin reports. One call can become several
// events, because OpenCode's apply_patch tool can change several files.
func FromOpenCode(kind string, raw []byte, now time.Time) ([]event.Envelope, error) {
	var in openCodeInput
	if err := json.NewDecoder(bytes.NewReader(raw)).Decode(&in); err != nil {
		return nil, fmt.Errorf("plugin input is not valid JSON: %w", err)
	}
	if in.SessionID == "" {
		return nil, errors.New("plugin input has no session_id")
	}
	at := now
	if in.At > 0 {
		at = time.UnixMilli(in.At)
	}
	e := event.Envelope{EventID: uuid.NewString(), SessionID: event.SessionUUID(in.SessionID), Tool: "OpenCode",
		Event: kind, OccurredAt: at.UTC(), Cwd: in.Cwd, Title: in.Title}
	if !in.Subagent && !in.Summary { // these may use another model without the session's model changing
		e.Model = in.Model
	}
	p := map[string]any{}
	if in.Start > 0 && in.End >= in.Start {
		p["duration_ms"] = in.End - in.Start
	}
	e.Payload = p
	switch kind {
	case event.KindPrompt:
		p["prompt"] = in.Text
		if len(in.Files) > 0 {
			p["attachments"] = in.Files
		}
	case event.KindResponse:
		p["text"] = in.Text
	case event.KindRequest:
		p["model"], p["query_source"] = in.Model, in.Agent
		p["input_tokens"], p["output_tokens"] = in.Tokens.Input, in.Tokens.Output+in.Tokens.Reasoning
		p["cache_read_tokens"], p["cache_creation_tokens"] = in.Tokens.Cache.Read, in.Tokens.Cache.Write
		if in.Cost != nil {
			p["cost_usd"] = *in.Cost
		}
	case event.KindTool, event.KindToolResult, event.KindToolError:
		if in.Subagent {
			p["agent_type"] = "subagent"
		}
		if in.Error != "" {
			p["error"] = in.Error
		}
		if patch, ok := in.Input["patchText"].(string); ok && in.Tool == "apply_patch" {
			if files := parsePatch(patch); len(files) > 0 {
				return patchEvents(e, in.CallID, files), nil
			}
		}
		p["tool_name"], p["tool_use_id"], p["tool_input"] = in.Tool, in.CallID, snakeKeys(in.Input)
		res := map[string]any{}
		if in.Exit != nil {
			res["exit_code"] = *in.Exit
		}
		if h := parseDiff(in.Diff); len(h) > 0 {
			res["patch"] = h
		}
		if len(res) > 0 {
			p["result"] = res
		}
	}
	return []event.Envelope{e}, nil
}

var openCodeKeys = map[string]string{"filePath": "file_path", "oldString": "old_string", "newString": "new_string", "replaceAll": "replace_all"}

// snakeKeys renames OpenCode's argument names to the ones the classifier reads.
func snakeKeys(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		if n, ok := openCodeKeys[k]; ok {
			k = n
		}
		if l, ok := v.([]any); ok && k == "edits" {
			for i, x := range l {
				if m, ok := x.(map[string]any); ok {
					l[i] = snakeKeys(m)
				}
			}
		}
		out[k] = v
	}
	return out
}

var hunkRe = regexp.MustCompile(`^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@`)

// parseDiff reads the hunks of a unified diff of one file.
func parseDiff(diff string) []any {
	var out []any
	var text []string
	var from, to int
	flush := func() {
		if len(text) > 0 {
			out = append(out, map[string]any{"old_start": float64(from), "new_start": float64(to), "text": strings.Join(text, "\n")})
		}
		text = nil
	}
	in := false
	for _, l := range strings.Split(diff, "\n") {
		if m := hunkRe.FindStringSubmatch(l); m != nil {
			flush()
			from, _ = strconv.Atoi(m[1])
			to, _ = strconv.Atoi(m[2])
			in = true
		} else if in && l != "" && strings.IndexByte(" +-", l[0]) >= 0 {
			text = append(text, l)
		}
	}
	flush()
	return out
}

type patchFile struct {
	op, path string
	hunks    []any
}

// parsePatch reads the "*** Begin Patch" format of the apply_patch tool. It has
// no line numbers, so hunks are numbered from 1.
func parsePatch(s string) []patchFile {
	var out []patchFile
	var text []string
	flush := func() {
		if n := len(out); n > 0 && len(text) > 0 {
			out[n-1].hunks = append(out[n-1].hunks, map[string]any{"old_start": 1.0, "new_start": 1.0, "text": strings.Join(text, "\n")})
		}
		text = nil
	}
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if op, path, ok := strings.Cut(strings.TrimPrefix(l, "*** "), " File: "); ok && strings.HasPrefix(l, "*** ") {
			flush()
			out = append(out, patchFile{op: op, path: strings.TrimSpace(path)})
		} else if strings.HasPrefix(l, "@@") || strings.HasPrefix(l, "*** ") {
			flush()
		} else if len(out) > 0 && l != "" && strings.IndexByte(" +-", l[0]) >= 0 {
			text = append(text, l)
		}
	}
	flush()
	return out
}

func patchEvents(e event.Envelope, call string, files []patchFile) []event.Envelope {
	var out []event.Envelope
	for i, f := range files {
		x, p := e, map[string]any{}
		for k, v := range e.Payload {
			p[k] = v
		}
		// The same id before and after the call, so both become one event per file.
		x.EventID, p["tool_use_id"] = uuid.NewString(), fmt.Sprintf("%s#%d", call, i)
		p["tool_name"], p["tool_input"] = "edit", map[string]any{"file_path": f.path}
		if len(f.hunks) > 0 {
			p["result"] = map[string]any{"patch": f.hunks}
		}
		x.Payload = p
		out = append(out, x)
	}
	return out
}
