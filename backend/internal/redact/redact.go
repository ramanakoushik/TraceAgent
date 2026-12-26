// Package redact removes secrets from events before they reach disk or logs.
package redact

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"traceagent/internal/event"
)

// Placeholder replaces every redacted value.
const Placeholder = "[REDACTED]"

// Pattern is a named secret pattern.
type Pattern struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Pattern string `json:"pattern"`
}

// Builtin patterns. The first four are the ones given in the project report.
var Builtin = []Pattern{
	{"generic_api_key", "Generic API key (sk-…)", `sk-[A-Za-z0-9_\-]{20,}`},
	{"aws_access_key", "AWS access key", `AKIA[0-9A-Z]{16}`},
	{"github_token", "GitHub token", `ghp_[A-Za-z0-9]{36}`},
	{"password_assignment", "Password or secret assignment", `(?i)(password|secret)\s*[:=]\s*\S+`},
	{"stripe_key", "Stripe key", `\b[srp]k_(?:live|test)_[A-Za-z0-9]{10,}`},
	{"github_other", "GitHub app or fine-grained token", `\b(?:gh[ousr]_[A-Za-z0-9]{36,}|github_pat_[A-Za-z0-9_]{40,})`},
	{"slack_token", "Slack token", `\bxox[abeoprs]-[A-Za-z0-9\-]{10,}`},
	{"google_api_key", "Google API key", `\bAIza[0-9A-Za-z_\-]{35}`},
	{"jwt", "JSON Web Token", `\beyJ[A-Za-z0-9_\-]{8,}\.eyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}`},
	{"private_key", "Private key block", `-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(?:-----END [A-Z ]*PRIVATE KEY-----|\z)`},
	{"bearer_token", "Bearer token", `(?i)\bbearer\s+[A-Za-z0-9_\-.=+/]{20,}`},
	{"url_credentials", "Credentials in a URL", `[A-Za-z][A-Za-z0-9+.\-]*://[^\s/:@"']+:[^\s/@"']+@`},
	{"quoted_credential", "Quoted credential value", `(?i)(?:passwd|password|secret|api[_-]?key|access[_-]?token|auth[_-]?token|access[_-]?key)["']?\s*[:=]\s*["'][^"'\s]{8,}["']`},
	{"env_credential", "Credential environment variable", `\b[A-Z0-9_]*(?:API_KEY|_TOKEN|SECRET_KEY|ACCESS_KEY|PASSWD)=["']?[A-Za-z0-9_\-/+]{12,}`},
	{"traceagent_token", "TraceAgent personal token", `\bta_[A-Za-z0-9_\-]{40,}`},
}

// sensitiveFields are JSON field names whose values are always removed.
var sensitiveFields = map[string]bool{
	"password": true, "passwd": true, "secret": true, "token": true, "api_key": true, "apikey": true,
	"access_token": true, "refresh_token": true, "auth_token": true, "client_secret": true,
	"private_key": true, "authorization": true, "secret_key": true, "access_key": true,
}

// Config is an organization's redaction configuration.
type Config struct {
	Disabled []string  `json:"disabled"` // built-in pattern ids switched off
	Custom   []Pattern `json:"custom"`
}

// Validate rejects patterns that do not compile or would match everything.
func (c Config) Validate() error {
	if len(c.Custom) > 50 {
		return errors.New("at most 50 custom patterns are allowed")
	}
	known := map[string]bool{}
	for _, b := range Builtin {
		known[b.ID] = true
	}
	for _, d := range c.Disabled {
		if !known[d] {
			return fmt.Errorf("unknown built-in pattern %q", event.Truncate(d, 40))
		}
	}
	for _, p := range c.Custom {
		if strings.TrimSpace(p.Name) == "" || len(p.Name) > 100 {
			return errors.New("each custom pattern needs a name of at most 100 characters")
		}
		if p.Pattern == "" || len(p.Pattern) > 500 {
			return fmt.Errorf("pattern %q must be 1 to 500 characters", p.Name)
		}
		re, err := regexp.Compile(p.Pattern)
		if err != nil {
			return fmt.Errorf("pattern %q is not a valid regular expression", p.Name)
		}
		if re.MatchString("") {
			return fmt.Errorf("pattern %q matches empty text", p.Name)
		}
	}
	return nil
}

// Redactor applies a compiled set of patterns. It is safe for concurrent use.
type Redactor struct{ patterns []*regexp.Regexp }

// New compiles a redactor from the built-ins, an organization's configuration
// and any deployment-wide extra patterns.
func New(cfg Config, extra []Pattern) (*Redactor, error) {
	off := map[string]bool{}
	for _, d := range cfg.Disabled {
		off[d] = true
	}
	r := &Redactor{}
	add := func(p Pattern) error {
		re, err := regexp.Compile(p.Pattern)
		if err != nil {
			return fmt.Errorf("redaction pattern %q: %w", p.Name, err)
		}
		r.patterns = append(r.patterns, re)
		return nil
	}
	for _, p := range Builtin {
		if !off[p.ID] {
			if err := add(p); err != nil {
				return nil, err
			}
		}
	}
	for _, p := range append(append([]Pattern{}, extra...), cfg.Custom...) {
		if err := add(p); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// RedactText replaces every secret in s and reports whether one was found.
func (r *Redactor) RedactText(s string) (string, bool) {
	found := false
	for _, p := range r.patterns {
		if p.MatchString(s) {
			found = true
			s = p.ReplaceAllLiteralString(s, Placeholder)
		}
	}
	return s, found
}

// Redact cleans every string in the envelope and records whether a secret was
// found. A flag already set by the collector is kept.
func (r *Redactor) Redact(e event.Envelope) event.Envelope {
	text := func(s string) string {
		s, f := r.RedactText(clean(s))
		e.SecretFound = e.SecretFound || f
		return s
	}
	e.Tool, e.Cwd, e.Model, e.Title = text(e.Tool), text(e.Cwd), text(e.Model), text(e.Title)
	if e.Payload != nil {
		v, f := r.value(e.Payload)
		e.Payload = v.(map[string]any)
		e.SecretFound = e.SecretFound || f
	}
	return e
}

func (r *Redactor) value(v any) (any, bool) {
	switch x := v.(type) {
	case string:
		return r.RedactText(clean(x))
	case []any:
		out, found := make([]any, len(x)), false
		for i, e := range x {
			c, f := r.value(e)
			out[i], found = c, found || f
		}
		return out, found
	case []string:
		out, found := make([]any, len(x)), false
		for i, e := range x {
			c, f := r.RedactText(clean(e))
			out[i], found = c, found || f
		}
		return out, found
	case map[string]any:
		out, found := make(map[string]any, len(x)), false
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			ck, f := r.RedactText(clean(k))
			found = found || f
			if s, ok := x[k].(string); ok && s != "" && sensitiveFields[strings.ToLower(strings.ReplaceAll(k, "-", "_"))] {
				out[ck] = Placeholder
				found = found || s != Placeholder
				continue
			}
			c, f := r.value(x[k])
			out[ck], found = c, found || f
		}
		return out, found
	}
	return v, false
}

// clean drops bytes PostgreSQL text cannot hold.
func clean(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "")
}
