// Package store is the PostgreSQL storage module.
package store

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrations embed.FS

// NotifyChannel carries change notices between backend instances.
const NotifyChannel = "traceagent"

var ErrNotFound = errors.New("not found")

type Store struct{ Pool *pgxpool.Pool }

// Open connects to PostgreSQL, waiting up to wait for it to accept connections.
func Open(ctx context.Context, url string, wait time.Duration) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, errors.New("DATABASE_URL is not a valid PostgreSQL URL") // never echo credentials
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(wait)
	for {
		pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		err = pool.Ping(pctx)
		cancel()
		if err == nil {
			return &Store{Pool: pool}, nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			pool.Close()
			return nil, fmt.Errorf("database not reachable: %w", err)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func (s *Store) Close() { s.Pool.Close() }

// Migrate applies pending migrations. An advisory lock lets several backend
// instances start at once.
func (s *Store) Migrate(ctx context.Context) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7283910)`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (name TEXT PRIMARY KEY, applied_at TIMESTAMPTZ NOT NULL DEFAULT now())`); err != nil {
			return err
		}
		names, err := fs.Glob(migrations, "migrations/*.sql")
		if err != nil {
			return err
		}
		sort.Strings(names)
		for _, n := range names {
			var done bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE name=$1)`, n).Scan(&done); err != nil {
				return err
			}
			if done {
				continue
			}
			sql, err := migrations.ReadFile(n)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, string(sql)); err != nil {
				return fmt.Errorf("migration %s: %w", n, err)
			}
			if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations(name) VALUES ($1)`, n); err != nil {
				return err
			}
		}
		return nil
	})
}

// Employee is an authenticated principal.
type Employee struct {
	ID             string    `json:"emp_id"`
	OrgID          string    `json:"org_id"`
	OrgName        string    `json:"org_name"`
	Name           string    `json:"name"`
	Role           string    `json:"role"`
	Status         string    `json:"status"`
	Consent        bool      `json:"consent"`
	TokenExpiresAt time.Time `json:"token_expires_at"`
	CreatedAt      time.Time `json:"created_at"`
}

func (e *Employee) Employer() bool { return e.Role == "employer" }

const empCols = `e.emp_id, e.org_id, o.name, e.name, e.role, e.status, e.consent, e.token_expires_at, e.created_at`

func scanEmp(r pgx.Row) (*Employee, error) {
	var e Employee
	err := r.Scan(&e.ID, &e.OrgID, &e.OrgName, &e.Name, &e.Role, &e.Status, &e.Consent, &e.TokenExpiresAt, &e.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &e, err
}

// CreateOrg creates an organization and its employer in one transaction.
func (s *Store) CreateOrg(ctx context.Context, orgID, orgName string, e Employee, tokenHash string) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO organizations(org_id, name) VALUES ($1,$2)`, orgID, orgName); err != nil {
			return err
		}
		return insertEmp(ctx, tx, e, tokenHash)
	})
}

type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

func insertEmp(ctx context.Context, q execer, e Employee, hash string) error {
	_, err := q.Exec(ctx, `INSERT INTO employees(emp_id, org_id, name, role, token_hash, consent, token_expires_at, consent_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7, CASE WHEN $6 THEN now() END)`, e.ID, e.OrgID, e.Name, e.Role, hash, e.Consent, e.TokenExpiresAt)
	return err
}

// AddEmployee inserts an employee. ErrNotFound means the organization does not exist.
func (s *Store) AddEmployee(ctx context.Context, e Employee, hash string) error {
	err := insertEmp(ctx, s.Pool, e, hash)
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23503" {
		return ErrNotFound
	}
	return err
}

func (s *Store) EmployeeByTokenHash(ctx context.Context, hash string) (*Employee, error) {
	return scanEmp(s.Pool.QueryRow(ctx, `SELECT `+empCols+` FROM employees e JOIN organizations o USING (org_id) WHERE e.token_hash=$1`, hash))
}

// EmployeeInOrg fetches an employee only if they belong to orgID.
func (s *Store) EmployeeInOrg(ctx context.Context, orgID, empID string) (*Employee, error) {
	return scanEmp(s.Pool.QueryRow(ctx, `SELECT `+empCols+` FROM employees e JOIN organizations o USING (org_id) WHERE e.emp_id=$1 AND e.org_id=$2`, empID, orgID))
}

// EmployeeByID is for the operator command line only: it is not org-scoped.
func (s *Store) EmployeeByID(ctx context.Context, empID string) (*Employee, error) {
	return scanEmp(s.Pool.QueryRow(ctx, `SELECT `+empCols+` FROM employees e JOIN organizations o USING (org_id) WHERE e.emp_id=$1`, empID))
}

func (s *Store) AllEmployers(ctx context.Context) ([]*Employee, error) {
	return s.emps(ctx, `SELECT `+empCols+` FROM employees e JOIN organizations o USING (org_id) WHERE e.role='employer' ORDER BY o.name, e.name`)
}

func (s *Store) Employees(ctx context.Context, orgID string) ([]*Employee, error) {
	return s.emps(ctx, `SELECT `+empCols+` FROM employees e JOIN organizations o USING (org_id) WHERE e.org_id=$1 ORDER BY e.created_at`, orgID)
}

func (s *Store) emps(ctx context.Context, sql string, args ...any) ([]*Employee, error) {
	rows, err := s.Pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (*Employee, error) { return scanEmp(r) })
}

func (s *Store) SetToken(ctx context.Context, empID, hash string, expires time.Time) error {
	return s.one(ctx, `UPDATE employees SET token_hash=$2, token_expires_at=$3 WHERE emp_id=$1`, empID, hash, expires)
}

func (s *Store) SetConsent(ctx context.Context, empID string, consent bool) error {
	return s.one(ctx, `UPDATE employees SET consent=$2, consent_at=CASE WHEN $2 THEN now() END WHERE emp_id=$1`, empID, consent)
}

func (s *Store) SetStatus(ctx context.Context, empID, status string) error {
	return s.one(ctx, `UPDATE employees SET status=$2 WHERE emp_id=$1`, empID, status)
}

func (s *Store) one(ctx context.Context, sql string, args ...any) error {
	t, err := s.Pool.Exec(ctx, sql, args...)
	if err == nil && t.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// OrgConfig returns the raw redaction and alert rule configuration.
func (s *Store) OrgConfig(ctx context.Context, orgID string) (redaction, rules json.RawMessage, err error) {
	err = s.Pool.QueryRow(ctx, `SELECT redaction, alert_rules FROM organizations WHERE org_id=$1`, orgID).Scan(&redaction, &rules)
	return
}

func (s *Store) SetRedaction(ctx context.Context, orgID string, v any) error {
	return s.one(ctx, `UPDATE organizations SET redaction=$2 WHERE org_id=$1`, orgID, v)
}

func (s *Store) SetRules(ctx context.Context, orgID string, v any) error {
	return s.one(ctx, `UPDATE organizations SET alert_rules=$2 WHERE org_id=$1`, orgID, v)
}

// CloseIdle closes sessions with no activity since the cutoff, for tools that
// never report a session end, and returns a notice for each.
func (s *Store) CloseIdle(ctx context.Context, cutoff time.Time) (int, error) {
	n := 0
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `UPDATE sessions SET ended_at=last_event_at
			WHERE ended_at IS NULL AND last_event_at < $1 RETURNING org_id, emp_id, session_id`, cutoff)
		if err != nil {
			return err
		}
		notices, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Notice, error) {
			var x Notice
			return x, r.Scan(&x.OrgID, &x.EmpID, &x.SessionID)
		})
		if err != nil {
			return err
		}
		n = len(notices)
		for _, x := range notices {
			if err := notify(ctx, tx, x); err != nil {
				return err
			}
		}
		return nil
	})
	return n, err
}

// Notice says which rows changed. It holds identifiers only, because NOTIFY
// payloads are limited to 8000 bytes.
type Notice struct {
	OrgID     string `json:"o"`
	EmpID     string `json:"e"`
	SessionID string `json:"s"`
	EventID   string `json:"v,omitempty"`
	AlertID   string `json:"a,omitempty"`
}

func notify(ctx context.Context, q execer, n Notice) error {
	b, _ := json.Marshal(n)
	_, err := q.Exec(ctx, `SELECT pg_notify($1,$2)`, NotifyChannel, string(b))
	return err
}
