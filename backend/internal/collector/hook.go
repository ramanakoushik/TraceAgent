package collector

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"traceagent/internal/event"
)

// hookInput is the JSON Claude Code passes to hooks on standard input.
type hookInput struct {
	SessionID    string         `json:"session_id"`
	Cwd          string         `json:"cwd"`
	Model        string         `json:"model"`
	AgentID      string         `json:"agent_id"`
	AgentType    string         `json:"agent_type"`
	SessionTitle string         `json:"session_title"`
	Prompt       string         `json:"prompt"`
	Attachments  []attachment   `json:"attachments"`
	ToolName     string         `json:"tool_name"`
	ToolInput    map[string]any `json:"tool_input"`
	ToolUseID    string         `json:"tool_use_id"`
	ToolResponse any            `json:"tool_response"`
	Error        string         `json:"error"`
	DurationMS   *float64       `json:"duration_ms"`
	LastMessage  string         `json:"last_assistant_message"`
}

type attachment struct {
	Type     string `json:"type"`
	FilePath string `json:"file_path"`
}

// FromHook wraps a hook's input in an event envelope. It keeps only what the
// dashboard shows: file contents that were read and command output are not sent.
func FromHook(kind string, raw []byte, now time.Time) (event.Envelope, error) {
	var in hookInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return event.Envelope{}, fmt.Errorf("hook input is not valid JSON: %w", err)
	}
	if in.SessionID == "" {
		return event.Envelope{}, fmt.Errorf("hook input has no session_id")
	}
	e := event.Envelope{EventID: uuid.NewString(), SessionID: event.SessionUUID(in.SessionID), Tool: "Claude Code",
		Event: kind, OccurredAt: now.UTC(), Cwd: in.Cwd, Title: in.SessionTitle}
	if in.AgentID == "" { // a subagent's model is not the session's model
		e.Model = event.CleanModel(in.Model)
	}
	p := map[string]any{}
	switch kind {
	case event.KindPrompt:
		p["prompt"] = in.Prompt
		var files []any
		for _, a := range in.Attachments {
			if a.FilePath != "" {
				files = append(files, a.FilePath)
			}
		}
		if files != nil {
			p["attachments"] = files
		}
	case event.KindResponse:
		p["text"] = in.LastMessage
	case event.KindTool, event.KindToolResult, event.KindToolError:
		p["tool_name"], p["tool_input"] = in.ToolName, in.ToolInput
		if in.ToolUseID != "" {
			p["tool_use_id"] = in.ToolUseID
		}
		if in.AgentType != "" {
			p["agent_type"] = in.AgentType
		}
		if in.DurationMS != nil {
			p["duration_ms"] = *in.DurationMS
		}
		if in.Error != "" {
			p["error"] = in.Error
		}
		if r, ok := in.ToolResponse.(map[string]any); ok && kind == event.KindToolResult {
			if res := toolResult(r); len(res) > 0 {
				p["result"] = res
			}
		}
	}
	e.Payload = p
	return e, nil
}

// toolResult keeps the diff, size and exit details of a tool's response.
func toolResult(r map[string]any) map[string]any {
	out := map[string]any{}
	if patch, ok := r["structuredPatch"].([]any); ok && len(patch) > 0 {
		var hunks []any
		for _, x := range patch {
			h, _ := x.(map[string]any)
			lines, _ := h["lines"].([]any)
			text := make([]string, 0, len(lines))
			for _, l := range lines {
				s, _ := l.(string)
				text = append(text, s)
			}
			// Joined, so that a secret spanning several lines is still recognised.
			hunks = append(hunks, map[string]any{"old_start": h["oldStart"], "new_start": h["newStart"], "text": strings.Join(text, "\n")})
		}
		out["patch"] = hunks
	}
	if f, ok := r["file"].(map[string]any); ok {
		if c, ok := f["content"].(string); ok {
			out["size"] = float64(len(c))
		} else if n, ok := f["originalSize"].(float64); ok {
			out["size"] = n
		}
	}
	for _, k := range []string{"exitCode", "exit_code"} {
		if n, ok := r[k].(float64); ok {
			out["exit_code"] = n
		}
	}
	if d, ok := r["bashEditDiff"].(map[string]any); ok {
		if l, ok := d["deletedFiles"].([]any); ok && len(l) > 0 {
			out["files_deleted"] = float64(len(l))
		}
	}
	return out
}
