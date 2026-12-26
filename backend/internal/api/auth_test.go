package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"traceagent/internal/store"
)

type fakeStore map[string]*store.Employee

func (f fakeStore) EmployeeByTokenHash(_ context.Context, h string) (*store.Employee, error) {
	if e, ok := f[h]; ok {
		return e, nil
	}
	return nil, store.ErrNotFound
}

// UT-06
func TestTokenVerifier(t *testing.T) {
	now := time.Now()
	good, gh := NewToken()
	expired, eh := NewToken()
	disabled, dh := NewToken()
	unknown, _ := NewToken()
	v := TokenVerifier{fakeStore{gh: {ID: "1", Status: "active", TokenExpiresAt: now.Add(time.Hour)}, eh: {Status: "active", TokenExpiresAt: now},
		dh: {Status: "disabled", TokenExpiresAt: now.Add(time.Hour)}}, func() time.Time { return now }}
	if e, err := v.Verify(context.Background(), good); err != nil || e.ID != "1" {
		t.Fatal(err)
	}
	s := &Server{auth: v}
	h := s.user(func(w http.ResponseWriter, _ *http.Request, _ *store.Employee) error { w.WriteHeader(200); return nil })
	for name, tok := range map[string]string{"expired": expired, "disabled": disabled, "unknown": unknown, "empty": "", "garbage": "x"} {
		if _, err := v.Verify(context.Background(), tok); !errors.Is(err, errUnauthorized) {
			t.Errorf("%s accepted", name)
		}
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		w := httptest.NewRecorder()
		if h(w, r); w.Code != 401 {
			t.Errorf("%s: status %d", name, w.Code)
		}
	}
}

func TestCookieNeedsAllowedOrigin(t *testing.T) {
	tok, hash := NewToken()
	s := &Server{origins: map[string]bool{"https://app.test": true}, auth: TokenVerifier{fakeStore{hash: {Status: "active", TokenExpiresAt: time.Now().Add(time.Hour)}}, time.Now}}
	h := s.user(func(w http.ResponseWriter, _ *http.Request, _ *store.Employee) error { w.WriteHeader(200); return nil })
	for origin, want := range map[string]int{"": 403, "https://evil.test": 403, "null": 403, "https://app.test": 200, "http://example.com": 200} {
		r := httptest.NewRequest("POST", "http://example.com/", nil)
		r.AddCookie(&http.Cookie{Name: cookieName, Value: tok})
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		if h(w, r); w.Code != want {
			t.Errorf("origin %q: %d, want %d", origin, w.Code, want)
		}
	}
}

func TestLimiter(t *testing.T) {
	l := &limiter{m: map[string]*bucket{}, rate: 1, max: 2}
	now := time.Now()
	if !l.allow("a", now) || !l.allow("a", now) || l.allow("a", now) || !l.allow("b", now) || !l.allow("a", now.Add(time.Second)) {
		t.Fatal("limit not applied per client")
	}
}
