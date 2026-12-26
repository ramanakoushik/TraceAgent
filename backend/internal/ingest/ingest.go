// Package ingest is the ingestion service: it coordinates redaction,
// classification, rule evaluation and storage of each event (Algorithm 1).
package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"traceagent/internal/event"
	"traceagent/internal/redact"
	"traceagent/internal/rules"
	"traceagent/internal/store"
	"traceagent/internal/telemetry"
)

// ErrInvalid marks an event the client must not retry.
type ErrInvalid struct{ Reason string }

func (e ErrInvalid) Error() string { return e.Reason }

// OrgConfig is an organization's compiled configuration.
type OrgConfig struct {
	Redaction redact.Config
	Rules     []rules.Rule
	Redactor  *redact.Redactor
	Engine    *rules.Engine
	loaded    time.Time
}

const configTTL = 5 * time.Second

// Service processes events. It holds no session state, only a short-lived
// configuration cache, so any number of instances can run side by side.
type Service struct {
	Store *store.Store
	Tel   *telemetry.Telemetry
	Extra []redact.Pattern // deployment-wide patterns from REDACTION_PATTERNS

	mu    sync.Mutex
	cache map[string]*OrgConfig
}

func New(s *store.Store, t *telemetry.Telemetry, extra []redact.Pattern) *Service {
	return &Service{Store: s, Tel: t, Extra: extra, cache: map[string]*OrgConfig{}}
}

// Config returns an organization's compiled configuration.
func (s *Service) Config(ctx context.Context, orgID string) (*OrgConfig, error) {
	s.mu.Lock()
	c := s.cache[orgID]
	s.mu.Unlock()
	if c != nil && time.Since(c.loaded) < configTTL {
		return c, nil
	}
	rawRed, rawRules, err := s.Store.OrgConfig(ctx, orgID)
	if err != nil {
		return nil, err
	}
	c = &OrgConfig{loaded: time.Now()}
	if err := json.Unmarshal(rawRed, &c.Redaction); err != nil {
		return nil, err
	}
	var ov []rules.Override
	if err := json.Unmarshal(rawRules, &ov); err != nil {
		return nil, err
	}
	if c.Rules, err = rules.Merge(ov); err != nil {
		return nil, err
	}
	if c.Redactor, err = redact.New(c.Redaction, s.Extra); err != nil {
		return nil, err
	}
	if c.Engine, err = rules.NewEngine(c.Rules); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.cache[orgID] = c
	s.mu.Unlock()
	return c, nil
}

// Invalidate drops a cached configuration after it changed.
func (s *Service) Invalidate(orgID string) {
	s.mu.Lock()
	delete(s.cache, orgID)
	s.mu.Unlock()
}

// Receive runs one event through the pipeline. ErrInvalid means the event is
// malformed; any other error is temporary and nothing was stored.
func (s *Service) Receive(ctx context.Context, emp *store.Employee, e event.Envelope) error {
	start := time.Now()
	if err := e.Validate(start.UTC()); err != nil {
		s.Tel.Rejected(ctx)
		return ErrInvalid{err.Error()}
	}
	cfg, err := s.Config(ctx, emp.OrgID)
	if err != nil {
		return err
	}
	rt := time.Now()
	e = cfg.Redactor.Redact(e) // before anything is stored or logged
	s.Tel.Redaction(ctx, time.Since(rt))
	c := event.Classify(e)

	var fired *rules.Match
	err = s.Store.InTx(ctx, func(tx *store.Tx) error {
		fired = nil
		sess, err := tx.OpenSession(ctx, e.SessionID, emp, e.Tool, e.OccurredAt)
		if err != nil {
			return err
		}
		if sess.EmpID != emp.ID {
			return ErrInvalid{"session belongs to another developer"}
		}
		n := store.Notice{OrgID: emp.OrgID, EmpID: emp.ID, SessionID: sess.ID}
		s.touch(sess, e)

		switch e.Event {
		case event.KindSessionStart:
			if sess.Model == "" {
				sess.Model = e.Model
			}
		case event.KindSessionEnd:
			end := sess.LastEventAt
			sess.EndedAt = &end
		default:
			dup, err := tx.EventExists(ctx, e.EventID)
			if err != nil || dup {
				return err
			}
			if fired, err = s.record(ctx, tx, cfg, sess, e, c, &n); err != nil {
				return err
			}
		}
		if err := tx.SaveSession(ctx, sess); err != nil {
			return err
		}
		return tx.Notify(ctx, n)
	})
	var bad ErrInvalid
	if errors.As(err, &bad) {
		s.Tel.Rejected(ctx)
		return err
	}
	if err != nil {
		s.Tel.StoreFailed(ctx)
		return fmt.Errorf("store event: %w", err)
	}
	s.Tel.Ingested(ctx, string(c.Type), time.Since(start))
	if fired != nil {
		s.Tel.Alerted(ctx, fired.Rule)
		slog.InfoContext(ctx, "alert raised", "rule", fired.Rule, "severity", fired.Severity, "org_id", emp.OrgID, "session_id", e.SessionID, "event_id", e.EventID)
	}
	return nil
}

// touch updates the session bookkeeping common to every event.
func (s *Service) touch(sess *store.SessionRow, e event.Envelope) {
	if e.OccurredAt.Before(sess.StartedAt) {
		sess.StartedAt = e.OccurredAt
	}
	// Activity after the end reopens the session (a resumed conversation).
	// Telemetry that arrives late but happened earlier does not.
	if sess.EndedAt != nil && e.OccurredAt.After(*sess.EndedAt) && e.Event != event.KindSessionEnd {
		sess.EndedAt = nil
	}
	if e.OccurredAt.After(sess.LastEventAt) {
		sess.LastEventAt = e.OccurredAt
	}
	if sess.Project == "" && e.Cwd != "" {
		sess.Project = event.Truncate(event.Base(e.Cwd), 200)
	}
	if e.Title != "" {
		sess.Title = e.Title
	}
}

func (s *Service) record(ctx context.Context, tx *store.Tx, cfg *OrgConfig, sess *store.SessionRow, e event.Envelope, c event.Classified, n *store.Notice) (*rules.Match, error) {
	if e.SecretFound {
		c.Payload["secret_found"] = true
	}
	if sess.Title == "" && c.Action == event.ActionPrompt {
		text, _ := c.Payload["text"].(string)
		sess.Title = event.Truncate(strings.Join(strings.Fields(text), " "), 80)
	}

	var prior *store.Prior
	var err error
	if c.ToolUseID != "" {
		if prior, err = tx.PriorToolEvent(ctx, sess.ID, c.ToolUseID); err != nil {
			return nil, err
		}
	}

	var m *rules.Match
	if prior == nil || !prior.Risk { // an event yields at most one alert
		in := rules.Input{Classified: c, Model: e.Model, SecretFound: e.SecretFound, OccurredAt: e.OccurredAt}
		if m, err = cfg.Engine.Check(ctx, in, rules.Session{ID: sess.ID, Model: sess.Model, StartedAt: sess.StartedAt}, historyFor(tx, prior)); err != nil {
			return nil, err
		}
	}

	n.EventID = e.EventID
	if prior != nil {
		// The result of a tool call completes the event its start created.
		n.EventID = prior.EventID
		merged, occurred := prior.Payload, prior.Occurred
		if e.Event == event.KindTool { // the start arrived after its result
			merged, occurred = c.Payload, e.OccurredAt
			c.Payload = prior.Payload
		}
		for k, v := range c.Payload {
			merged[k] = v
		}
		if err := tx.UpdateEvent(ctx, prior.EventID, merged, prior.Risk || m != nil, occurred); err != nil {
			return nil, err
		}
	} else {
		if err := tx.InsertEvent(ctx, e.EventID, sess.ID, c, m != nil, sess.NextSeq, e.OccurredAt); err != nil {
			return nil, err
		}
		sess.NextSeq++
		sess.EventCount++
	}
	if e.Model != "" && (sess.Model == "" || c.Type == event.TypeResponse) {
		sess.Model = e.Model
	}
	if m == nil {
		return nil, nil
	}
	n.AlertID = uuid.NewString()
	if err := tx.InsertAlert(ctx, n.AlertID, n.EventID, sess.ID, sess.OrgID, e.Tool, m, e.OccurredAt); err != nil {
		return nil, err
	}
	if worse(rules.Badge(m.Severity), sess.Risk) {
		sess.Risk = rules.Badge(m.Severity)
	}
	return m, nil
}

// historyFor hides deletions counted when the tool call started, so its result
// does not count them a second time.
func historyFor(tx *store.Tx, prior *store.Prior) rules.History {
	if prior != nil {
		if n, ok := prior.Payload["files_deleted"].(float64); ok {
			return minusDeletions{tx, int(n)}
		}
	}
	return tx
}

type minusDeletions struct {
	*store.Tx
	n int
}

func (m minusDeletions) CountDeletions(ctx context.Context, sid string, from, to time.Time) (int, error) {
	c, err := m.Tx.CountDeletions(ctx, sid, from, to)
	return max(0, c-m.n), err
}

var badgeRank = map[string]int{"safe": 0, "warning": 1, "critical": 2}

func worse(a, b string) bool { return badgeRank[a] > badgeRank[b] }
