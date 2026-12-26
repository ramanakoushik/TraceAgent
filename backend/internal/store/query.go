package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Session is a session as shown in the dashboard.
type Session struct {
	ID         string     `json:"session_id"`
	Number     int64      `json:"number"`
	EmpID      string     `json:"emp_id"`
	Developer  string     `json:"developer"`
	Title      string     `json:"title"`
	Project    string     `json:"project"`
	Tool       string     `json:"tool"`
	Model      string     `json:"model"`
	StartedAt  time.Time  `json:"started_at"`
	EndedAt    *time.Time `json:"ended_at"`
	DurationS  int        `json:"duration_s"`
	EventCount int        `json:"event_count"`
	Risk       string     `json:"risk"`
	Starred    bool       `json:"starred"`
}

// Event is a stored event as shown in the replay view.
type Event struct {
	ID         string         `json:"event_id"`
	SessionID  string         `json:"session_id"`
	Seq        int            `json:"seq"`
	Type       string         `json:"type"`
	Action     string         `json:"action"`
	Payload    map[string]any `json:"payload"`
	RiskFlag   bool           `json:"risk_flag"`
	OccurredAt time.Time      `json:"occurred_at"`
	CreatedAt  time.Time      `json:"created_at"`
	Alert      *EventAlert    `json:"alert,omitempty"`
}

// EventAlert is the alert summary attached to an event.
type EventAlert struct {
	ID          string `json:"alert_id"`
	Rule        string `json:"rule"`
	Severity    string `json:"severity"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Status      string `json:"status"`
}

// Alert is an alert as shown in the alerts view.
type Alert struct {
	EventAlert
	EventID      string    `json:"event_id"`
	SessionID    string    `json:"session_id"`
	SessionTitle string    `json:"session_title"`
	EmpID        string    `json:"emp_id"`
	Developer    string    `json:"developer"`
	Source       string    `json:"source"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// Viewer scopes every read to an organization and, for employees, to
// themselves.
type Viewer struct{ OrgID, EmpID, Role string }

func (e *Employee) Viewer() Viewer { return Viewer{e.OrgID, e.ID, e.Role} }

type where struct {
	conds []string
	args  []any
}

// add appends a condition; each "?" becomes the next placeholder.
func (w *where) add(cond string, args ...any) {
	for _, a := range args {
		w.args = append(w.args, a)
		cond = strings.Replace(cond, "?", "$"+strconv.Itoa(len(w.args)), 1)
	}
	w.conds = append(w.conds, cond)
}

func (w *where) sql() string { return " WHERE " + strings.Join(w.conds, " AND ") }

// scoped starts a condition list limited to what v may see. Tables alias
// sessions as s.
func scoped(v Viewer) *where {
	w := &where{}
	w.add("s.org_id = ?", v.OrgID)
	if v.Role != "employer" {
		w.add("s.emp_id = ?", v.EmpID)
	}
	return w
}

// SessionFilter narrows the session list.
type SessionFilter struct {
	Query, Tool, Risk, EmpID string
	Ongoing, Starred         bool
	From, To                 *time.Time
	Limit, Offset            int
}

const sessCols = `s.session_id, s.number, s.emp_id, e.name, s.title, s.project, s.tool, s.model, s.started_at, s.ended_at, s.duration_s, s.event_count, s.risk`

func scanSession(r pgx.Row) (Session, error) {
	var s Session
	err := r.Scan(&s.ID, &s.Number, &s.EmpID, &s.Developer, &s.Title, &s.Project, &s.Tool, &s.Model, &s.StartedAt, &s.EndedAt, &s.DurationS, &s.EventCount, &s.Risk, &s.Starred)
	return s, err
}

// jsonText escapes s the way it appears inside a JSON string, which is how
// events.search holds it.
func jsonText(s string) string {
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(s)
	return strings.TrimSuffix(strings.TrimPrefix(b.String(), `"`), "\"\n")
}

var likeEsc = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func (s *Store) Sessions(ctx context.Context, v Viewer, f SessionFilter) ([]Session, int, error) {
	w := scoped(v)
	if f.Query != "" {
		like := "%" + likeEsc.Replace(strings.TrimPrefix(f.Query, "#")) + "%"
		w.add(`(s.title ILIKE ? OR s.project ILIKE ? OR e.name ILIKE ? OR s.number::text ILIKE ?
			OR EXISTS (SELECT 1 FROM events ev WHERE ev.session_id=s.session_id AND ev.search ILIKE ?))`,
			like, like, like, like, "%"+likeEsc.Replace(jsonText(f.Query))+"%")
	}
	if f.Tool != "" {
		w.add("s.tool = ?", f.Tool)
	}
	if f.Risk != "" {
		w.add("s.risk = ?", f.Risk)
	}
	if f.EmpID != "" {
		w.add("s.emp_id = ?", f.EmpID)
	}
	if f.Ongoing {
		w.add("s.ended_at IS NULL")
	}
	if f.From != nil {
		w.add("s.started_at >= ?", *f.From)
	}
	if f.To != nil {
		w.add("s.started_at <= ?", *f.To)
	}
	star := fmt.Sprintf("EXISTS (SELECT 1 FROM session_stars st WHERE st.session_id=s.session_id AND st.emp_id=$%d)", len(w.args)+1)
	w.args = append(w.args, v.EmpID)
	if f.Starred {
		w.add(star)
	}
	from := ` FROM sessions s JOIN employees e ON e.emp_id=s.emp_id` + w.sql()
	var total int
	// The star placeholder is always bound, so reference it in the count too.
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE $`+strconv.Itoa(len(w.args))+`::uuid IS NOT NULL)`+from, w.args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	n := len(w.args)
	rows, err := s.Pool.Query(ctx, `SELECT `+sessCols+`, `+star+from+
		fmt.Sprintf(` ORDER BY s.started_at DESC, s.number DESC LIMIT $%d OFFSET $%d`, n+1, n+2), append(w.args, f.Limit, f.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Session, error) { return scanSession(r) })
	return nonNil(out), total, err
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func (s *Store) Session(ctx context.Context, v Viewer, id string) (*Session, error) {
	w := scoped(v)
	w.add("s.session_id = ?", id)
	w.args = append(w.args, v.EmpID)
	r, err := scanSession(s.Pool.QueryRow(ctx, `SELECT `+sessCols+fmt.Sprintf(`, EXISTS (SELECT 1 FROM session_stars st WHERE st.session_id=s.session_id AND st.emp_id=$%d)`, len(w.args))+
		` FROM sessions s JOIN employees e ON e.emp_id=s.emp_id`+w.sql(), w.args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &r, err
}

// SessionSummary feeds the four cards above the session list (Fig 8.1).
type SessionSummary struct {
	Recorded int      `json:"recorded"`
	Starred  int      `json:"starred"`
	Ongoing  int      `json:"ongoing"`
	Events   int      `json:"events"`
	Tools    []string `json:"tools"`
}

func (s *Store) SessionSummary(ctx context.Context, v Viewer) (SessionSummary, error) {
	w := scoped(v)
	w.args = append(w.args, v.EmpID)
	var r SessionSummary
	err := s.Pool.QueryRow(ctx, fmt.Sprintf(`SELECT count(*), count(st.session_id), count(*) FILTER (WHERE s.ended_at IS NULL),
		COALESCE(sum(s.event_count),0), COALESCE(array_agg(DISTINCT s.tool), '{}')
		FROM sessions s LEFT JOIN session_stars st ON st.session_id=s.session_id AND st.emp_id=$%d`, len(w.args))+w.sql(), w.args...).
		Scan(&r.Recorded, &r.Starred, &r.Ongoing, &r.Events, &r.Tools)
	return r, err
}

func (s *Store) SetStar(ctx context.Context, empID, sessionID string, on bool) error {
	sql := `DELETE FROM session_stars WHERE emp_id=$1 AND session_id=$2`
	if on {
		sql = `INSERT INTO session_stars(emp_id, session_id) VALUES ($1,$2) ON CONFLICT DO NOTHING`
	}
	_, err := s.Pool.Exec(ctx, sql, empID, sessionID)
	return err
}

const eventCols = `ev.event_id, ev.session_id, ev.seq, ev.type, ev.action, ev.payload, ev.risk_flag, ev.occurred_at, ev.created_at,
	a.alert_id, a.rule, a.severity, a.title, a.description, a.status`

func scanEvent(r pgx.Row) (Event, error) {
	var e Event
	var id, rule, sev, title, desc, status *string
	err := r.Scan(&e.ID, &e.SessionID, &e.Seq, &e.Type, &e.Action, &e.Payload, &e.RiskFlag, &e.OccurredAt, &e.CreatedAt, &id, &rule, &sev, &title, &desc, &status)
	if err == nil && id != nil {
		e.Alert = &EventAlert{*id, *rule, *sev, *title, *desc, *status}
	}
	return e, err
}

// Events returns a session's events in replay order. The caller must have
// checked that the viewer may see the session.
func (s *Store) Events(ctx context.Context, sessionID string, limit, offset int) ([]Event, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+eventCols+` FROM events ev LEFT JOIN alerts a USING (event_id)
		WHERE ev.session_id=$1 ORDER BY ev.occurred_at, ev.seq LIMIT $2 OFFSET $3`, sessionID, limit, offset)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Event, error) { return scanEvent(r) })
	return nonNil(out), err
}

func (s *Store) Event(ctx context.Context, id string) (*Event, error) {
	e, err := scanEvent(s.Pool.QueryRow(ctx, `SELECT `+eventCols+` FROM events ev LEFT JOIN alerts a USING (event_id) WHERE ev.event_id=$1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &e, err
}

// AlertFilter narrows the alert list.
type AlertFilter struct {
	Severity, Status string
	From, To         *time.Time
	Limit, Offset    int
}

const alertCols = `a.alert_id, a.rule, a.severity, a.title, a.description, a.status, a.event_id, a.session_id, s.title, s.emp_id, e.name, a.source, a.created_at, a.updated_at`
const alertFrom = ` FROM alerts a JOIN sessions s ON s.session_id=a.session_id JOIN employees e ON e.emp_id=s.emp_id`

func scanAlert(r pgx.Row) (Alert, error) {
	var a Alert
	err := r.Scan(&a.ID, &a.Rule, &a.Severity, &a.Title, &a.Description, &a.Status, &a.EventID, &a.SessionID, &a.SessionTitle, &a.EmpID, &a.Developer, &a.Source, &a.CreatedAt, &a.UpdatedAt)
	return a, err
}

func (f AlertFilter) apply(w *where) {
	if f.Severity != "" {
		w.add("a.severity = ?", f.Severity)
	}
	if f.Status != "" {
		w.add("a.status = ?", f.Status)
	}
	if f.From != nil {
		w.add("a.created_at >= ?", *f.From)
	}
	if f.To != nil {
		w.add("a.created_at <= ?", *f.To)
	}
}

func (s *Store) Alerts(ctx context.Context, v Viewer, f AlertFilter) ([]Alert, int, error) {
	w := scoped(v)
	f.apply(w)
	var total int
	if err := s.Pool.QueryRow(ctx, `SELECT count(*)`+alertFrom+w.sql(), w.args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	n := len(w.args)
	rows, err := s.Pool.Query(ctx, `SELECT `+alertCols+alertFrom+w.sql()+fmt.Sprintf(` ORDER BY a.created_at DESC, a.alert_id LIMIT $%d OFFSET $%d`, n+1, n+2), append(w.args, f.Limit, f.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Alert, error) { return scanAlert(r) })
	return nonNil(out), total, err
}

func (s *Store) Alert(ctx context.Context, v Viewer, id string) (*Alert, error) {
	w := scoped(v)
	w.add("a.alert_id = ?", id)
	a, err := scanAlert(s.Pool.QueryRow(ctx, `SELECT `+alertCols+alertFrom+w.sql(), w.args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &a, err
}

// SetAlertStatus changes an alert in the viewer's organization.
func (s *Store) SetAlertStatus(ctx context.Context, v Viewer, id, status string) (*Alert, error) {
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		n := Notice{OrgID: v.OrgID, AlertID: id}
		err := tx.QueryRow(ctx, `UPDATE alerts a SET status=$3, updated_at=now(), updated_by=$4 FROM sessions s
			WHERE a.alert_id=$1 AND a.org_id=$2 AND s.session_id=a.session_id RETURNING s.emp_id, s.session_id`, id, v.OrgID, status, v.EmpID).Scan(&n.EmpID, &n.SessionID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return notify(ctx, tx, n)
	})
	if err != nil {
		return nil, err
	}
	return s.Alert(ctx, v, id)
}

// AlertCounts returns alerts per severity in [from,to].
func (s *Store) AlertCounts(ctx context.Context, v Viewer, from, to time.Time) (map[string]int, error) {
	w := scoped(v)
	AlertFilter{From: &from, To: &to}.apply(w)
	out := map[string]int{"critical": 0, "high": 0, "medium": 0, "low": 0}
	rows, err := s.Pool.Query(ctx, `SELECT a.severity, count(*)`+alertFrom+w.sql()+` GROUP BY 1`, w.args...)
	if err != nil {
		return nil, err
	}
	var k string
	var n int
	_, err = pgx.ForEachRow(rows, []any{&k, &n}, func() error { out[k] = n; return nil })
	return out, err
}

// Count is a labelled number.
type Count struct {
	Label string `json:"label"`
	Count int    `json:"count"`
}

// DeveloperUsage is one row of the per-developer table.
type DeveloperUsage struct {
	EmpID        string `json:"emp_id"`
	Name         string `json:"name"`
	Sessions     int    `json:"sessions"`
	Events       int    `json:"events"`
	DurationS    int64  `json:"duration_s"`
	LinesAdded   int64  `json:"lines_added"`
	LinesRemoved int64  `json:"lines_removed"`
	Alerts       int    `json:"alerts"`
}

// Analytics is the usage analytics of an organization.
type Analytics struct {
	Sessions     int              `json:"sessions"`
	Developers   int              `json:"developers"`
	Events       int              `json:"events"`
	DurationS    int64            `json:"duration_s"`
	InputTokens  int64            `json:"input_tokens"`
	OutputTokens int64            `json:"output_tokens"`
	LinesAdded   int64            `json:"lines_added"`
	LinesRemoved int64            `json:"lines_removed"`
	Daily        []Count          `json:"daily"`
	Tools        []Count          `json:"tools"`
	EventTypes   []Count          `json:"event_types"`
	Rules        []Count          `json:"rules"`
	ByDeveloper  []DeveloperUsage `json:"by_developer"`
}

// Analytics aggregates sessions started on or after from, a midnight whose
// location sets the day boundaries. They are computed here because browsers and
// PostgreSQL do not always know a time zone by the same name.
func (s *Store) Analytics(ctx context.Context, orgID string, from time.Time) (*Analytics, error) {
	a := &Analytics{}
	if err := s.Pool.QueryRow(ctx, `SELECT count(*), count(DISTINCT emp_id), COALESCE(sum(event_count),0), COALESCE(sum(duration_s),0)
		FROM sessions WHERE org_id=$1 AND started_at>=$2`, orgID, from).Scan(&a.Sessions, &a.Developers, &a.Events, &a.DurationS); err != nil {
		return nil, err
	}
	if err := s.Pool.QueryRow(ctx, `SELECT
		COALESCE(sum((payload->>'input_tokens')::numeric) FILTER (WHERE action='ai.request'),0)::bigint,
		COALESCE(sum((payload->>'output_tokens')::numeric) FILTER (WHERE action='ai.request'),0)::bigint,
		COALESCE(sum((payload->>'lines_added')::numeric),0)::bigint, COALESCE(sum((payload->>'lines_removed')::numeric),0)::bigint
		FROM events JOIN sessions s USING (session_id) WHERE s.org_id=$1 AND s.started_at>=$2`, orgID, from).
		Scan(&a.InputTokens, &a.OutputTokens, &a.LinesAdded, &a.LinesRemoved); err != nil {
		return nil, err
	}
	counts := func(dst *[]Count, sql string, args ...any) error {
		rows, err := s.Pool.Query(ctx, sql, args...)
		if err != nil {
			return err
		}
		c, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Count])
		*dst = nonNil(c)
		return err
	}
	var days []string
	var starts, ends []time.Time
	for d := from; d.Before(time.Now()); {
		next := time.Date(d.Year(), d.Month(), d.Day()+1, 0, 0, 0, 0, d.Location())
		days, starts, ends = append(days, d.Format(time.DateOnly)), append(starts, d), append(ends, next)
		d = next
	}
	if err := counts(&a.Daily, `SELECT d.label, count(s.session_id)::int
		FROM unnest($2::text[], $3::timestamptz[], $4::timestamptz[]) d(label, a, b)
		LEFT JOIN sessions s ON s.org_id=$1 AND s.started_at>=d.a AND s.started_at<d.b
		GROUP BY d.label ORDER BY d.label`, orgID, days, starts, ends); err != nil {
		return nil, err
	}
	if err := counts(&a.Tools, `SELECT tool, count(*)::int FROM sessions WHERE org_id=$1 AND started_at>=$2 GROUP BY 1 ORDER BY 2 DESC, 1`, orgID, from); err != nil {
		return nil, err
	}
	if err := counts(&a.EventTypes, `SELECT ev.type, count(*)::int FROM events ev JOIN sessions s USING (session_id) WHERE s.org_id=$1 AND s.started_at>=$2 GROUP BY 1 ORDER BY 2 DESC, 1`, orgID, from); err != nil {
		return nil, err
	}
	if err := counts(&a.Rules, `SELECT min(a.title), count(*)::int FROM alerts a JOIN sessions s USING (session_id) WHERE s.org_id=$1 AND s.started_at>=$2 GROUP BY a.rule ORDER BY 2 DESC, 1`, orgID, from); err != nil {
		return nil, err
	}
	rows, err := s.Pool.Query(ctx, `
		WITH ss AS (SELECT * FROM sessions WHERE org_id=$1 AND started_at>=$2),
		l AS (SELECT ss.emp_id, sum((payload->>'lines_added')::numeric) a, sum((payload->>'lines_removed')::numeric) r FROM events JOIN ss USING (session_id) WHERE payload ? 'lines_added' GROUP BY 1),
		al AS (SELECT ss.emp_id, count(*) n FROM alerts JOIN ss USING (session_id) GROUP BY 1)
		SELECT e.emp_id::text, e.name, count(*)::int, sum(ss.event_count)::int, sum(ss.duration_s)::bigint,
			COALESCE(min(l.a),0)::bigint, COALESCE(min(l.r),0)::bigint, COALESCE(min(al.n),0)::int
		FROM ss JOIN employees e USING (emp_id) LEFT JOIN l USING (emp_id) LEFT JOIN al USING (emp_id)
		GROUP BY e.emp_id, e.name ORDER BY 3 DESC, 2`, orgID, from)
	if err != nil {
		return nil, err
	}
	d, err := pgx.CollectRows(rows, pgx.RowToStructByPos[DeveloperUsage])
	a.ByDeveloper = nonNil(d)
	return a, err
}
