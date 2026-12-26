// Package event defines the TraceAgent event envelope shared by the collector
// and the backend, and the classifier that turns raw agent activity into the
// typed events stored in PostgreSQL.
package event

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Type is the stored event type (report Table 5.1 and paper Algorithm 1).
type Type string

const (
	TypePrompt   Type = "prompt"
	TypeResponse Type = "response"
	TypeTool     Type = "tool"
	TypeTerminal Type = "terminal"
	TypeFile     Type = "file"
	TypeCode     Type = "code"
)

// Action is the fine-grained name used by alert rules (report Table 6.1).
const (
	ActionPrompt   = "prompt.submit"
	ActionResponse = "ai.response"
	ActionRequest  = "ai.request"
	ActionTool     = "tool.call"
	ActionTerminal = "terminal.exec"
	ActionFileRead = "file.read"
	ActionCodeEdit = "code.edit"
)

// Kind is what the collector observed. Values match `--event <kind>`.
const (
	KindSessionStart = "session_start"
	KindSessionEnd   = "session_end"
	KindPrompt       = "prompt"
	KindTool         = "tool"
	KindToolResult   = "tool_result"
	KindToolError    = "tool_error"
	KindResponse     = "response"
	KindRequest      = "request"
)

var kinds = map[string]bool{
	KindSessionStart: true, KindSessionEnd: true, KindPrompt: true, KindTool: true,
	KindToolResult: true, KindToolError: true, KindResponse: true, KindRequest: true,
}

// ValidKind reports whether k is a known collector event kind.
func ValidKind(k string) bool { return kinds[k] }

// Envelope is the wire format posted to /api/events.
type Envelope struct {
	EventID     string         `json:"event_id"`
	SessionID   string         `json:"session_id"`
	Tool        string         `json:"tool"`
	Event       string         `json:"event"`
	OccurredAt  time.Time      `json:"occurred_at"`
	Cwd         string         `json:"cwd,omitempty"`
	Model       string         `json:"model,omitempty"`
	Title       string         `json:"title,omitempty"`
	SecretFound bool           `json:"secret_found,omitempty"`
	Payload     map[string]any `json:"payload,omitempty"`
}

// Validate checks required fields and normalises them in place.
func (e *Envelope) Validate(now time.Time) error {
	if _, err := uuid.Parse(e.EventID); err != nil {
		return errors.New("event_id must be a UUID")
	}
	if _, err := uuid.Parse(e.SessionID); err != nil {
		return errors.New("session_id must be a UUID")
	}
	if !ValidKind(e.Event) {
		return fmt.Errorf("unknown event kind %q", Truncate(e.Event, 40))
	}
	e.Tool = strings.TrimSpace(e.Tool)
	if e.Tool == "" {
		return errors.New("tool is required")
	}
	if len(e.Tool) > 64 {
		return errors.New("tool is too long")
	}
	if e.OccurredAt.IsZero() {
		return errors.New("occurred_at is required")
	}
	if e.OccurredAt.After(now) { // a fast client clock must not create future events
		e.OccurredAt = now
	}
	e.OccurredAt = e.OccurredAt.UTC()
	switch e.Event {
	case KindTool, KindToolResult, KindToolError:
		if str(e.Payload, "tool_name") == "" {
			return errors.New("payload.tool_name is required for tool events")
		}
	}
	e.Cwd = Truncate(e.Cwd, 1000)
	e.Model = CleanModel(Truncate(e.Model, 120))
	e.Title = Truncate(strings.TrimSpace(e.Title), 200)
	return nil
}

// SessionUUID maps an agent's session identifier to a UUID. Identifiers that
// are already UUIDs are kept, so a session matches the agent's own transcript.
func SessionUUID(raw string) string {
	if raw == "" {
		return ""
	}
	if u, err := uuid.Parse(raw); err == nil {
		return u.String()
	}
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte("traceagent:session:"+raw)).String()
}

// CleanModel removes a context-window suffix such as "[1m]", which hooks
// report but telemetry does not, so both name the same model.
func CleanModel(m string) string {
	if i := strings.IndexByte(m, '['); i > 0 {
		m = m[:i]
	}
	return strings.TrimSpace(m)
}

// Truncate shortens s to at most n runes, marking the cut.
func Truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func str(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func num(m map[string]any, key string) (float64, bool) {
	switch v := m[key].(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	}
	return 0, false
}

func obj(m map[string]any, key string) map[string]any {
	o, _ := m[key].(map[string]any)
	return o
}
