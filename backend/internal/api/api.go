// Package api is the REST and WebSocket interface of the backend.
package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"traceagent/internal/event"
	"traceagent/internal/hub"
	"traceagent/internal/ingest"
	"traceagent/internal/otlp"
	"traceagent/internal/redact"
	"traceagent/internal/rules"
	"traceagent/internal/store"
	"traceagent/internal/telemetry"
)

const (
	maxJSON   = 1 << 20
	maxIngest = 16 << 20
	maxBatch  = 500
)

// Config configures the HTTP interface.
type Config struct {
	Origins      []string
	PublicURL    string // address collectors and browsers use to reach the backend
	SecureCookie bool
	TrustProxy   bool
	AllowSignup  bool
	TokenTTL     time.Duration
	DownloadsDir string
}

// Server holds the handlers' dependencies.
type Server struct {
	cfg     Config
	store   *store.Store
	ingest  *ingest.Service
	hub     *hub.Hub
	tel     *telemetry.Telemetry
	auth    TokenVerifier
	origins map[string]bool
	limit   *limiter
}

func New(cfg Config, st *store.Store, in *ingest.Service, h *hub.Hub, t *telemetry.Telemetry) *Server {
	s := &Server{cfg: cfg, store: st, ingest: in, hub: h, tel: t, auth: TokenVerifier{st, time.Now}, origins: map[string]bool{},
		limit: &limiter{m: map[string]*bucket{}, rate: 20.0 / 60, max: 20}}
	for _, o := range cfg.Origins {
		s.origins[strings.TrimRight(o, "/")] = true
	}
	return s
}

type authed func(w http.ResponseWriter, r *http.Request, e *store.Employee) error

// Handler returns the routes. Everything needs a token except the health
// check, sign-up, joining, signing in and downloading the collector.
func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /healthz", s.healthz)
	m.HandleFunc("GET /install.sh", s.installScript)
	m.HandleFunc("GET /downloads/{file}", s.download)

	m.HandleFunc("POST /api/orgs", s.public(s.createOrg))
	m.HandleFunc("POST /api/orgs/join", s.public(s.joinOrg))
	m.HandleFunc("POST /api/auth/login", s.public(s.login))
	m.HandleFunc("POST /api/auth/logout", func(w http.ResponseWriter, _ *http.Request) {
		s.setCookie(w, "", time.Unix(0, 0))
		w.WriteHeader(http.StatusNoContent)
	})

	m.HandleFunc("GET /api/me", s.user(s.me))
	m.HandleFunc("PATCH /api/me", s.user(s.patchMe))
	m.HandleFunc("POST /api/me/token", s.user(s.rotateToken))

	m.HandleFunc("POST /api/events", s.user(s.postEvents))
	m.HandleFunc("POST /v1/logs", s.user(s.otlpLogs))
	m.HandleFunc("POST /v1/metrics", s.user(ignoreOTLP))
	m.HandleFunc("POST /v1/traces", s.user(ignoreOTLP))
	m.HandleFunc("GET /api/collector/config", s.user(s.collectorConfig))

	m.HandleFunc("GET /api/sessions", s.user(s.listSessions))
	m.HandleFunc("GET /api/sessions/summary", s.user(s.sessionSummary))
	m.HandleFunc("GET /api/sessions/{id}", s.user(s.getSession))
	m.HandleFunc("GET /api/sessions/{id}/events", s.user(s.sessionEvents))
	m.HandleFunc("PUT /api/sessions/{id}/star", s.user(s.star(true)))
	m.HandleFunc("DELETE /api/sessions/{id}/star", s.user(s.star(false)))

	m.HandleFunc("GET /api/alerts", s.user(s.listAlerts))
	m.HandleFunc("GET /api/alerts/summary", s.user(s.alertSummary))
	m.HandleFunc("PATCH /api/alerts/{id}", s.employer(s.patchAlert))

	m.HandleFunc("GET /api/employees", s.employer(s.listEmployees))
	m.HandleFunc("PATCH /api/employees/{id}", s.employer(s.patchEmployee))
	m.HandleFunc("POST /api/employees/{id}/token", s.employer(s.reissueToken))
	m.HandleFunc("GET /api/analytics", s.employer(s.analytics))
	m.HandleFunc("GET /api/settings/rules", s.employer(s.getRules))
	m.HandleFunc("PUT /api/settings/rules", s.employer(s.putRules))
	m.HandleFunc("GET /api/settings/redaction", s.employer(s.getRedaction))
	m.HandleFunc("PUT /api/settings/redaction", s.employer(s.putRedaction))

	m.HandleFunc("GET /ws", s.user(s.ws))
	return s.middleware(m)
}

// apiError is an error with a status that is safe to show to the client.
type apiError struct {
	status int
	msg    string
}

func (e apiError) Error() string { return e.msg }

func bad(format string, a ...any) error {
	return apiError{http.StatusBadRequest, fmt.Sprintf(format, a...)}
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	var ae apiError
	var mbe *http.MaxBytesError
	switch {
	case errors.As(err, &ae):
	case errors.As(err, &mbe):
		ae = apiError{http.StatusRequestEntityTooLarge, "request is too large"}
	case errors.Is(err, store.ErrNotFound):
		ae = apiError{http.StatusNotFound, "not found"}
	case errors.Is(err, errUnauthorized):
		ae = apiError{http.StatusUnauthorized, "unauthorized"}
	case r.Context().Err() != nil:
		return // the client left
	default:
		slog.ErrorContext(r.Context(), "request failed", "route", r.Pattern, "error", err)
		ae = apiError{http.StatusInternalServerError, "something went wrong on the server"}
	}
	writeJSON(w, ae.status, map[string]string{"error": ae.msg})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func ok(w http.ResponseWriter, v any) error { writeJSON(w, http.StatusOK, v); return nil }

func readJSON(w http.ResponseWriter, r *http.Request, v any) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxJSON))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return err
		}
		return bad("invalid JSON body")
	}
	return nil
}

func (s *Server) public(h func(http.ResponseWriter, *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.limit.allow(s.clientIP(r), time.Now()) {
			w.Header().Set("Retry-After", "60")
			s.fail(w, r, apiError{http.StatusTooManyRequests, "too many attempts, try again in a minute"})
			return
		}
		if err := h(w, r); err != nil {
			s.fail(w, r, err)
		}
	}
}

func (s *Server) user(h authed) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok, cookie := credential(r)
		// A browser attaches the cookie by itself, so state changes must also
		// come from the dashboard's own origin.
		if cookie && r.Method != http.MethodGet && !s.originAllowed(r) {
			s.fail(w, r, apiError{http.StatusForbidden, "request origin is not allowed"})
			return
		}
		e, err := s.auth.Verify(r.Context(), tok)
		if err != nil {
			if errors.Is(err, errUnauthorized) {
				slog.WarnContext(r.Context(), "rejected token", "route", r.Pattern, "client", s.clientIP(r))
			}
			s.fail(w, r, err)
			return
		}
		if err := h(w, r, e); err != nil {
			s.fail(w, r, err)
		}
	}
}

func (s *Server) employer(h authed) http.HandlerFunc {
	return s.user(func(w http.ResponseWriter, r *http.Request, e *store.Employee) error {
		if !e.Employer() {
			return apiError{http.StatusForbidden, "only an employer can do this"}
		}
		return h(w, r, e)
	})
}

type recorder struct {
	http.ResponseWriter
	status int
}

func (r *recorder) WriteHeader(c int) {
	if r.status == 0 {
		r.status = c
	}
	r.ResponseWriter.WriteHeader(c)
}

func (r *recorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

func (r *recorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	r.status = http.StatusSwitchingProtocols
	return http.NewResponseController(r.ResponseWriter).Hijack()
}

func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (s *Server) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &recorder{ResponseWriter: w}
		h := rec.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-store")
		h.Set("Referrer-Policy", "no-referrer")
		h.Add("Vary", "Origin")
		if o := r.Header.Get("Origin"); s.origins[o] {
			h.Set("Access-Control-Allow-Origin", o)
			h.Set("Access-Control-Allow-Credentials", "true")
			if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
				h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE")
				h.Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
				h.Set("Access-Control-Max-Age", "600")
				rec.WriteHeader(http.StatusNoContent)
				return
			}
		}
		defer func() {
			if p := recover(); p != nil {
				if p == http.ErrAbortHandler {
					panic(p)
				}
				slog.Error("panic in handler", "route", r.Pattern, "panic", fmt.Sprint(p))
				if rec.status == 0 {
					writeJSON(rec, http.StatusInternalServerError, map[string]string{"error": "something went wrong on the server"})
				}
			}
			if rec.status != http.StatusSwitchingProtocols {
				s.tel.HTTP(context.WithoutCancel(r.Context()), r.Method, r.Pattern, rec.status, time.Since(start))
			}
		}()
		next.ServeHTTP(rec, r)
	})
}

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.store.Pool.Ping(ctx); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// --- onboarding ---

func name(field, v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" || utf8.RuneCountInString(v) > 100 || strings.ContainsRune(v, 0) {
		return "", bad("%s must be 1 to 100 characters", field)
	}
	return v, nil
}

type issued struct {
	Token    string          `json:"token"` // shown once
	Employee *store.Employee `json:"employee"`
}

func (s *Server) newEmployee(orgID, nm, role string, consent bool) (store.Employee, string, string) {
	tok, hash := NewToken()
	return store.Employee{ID: uuid.NewString(), OrgID: orgID, Name: nm, Role: role, Status: "active", Consent: consent,
		TokenExpiresAt: time.Now().UTC().Add(s.cfg.TokenTTL)}, tok, hash
}

func (s *Server) finishOnboarding(w http.ResponseWriter, r *http.Request, id, tok string) error {
	e, err := s.store.EmployeeByID(r.Context(), id)
	if err != nil {
		return err
	}
	s.setCookie(w, tok, e.TokenExpiresAt)
	writeJSON(w, http.StatusCreated, issued{tok, e})
	return nil
}

func (s *Server) createOrg(w http.ResponseWriter, r *http.Request) error {
	if !s.cfg.AllowSignup {
		return apiError{http.StatusForbidden, "creating organizations is turned off on this server"}
	}
	var in struct {
		OrgName string `json:"org_name"`
		Name    string `json:"name"`
		Consent bool   `json:"consent"`
	}
	if err := readJSON(w, r, &in); err != nil {
		return err
	}
	org, err := name("Organization name", in.OrgName)
	if err != nil {
		return err
	}
	nm, err := name("Your name", in.Name)
	if err != nil {
		return err
	}
	e, tok, hash := s.newEmployee(uuid.NewString(), nm, "employer", in.Consent)
	if err := s.store.CreateOrg(r.Context(), e.OrgID, org, e, hash); err != nil {
		return err
	}
	return s.finishOnboarding(w, r, e.ID, tok)
}

func (s *Server) joinOrg(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		OrgID   string `json:"org_id"`
		Name    string `json:"name"`
		Consent bool   `json:"consent"`
	}
	if err := readJSON(w, r, &in); err != nil {
		return err
	}
	id, err := uuid.Parse(strings.TrimSpace(in.OrgID))
	if err != nil {
		return bad("Organization ID is not valid")
	}
	nm, err := name("Your name", in.Name)
	if err != nil {
		return err
	}
	if !in.Consent {
		return bad("You must accept the consent notice to join")
	}
	e, tok, hash := s.newEmployee(id.String(), nm, "employee", true)
	if err := s.store.AddEmployee(r.Context(), e, hash); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return apiError{http.StatusNotFound, "No organization has this ID"}
		}
		return err
	}
	return s.finishOnboarding(w, r, e.ID, tok)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Token string `json:"token"`
	}
	if err := readJSON(w, r, &in); err != nil {
		return err
	}
	tok := strings.TrimSpace(in.Token)
	e, err := s.auth.Verify(r.Context(), tok)
	if errors.Is(err, errUnauthorized) {
		return apiError{http.StatusUnauthorized, "This token is not valid or has expired"}
	}
	if err != nil {
		return err
	}
	s.setCookie(w, tok, e.TokenExpiresAt)
	return ok(w, e)
}

func (s *Server) me(w http.ResponseWriter, _ *http.Request, e *store.Employee) error {
	return ok(w, struct {
		*store.Employee
		ServerURL string `json:"server_url"`
	}{e, s.cfg.PublicURL})
}

func (s *Server) patchMe(w http.ResponseWriter, r *http.Request, e *store.Employee) error {
	var in struct {
		Consent *bool `json:"consent"`
	}
	if err := readJSON(w, r, &in); err != nil {
		return err
	}
	if in.Consent == nil {
		return bad("consent is required")
	}
	if err := s.store.SetConsent(r.Context(), e.ID, *in.Consent); err != nil {
		return err
	}
	e.Consent = *in.Consent
	return s.me(w, r, e)
}

func (s *Server) issue(ctx context.Context, e *store.Employee) (issued, error) {
	tok, hash := NewToken()
	e.TokenExpiresAt = time.Now().UTC().Add(s.cfg.TokenTTL)
	return issued{tok, e}, s.store.SetToken(ctx, e.ID, hash, e.TokenExpiresAt)
}

func (s *Server) rotateToken(w http.ResponseWriter, r *http.Request, e *store.Employee) error {
	out, err := s.issue(r.Context(), e)
	if err != nil {
		return err
	}
	if _, cookie := credential(r); cookie {
		s.setCookie(w, out.Token, e.TokenExpiresAt)
	}
	return ok(w, out)
}

// --- ingestion ---

func requireConsent(e *store.Employee) error {
	if !e.Consent {
		return apiError{http.StatusForbidden, "consent_required"}
	}
	return nil
}

type rejection struct {
	Index   int    `json:"index"`
	EventID string `json:"event_id,omitempty"`
	Error   string `json:"error"`
}

func (s *Server) postEvents(w http.ResponseWriter, r *http.Request, e *store.Employee) error {
	depth, _ := strconv.ParseInt(r.Header.Get("X-TraceAgent-Queue-Depth"), 10, 64)
	dropped, _ := strconv.ParseInt(r.Header.Get("X-TraceAgent-Dropped"), 10, 64)
	if depth >= 0 && dropped >= 0 {
		s.tel.CollectorReport(e.ID, min(depth, 1e6), min(dropped, 1e6))
	}
	if err := requireConsent(e); err != nil {
		return err
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxIngest))
	if err != nil {
		return err
	}
	var evs []json.RawMessage
	if t := strings.TrimLeft(string(body), " \t\r\n"); strings.HasPrefix(t, "[") {
		if json.Unmarshal(body, &evs) != nil {
			return bad("invalid JSON body")
		}
	} else {
		evs = []json.RawMessage{body}
	}
	if len(evs) == 0 || len(evs) > maxBatch {
		return bad("send between 1 and %d events", maxBatch)
	}
	accepted, rejected := 0, []rejection{}
	for i, raw := range evs {
		var env event.Envelope
		if json.Unmarshal(raw, &env) != nil {
			s.tel.Rejected(r.Context())
			rejected = append(rejected, rejection{i, "", "event is not valid JSON"})
			continue
		}
		err := s.ingest.Receive(r.Context(), e, env)
		var inv ingest.ErrInvalid
		if errors.As(err, &inv) {
			rejected = append(rejected, rejection{i, event.Truncate(env.EventID, 40), inv.Reason})
			continue
		}
		if err != nil {
			return err // temporary: the collector re-sends the batch, stored events are skipped
		}
		accepted++
	}
	status := http.StatusAccepted
	if accepted == 0 {
		status = http.StatusBadRequest
	}
	writeJSON(w, status, map[string]any{"accepted": accepted, "rejected": rejected})
	return nil
}

func (s *Server) otlpLogs(w http.ResponseWriter, r *http.Request, e *store.Employee) error {
	if err := requireConsent(e); err != nil {
		return err
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxIngest)
	req, isJSON, err := otlp.ReadLogs(r)
	if errors.Is(err, otlp.ErrMediaType) {
		return apiError{http.StatusUnsupportedMediaType, err.Error()}
	}
	if err != nil {
		return bad("invalid OTLP request")
	}
	for _, env := range otlp.Convert(req, time.Now().UTC()) {
		var inv ingest.ErrInvalid
		if err := s.ingest.Receive(r.Context(), e, env); err != nil && !errors.As(err, &inv) {
			return apiError{http.StatusServiceUnavailable, "temporarily unavailable"} // OTLP clients retry 503
		}
	}
	otlp.WriteOK(w, isJSON)
	return nil
}

// ignoreOTLP accepts metrics and traces, which exporters may send alongside
// logs, without recording them.
func ignoreOTLP(w http.ResponseWriter, r *http.Request, _ *store.Employee) error {
	otlp.WriteOK(w, strings.HasPrefix(r.Header.Get("Content-Type"), "application/json"))
	return nil
}

// collectorConfig gives the collector the organization's redaction rules, so
// its on-disk queue is cleaned with the same patterns the backend uses.
func (s *Server) collectorConfig(w http.ResponseWriter, r *http.Request, e *store.Employee) error {
	c, err := s.ingest.Config(r.Context(), e.OrgID)
	if err != nil {
		return err
	}
	red := redact.Config{Disabled: c.Redaction.Disabled, Custom: append(append([]redact.Pattern{}, s.ingest.Extra...), c.Redaction.Custom...)}
	return ok(w, map[string]any{"consent": e.Consent, "redaction": red, "name": e.Name, "org_name": e.OrgName, "token_expires_at": e.TokenExpiresAt})
}

// --- sessions ---

func oneOf(v, field string, allowed ...string) error {
	if v == "" {
		return nil
	}
	for _, a := range allowed {
		if v == a {
			return nil
		}
	}
	return bad("%s must be one of %s", field, strings.Join(allowed, ", "))
}

func pageParams(r *http.Request, def, maxLimit int) (limit, offset int, err error) {
	limit = def
	q := r.URL.Query()
	if v := q.Get("limit"); v != "" {
		if limit, err = strconv.Atoi(v); err != nil || limit < 1 || limit > maxLimit {
			return 0, 0, bad("limit must be between 1 and %d", maxLimit)
		}
	}
	if v := q.Get("offset"); v != "" {
		if offset, err = strconv.Atoi(v); err != nil || offset < 0 || offset > 1e9 {
			return 0, 0, bad("offset must be zero or more")
		}
	}
	return limit, offset, nil
}

func timeParam(r *http.Request, k string) (*time.Time, error) {
	v := r.URL.Query().Get(k)
	if v == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return nil, bad("%s must be an RFC 3339 time", k)
	}
	return &t, nil
}

func pathID(r *http.Request) (string, error) {
	u, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		return "", store.ErrNotFound
	}
	return u.String(), nil
}

func (s *Server) listSessions(w http.ResponseWriter, r *http.Request, e *store.Employee) error {
	q := r.URL.Query()
	f := store.SessionFilter{Query: strings.TrimSpace(strings.ReplaceAll(q.Get("q"), "\x00", "")), Tool: q.Get("tool"), Risk: q.Get("risk"),
		Ongoing: q.Get("ongoing") == "true", Starred: q.Get("starred") == "true"}
	if len(f.Query) > 200 || len(f.Tool) > 100 {
		return bad("search is too long")
	}
	if err := oneOf(f.Risk, "risk", "safe", "warning", "critical"); err != nil {
		return err
	}
	if v := q.Get("emp_id"); v != "" {
		u, err := uuid.Parse(v)
		if err != nil {
			return bad("emp_id must be a UUID")
		}
		f.EmpID = u.String()
	}
	var err error
	if f.From, err = timeParam(r, "from"); err != nil {
		return err
	}
	if f.To, err = timeParam(r, "to"); err != nil {
		return err
	}
	if f.Limit, f.Offset, err = pageParams(r, 50, 200); err != nil {
		return err
	}
	list, total, err := s.store.Sessions(r.Context(), e.Viewer(), f)
	if err != nil {
		return err
	}
	return ok(w, map[string]any{"sessions": list, "total": total})
}

func (s *Server) sessionSummary(w http.ResponseWriter, r *http.Request, e *store.Employee) error {
	x, err := s.store.SessionSummary(r.Context(), e.Viewer())
	if err != nil {
		return err
	}
	return ok(w, x)
}

func (s *Server) visibleSession(r *http.Request, e *store.Employee) (*store.Session, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	return s.store.Session(r.Context(), e.Viewer(), id)
}

func (s *Server) getSession(w http.ResponseWriter, r *http.Request, e *store.Employee) error {
	x, err := s.visibleSession(r, e)
	if err != nil {
		return err
	}
	return ok(w, x)
}

func (s *Server) sessionEvents(w http.ResponseWriter, r *http.Request, e *store.Employee) error {
	x, err := s.visibleSession(r, e)
	if err != nil {
		return err
	}
	limit, offset, err := pageParams(r, 1000, 1000)
	if err != nil {
		return err
	}
	evs, err := s.store.Events(r.Context(), x.ID, limit, offset)
	if err != nil {
		return err
	}
	return ok(w, map[string]any{"events": evs, "total": x.EventCount})
}

func (s *Server) star(on bool) authed {
	return func(w http.ResponseWriter, r *http.Request, e *store.Employee) error {
		x, err := s.visibleSession(r, e)
		if err != nil {
			return err
		}
		if err := s.store.SetStar(r.Context(), e.ID, x.ID, on); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
}

// --- alerts ---

func (s *Server) listAlerts(w http.ResponseWriter, r *http.Request, e *store.Employee) error {
	q := r.URL.Query()
	f := store.AlertFilter{Severity: q.Get("severity"), Status: q.Get("status")}
	err := errors.Join(oneOf(f.Severity, "severity", "critical", "high", "medium", "low"),
		oneOf(f.Status, "status", "new", "investigating", "acknowledged", "resolved"))
	if err != nil {
		return err
	}
	if f.From, err = timeParam(r, "from"); err != nil {
		return err
	}
	if f.To, err = timeParam(r, "to"); err != nil {
		return err
	}
	if f.Limit, f.Offset, err = pageParams(r, 50, 200); err != nil {
		return err
	}
	list, total, err := s.store.Alerts(r.Context(), e.Viewer(), f)
	if err != nil {
		return err
	}
	return ok(w, map[string]any{"alerts": list, "total": total})
}

// alertSummary counts alerts by severity in a period and in the equally long
// period before it.
func (s *Server) alertSummary(w http.ResponseWriter, r *http.Request, e *store.Employee) error {
	to := time.Now().UTC()
	from := to.AddDate(0, 0, -7)
	if v, err := timeParam(r, "to"); err != nil {
		return err
	} else if v != nil {
		to = *v
	}
	if v, err := timeParam(r, "from"); err != nil {
		return err
	} else if v != nil {
		from = *v
	}
	if !from.Before(to) {
		return bad("from must be before to")
	}
	cur, err := s.store.AlertCounts(r.Context(), e.Viewer(), from, to)
	if err != nil {
		return err
	}
	prev, err := s.store.AlertCounts(r.Context(), e.Viewer(), from.Add(-to.Sub(from)), from.Add(-time.Microsecond))
	if err != nil {
		return err
	}
	return ok(w, map[string]any{"current": cur, "previous": prev})
}

func (s *Server) patchAlert(w http.ResponseWriter, r *http.Request, e *store.Employee) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var in struct {
		Status string `json:"status"`
	}
	if err := readJSON(w, r, &in); err != nil {
		return err
	}
	if in.Status == "" {
		return bad("status is required")
	}
	if err := oneOf(in.Status, "status", "new", "investigating", "acknowledged", "resolved"); err != nil {
		return err
	}
	a, err := s.store.SetAlertStatus(r.Context(), e.Viewer(), id, in.Status)
	if err != nil {
		return err
	}
	return ok(w, a)
}

// --- administration ---

func (s *Server) listEmployees(w http.ResponseWriter, r *http.Request, e *store.Employee) error {
	l, err := s.store.Employees(r.Context(), e.OrgID)
	if err != nil {
		return err
	}
	return ok(w, map[string]any{"employees": l})
}

func (s *Server) otherEmployee(r *http.Request, e *store.Employee) (*store.Employee, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	if id == e.ID {
		return nil, bad("Use the account page for your own account")
	}
	return s.store.EmployeeInOrg(r.Context(), e.OrgID, id)
}

func (s *Server) patchEmployee(w http.ResponseWriter, r *http.Request, e *store.Employee) error {
	t, err := s.otherEmployee(r, e)
	if err != nil {
		return err
	}
	var in struct {
		Status string `json:"status"`
	}
	if err := readJSON(w, r, &in); err != nil {
		return err
	}
	if in.Status != "active" && in.Status != "disabled" {
		return bad("status must be active or disabled")
	}
	if err := s.store.SetStatus(r.Context(), t.ID, in.Status); err != nil {
		return err
	}
	slog.InfoContext(r.Context(), "employee status changed", "org_id", e.OrgID, "by", e.ID, "emp_id", t.ID, "status", in.Status)
	t.Status = in.Status
	return ok(w, t)
}

func (s *Server) reissueToken(w http.ResponseWriter, r *http.Request, e *store.Employee) error {
	t, err := s.otherEmployee(r, e)
	if err != nil {
		return err
	}
	out, err := s.issue(r.Context(), t)
	if err != nil {
		return err
	}
	slog.InfoContext(r.Context(), "token reissued", "org_id", e.OrgID, "by", e.ID, "emp_id", t.ID)
	return ok(w, out)
}

func (s *Server) analytics(w http.ResponseWriter, r *http.Request, e *store.Employee) error {
	days := 30
	if v := r.URL.Query().Get("days"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 366 {
			return bad("days must be between 1 and 366")
		}
		days = n
	}
	loc := time.UTC
	if v := r.URL.Query().Get("tz"); v != "" {
		if l, err := time.LoadLocation(v); err == nil && v != "Local" {
			loc = l // a zone this server does not know falls back to UTC
		}
	}
	n := time.Now().In(loc)
	from := time.Date(n.Year(), n.Month(), n.Day()-days+1, 0, 0, 0, 0, loc)
	a, err := s.store.Analytics(r.Context(), e.OrgID, from)
	if err != nil {
		return err
	}
	return ok(w, a)
}

func (s *Server) getRules(w http.ResponseWriter, r *http.Request, e *store.Employee) error {
	c, err := s.ingest.Config(r.Context(), e.OrgID)
	if err != nil {
		return err
	}
	return ok(w, map[string]any{"rules": c.Rules, "defaults": rules.Defaults()})
}

func (s *Server) putRules(w http.ResponseWriter, r *http.Request, e *store.Employee) error {
	var in struct {
		Rules []rules.Override `json:"rules"`
	}
	if err := readJSON(w, r, &in); err != nil {
		return err
	}
	if in.Rules == nil {
		return bad("rules is required")
	}
	if _, err := rules.Merge(in.Rules); err != nil {
		return bad("%s", err)
	}
	if err := s.store.SetRules(r.Context(), e.OrgID, in.Rules); err != nil {
		return err
	}
	s.ingest.Invalidate(e.OrgID)
	slog.InfoContext(r.Context(), "alert rules changed", "org_id", e.OrgID, "by", e.ID)
	return s.getRules(w, r, e)
}

func (s *Server) getRedaction(w http.ResponseWriter, r *http.Request, e *store.Employee) error {
	c, err := s.ingest.Config(r.Context(), e.OrgID)
	if err != nil {
		return err
	}
	cfg := c.Redaction
	if cfg.Disabled == nil {
		cfg.Disabled = []string{}
	}
	if cfg.Custom == nil {
		cfg.Custom = []redact.Pattern{}
	}
	return ok(w, map[string]any{"builtin": redact.Builtin, "disabled": cfg.Disabled, "custom": cfg.Custom})
}

func (s *Server) putRedaction(w http.ResponseWriter, r *http.Request, e *store.Employee) error {
	var in redact.Config
	if err := readJSON(w, r, &in); err != nil {
		return err
	}
	if err := in.Validate(); err != nil {
		return bad("%s", err)
	}
	if err := s.store.SetRedaction(r.Context(), e.OrgID, in); err != nil {
		return err
	}
	s.ingest.Invalidate(e.OrgID)
	slog.InfoContext(r.Context(), "redaction rules changed", "org_id", e.OrgID, "by", e.ID)
	return s.getRedaction(w, r, e)
}

// --- real time ---

func (s *Server) ws(w http.ResponseWriter, r *http.Request, e *store.Employee) error {
	tok, cookie := credential(r)
	origin := func(r *http.Request) bool { return !cookie || s.originAllowed(r) }
	s.hub.Serve(w, r, e.Viewer(), origin, func(ctx context.Context) bool {
		_, err := s.auth.Verify(ctx, tok)
		return !errors.Is(err, errUnauthorized) // a database hiccup is not a revoked token
	})
	return nil
}

// --- collector downloads ---

func (s *Server) download(w http.ResponseWriter, r *http.Request) {
	f := r.PathValue("file")
	if s.cfg.DownloadsDir == "" || !strings.HasPrefix(f, "traceagent-collector-") || strings.ContainsAny(f, `/\`) {
		http.NotFound(w, r)
		return
	}
	file, err := os.Open(filepath.Join(s.cfg.DownloadsDir, f))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(10 * time.Minute))
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, f, st.ModTime(), file)
}

func (s *Server) installScript(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	fmt.Fprintf(w, installSh, "'"+strings.ReplaceAll(s.cfg.PublicURL, "'", `'\''`)+"'")
}

const installSh = `#!/bin/sh
# Installs the TraceAgent collector for the current user. It changes nothing
# else; run "traceagent-collector setup" afterwards to connect your AI tools.
set -eu
server=%s
os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$os" in linux|darwin) ;; *) echo "Unsupported system: $os" >&2; exit 1;; esac
case "$(uname -m)" in
  x86_64|amd64) arch=amd64;;
  aarch64|arm64) arch=arm64;;
  *) echo "Unsupported processor: $(uname -m)" >&2; exit 1;;
esac
dir="$HOME/.local/bin"
mkdir -p "$dir"
tmp=$(mktemp "$dir/.traceagent.XXXXXX")
trap 'rm -f "$tmp"' EXIT
curl -fsSL "$server/downloads/traceagent-collector-$os-$arch" -o "$tmp"
chmod 755 "$tmp"
mv "$tmp" "$dir/traceagent-collector"
echo "Installed $dir/traceagent-collector"
echo "Next, run:"
echo "  $dir/traceagent-collector setup --server $server"
`
