package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"traceagent/internal/event"
	"traceagent/internal/rules"
)

// Tx is one ingestion transaction. It holds a lock on its session row, so the
// events of a session are numbered and evaluated one at a time.
type Tx struct {
	tx pgx.Tx
}

// InTx runs fn in a transaction.
func (s *Store) InTx(ctx context.Context, fn func(*Tx) error) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error { return fn(&Tx{tx}) })
}

// SessionRow is the mutable session state during ingestion.
type SessionRow struct {
	ID, EmpID, OrgID, Title, Project, Model, Risk string
	StartedAt, LastEventAt                        time.Time
	EndedAt                                       *time.Time
	EventCount, NextSeq                           int
}

const lockSession = `SELECT session_id, emp_id, org_id, title, project, model, risk, started_at, last_event_at, ended_at, event_count, next_seq
	FROM sessions WHERE session_id=$1 FOR UPDATE`

// OpenSession locks the session, creating it on first sight.
func (t *Tx) OpenSession(ctx context.Context, id string, emp *Employee, tool string, at time.Time) (*SessionRow, error) {
	scan := func() (*SessionRow, error) {
		var r SessionRow
		err := t.tx.QueryRow(ctx, lockSession, id).Scan(&r.ID, &r.EmpID, &r.OrgID, &r.Title, &r.Project, &r.Model, &r.Risk,
			&r.StartedAt, &r.LastEventAt, &r.EndedAt, &r.EventCount, &r.NextSeq)
		return &r, err
	}
	r, err := scan()
	if !errors.Is(err, pgx.ErrNoRows) {
		return r, err
	}
	var no int64
	if err := t.tx.QueryRow(ctx, `UPDATE organizations SET next_session_no=next_session_no+1 WHERE org_id=$1 RETURNING next_session_no-1`, emp.OrgID).Scan(&no); err != nil {
		return nil, err
	}
	if _, err := t.tx.Exec(ctx, `INSERT INTO sessions(session_id, emp_id, org_id, number, tool, started_at, last_event_at)
		VALUES ($1,$2,$3,$4,$5,$6,$6) ON CONFLICT (session_id) DO NOTHING`, id, emp.ID, emp.OrgID, no, tool, at); err != nil {
		return nil, err
	}
	return scan()
}

// SaveSession writes back the session state. Duration spans first to last event.
func (t *Tx) SaveSession(ctx context.Context, r *SessionRow) error {
	_, err := t.tx.Exec(ctx, `UPDATE sessions SET title=$2, project=$3, model=$4, risk=$5, started_at=$6, last_event_at=$7, ended_at=$8,
		event_count=$9, next_seq=$10, duration_s=GREATEST(0, EXTRACT(EPOCH FROM ($7::timestamptz - $6::timestamptz)))::int WHERE session_id=$1`,
		r.ID, r.Title, r.Project, r.Model, r.Risk, r.StartedAt, r.LastEventAt, r.EndedAt, r.EventCount, r.NextSeq)
	return err
}

// EventExists reports whether this event id was already stored (a retry).
func (t *Tx) EventExists(ctx context.Context, id string) (bool, error) {
	var ok bool
	err := t.tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM events WHERE event_id=$1)`, id).Scan(&ok)
	return ok, err
}

// Prior is an already stored event for the same tool call.
type Prior struct {
	EventID  string
	Payload  map[string]any
	Risk     bool
	Occurred time.Time
}

// PriorToolEvent finds the event recorded for the other half of a tool call.
func (t *Tx) PriorToolEvent(ctx context.Context, sessionID, toolUseID string) (*Prior, error) {
	var p Prior
	err := t.tx.QueryRow(ctx, `SELECT event_id, payload, risk_flag, occurred_at FROM events WHERE session_id=$1 AND tool_use_id=$2`, sessionID, toolUseID).
		Scan(&p.EventID, &p.Payload, &p.Risk, &p.Occurred)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &p, err
}

func (t *Tx) InsertEvent(ctx context.Context, id, sessionID string, c event.Classified, risk bool, seq int, occurred time.Time) error {
	var tu *string
	if c.ToolUseID != "" {
		tu = &c.ToolUseID
	}
	_, err := t.tx.Exec(ctx, `INSERT INTO events(event_id, session_id, type, action, payload, risk_flag, seq, occurred_at, tool_use_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`, id, sessionID, string(c.Type), c.Action, c.Payload, risk, seq, occurred, tu)
	return err
}

func (t *Tx) UpdateEvent(ctx context.Context, id string, payload map[string]any, risk bool, occurred time.Time) error {
	_, err := t.tx.Exec(ctx, `UPDATE events SET payload=$2, risk_flag=$3, occurred_at=$4 WHERE event_id=$1`, id, payload, risk, occurred)
	return err
}

func (t *Tx) InsertAlert(ctx context.Context, id, eventID, sessionID, orgID, source string, m *rules.Match, at time.Time) error {
	_, err := t.tx.Exec(ctx, `INSERT INTO alerts(alert_id, event_id, session_id, org_id, rule, severity, title, description, source, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, id, eventID, sessionID, orgID, m.Rule, string(m.Severity), m.Title, m.Description, source, at)
	return err
}

// Notify announces the change to every backend instance when the transaction commits.
func (t *Tx) Notify(ctx context.Context, n Notice) error { return notify(ctx, t.tx, n) }

func (t *Tx) CountRequests(ctx context.Context, sid string, from, to time.Time) (n int, err error) {
	err = t.tx.QueryRow(ctx, `SELECT count(*) FROM events WHERE session_id=$1 AND occurred_at > $2 AND occurred_at <= $3 AND action='ai.request'`, sid, from, to).Scan(&n)
	return
}

func (t *Tx) CountDeletions(ctx context.Context, sid string, from, to time.Time) (n int, err error) {
	err = t.tx.QueryRow(ctx, `SELECT COALESCE(sum((payload->>'files_deleted')::int),0) FROM events
		WHERE session_id=$1 AND occurred_at > $2 AND occurred_at <= $3 AND action='terminal.exec'`, sid, from, to).Scan(&n)
	return
}

func (t *Tx) RuleFired(ctx context.Context, sid, rule string, from, to time.Time) (ok bool, err error) {
	err = t.tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM alerts WHERE session_id=$1 AND rule=$2 AND created_at > $3 AND created_at <= $4)`, sid, rule, from, to).Scan(&ok)
	return
}

// Listen delivers notices from all instances until ctx ends. onReady runs each
// time the connection is (re)established, since notices may have been missed.
func (s *Store) Listen(ctx context.Context, onReady func(), fn func(Notice)) error {
	conn, err := s.Pool.Acquire(ctx)
	if err != nil {
		return err
	}
	// The connection is taken out of the pool: a pooled one must not keep LISTENing.
	c := conn.Hijack()
	defer c.Close(context.WithoutCancel(ctx))
	if _, err := c.Exec(ctx, `LISTEN `+NotifyChannel); err != nil {
		return err
	}
	onReady()
	for {
		n, err := c.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		var x Notice
		if json.Unmarshal([]byte(n.Payload), &x) == nil {
			fn(x)
		}
	}
}
