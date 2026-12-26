package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"traceagent/internal/store"
)

const cookieName = "traceagent_token"

var errUnauthorized = errors.New("unauthorized")

// NewToken creates a personal token. Only its hash is stored. The token has
// 256 random bits, so a fast hash is sufficient.
func NewToken() (token, hash string) {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // never fails on supported platforms
	token = "ta_" + base64.RawURLEncoding.EncodeToString(b)
	return token, HashToken(token)
}

func HashToken(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

type lookup interface {
	EmployeeByTokenHash(ctx context.Context, hash string) (*store.Employee, error)
}

// TokenVerifier authenticates personal tokens.
type TokenVerifier struct {
	Store lookup
	Now   func() time.Time
}

// Verify returns the token's owner, or errUnauthorized if the token is
// unknown, expired, or its owner is disabled.
func (v TokenVerifier) Verify(ctx context.Context, token string) (*store.Employee, error) {
	if !strings.HasPrefix(token, "ta_") || len(token) > 100 {
		return nil, errUnauthorized
	}
	e, err := v.Store.EmployeeByTokenHash(ctx, HashToken(token))
	if errors.Is(err, store.ErrNotFound) {
		return nil, errUnauthorized
	}
	if err != nil {
		return nil, err
	}
	if e.Status != "active" || !v.Now().Before(e.TokenExpiresAt) {
		return nil, errUnauthorized
	}
	return e, nil
}

// credential extracts the token from the Authorization header, or from the
// dashboard's HttpOnly cookie.
func credential(r *http.Request) (token string, cookie bool) {
	if h := r.Header.Get("Authorization"); h != "" {
		scheme, t, _ := strings.Cut(h, " ")
		if strings.EqualFold(scheme, "bearer") {
			return strings.TrimSpace(t), false
		}
		return "", false
	}
	if c, err := r.Cookie(cookieName); err == nil {
		return c.Value, true
	}
	return "", false
}

func (s *Server) setCookie(w http.ResponseWriter, token string, expires time.Time) {
	c := &http.Cookie{Name: cookieName, Value: token, Path: "/", HttpOnly: true, Secure: s.cfg.SecureCookie, SameSite: http.SameSiteStrictMode, Expires: expires}
	if token == "" {
		c.MaxAge = -1
	}
	http.SetCookie(w, c)
}

// originAllowed accepts configured dashboard origins and same-origin requests.
func (s *Server) originAllowed(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return false
	}
	if s.origins[o] {
		return true
	}
	u, err := url.Parse(o)
	return err == nil && u.Host != "" && u.Host == r.Host
}

// limiter is a per-client token bucket for the unauthenticated endpoints.
type limiter struct {
	mu   sync.Mutex
	m    map[string]*bucket
	rate float64 // tokens per second
	max  float64
}

type bucket struct {
	n    float64
	last time.Time
}

func (l *limiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.m) > 10000 {
		for k, b := range l.m {
			if now.Sub(b.last).Seconds()*l.rate > l.max {
				delete(l.m, k)
			}
		}
	}
	b := l.m[key]
	if b == nil {
		b = &bucket{l.max, now}
		l.m[key] = b
	}
	b.n = min(l.max, b.n+now.Sub(b.last).Seconds()*l.rate)
	b.last = now
	if b.n < 1 {
		return false
	}
	b.n--
	return true
}

func (s *Server) clientIP(r *http.Request) string {
	if s.cfg.TrustProxy { // the last entry was appended by our own proxy
		if x := r.Header.Values("X-Forwarded-For"); len(x) > 0 {
			parts := strings.Split(x[len(x)-1], ",")
			return strings.TrimSpace(parts[len(parts)-1])
		}
	}
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}
