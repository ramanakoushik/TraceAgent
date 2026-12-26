// Package samples holds the fixed set of labelled sample sessions used by the
// replay tool and the tests.
package samples

import (
	_ "embed"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"

	"traceagent/internal/event"
)

//go:embed sessions.json
var raw string

// Session is one sample session.
type Session struct {
	Developer  string  `json:"developer"`
	Tool       string  `json:"tool"`
	Repo       string  `json:"repo"`
	Model      string  `json:"model"`
	MinutesAgo int     `json:"minutes_ago"`
	Ongoing    bool    `json:"ongoing"`
	Events     []Event `json:"events"`
}

// Event is one sample event. Expect names the rule that must fire, if any.
type Event struct {
	At      int            `json:"at"`
	Event   string         `json:"event"`
	Model   string         `json:"model"`
	Payload map[string]any `json:"payload"`
	Expect  string         `json:"expect"`
}

// FakeKey looks like a Stripe key. It is assembled at run time so that secret
// scanners do not flag this repository.
var FakeKey = "sk_" + "live_" + "51TraceAgentSampleKey000"

// Load returns the sample sessions.
func Load() []Session {
	var s []Session
	if err := json.Unmarshal([]byte(strings.ReplaceAll(raw, "{{STRIPE_KEY}}", FakeKey)), &s); err != nil {
		panic(err) // embedded at build time
	}
	return s
}

// Labelled is an envelope with the rule it should trigger.
type Labelled struct {
	event.Envelope
	Expect string
}

// Envelopes turns a sample into events ending in the recent past.
func (s Session) Envelopes(now time.Time) []Labelled {
	start := now.Add(-time.Duration(s.MinutesAgo) * time.Minute).UTC()
	sid := uuid.NewString()
	mk := func(kind string, at time.Time) event.Envelope {
		return event.Envelope{EventID: uuid.NewString(), SessionID: sid, Tool: s.Tool, Event: kind, OccurredAt: at, Cwd: "/work/" + s.Repo}
	}
	first := mk(event.KindSessionStart, start)
	first.Model = s.Model
	out := []Labelled{{Envelope: first}}
	last := start
	for _, e := range s.Events {
		last = start.Add(time.Duration(e.At) * time.Second)
		env := mk(e.Event, last)
		env.Model, env.Payload = e.Model, e.Payload
		out = append(out, Labelled{env, e.Expect})
	}
	if !s.Ongoing {
		out = append(out, Labelled{Envelope: mk(event.KindSessionEnd, last)})
	}
	return out
}
