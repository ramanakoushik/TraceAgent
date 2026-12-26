// Package rules evaluates events against simple, readable alert rules.
package rules

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"

	"traceagent/internal/event"
)

type Severity string

const (
	Critical Severity = "critical"
	High     Severity = "high"
	Medium   Severity = "medium"
	Low      Severity = "low"
)

var rank = map[Severity]int{Low: 1, Medium: 2, High: 3, Critical: 4}

// Rule ids.
const (
	SecretInPrompt = "secret_in_prompt"
	SecretInCode   = "secret_in_code"
	SensitiveFile  = "sensitive_file"
	Destructive    = "destructive_command"
	NewDependency  = "new_dependency"
	Excessive      = "excessive_requests"
	ModelSwitch    = "model_switch"
	LongSession    = "long_session"
	MultiDelete    = "multiple_deletions"
)

// Rule is one configurable alert rule.
type Rule struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Event         string   `json:"event"`
	Description   string   `json:"description"`
	Enabled       bool     `json:"enabled"`
	Severity      Severity `json:"severity"`
	Patterns      []string `json:"patterns,omitempty"`
	PatternKind   string   `json:"pattern_kind,omitempty"` // "regex" or "filename"
	Threshold     int      `json:"threshold,omitempty"`
	ThresholdUnit string   `json:"threshold_unit,omitempty"`
	WindowSeconds int      `json:"window_seconds,omitempty"`
}

// Defaults returns the default rule set: report Table 6.1, the two extra
// alerts shown in Fig 8.4, and the leaked-key-in-code case of section 8.4.
func Defaults() []Rule {
	return []Rule{
		{ID: SecretInPrompt, Name: "Potential API Key Exposure Detected", Event: event.ActionPrompt, Enabled: true, Severity: Critical,
			Description: "An API key, token or password was pasted into a prompt. Uses the redaction patterns."},
		{ID: SecretInCode, Name: "Secret Written To Code", Event: event.ActionCodeEdit, Enabled: true, Severity: High,
			Description: "The agent wrote a value that looks like a secret into a file. Uses the redaction patterns."},
		{ID: SensitiveFile, Name: "Sensitive File Accessed", Event: "file.read / file.uploaded", Enabled: true, Severity: Critical,
			Description: "A file in the sensitive list was read, written, attached or named in a command. Prefix a pattern with ! to exclude it.",
			PatternKind: "filename",
			Patterns: []string{".env", ".env.*", "!.env.example", "!.env.sample", "!.env.template", "credentials", "credentials.*",
				".git-credentials", "secrets.*", "*.pem", "*.key", "*.p12", "*.pfx", "id_rsa", "id_ed25519", "id_ecdsa", ".netrc", ".npmrc", ".pypirc"}},
		{ID: Destructive, Name: "Destructive Shell Command", Event: event.ActionTerminal, Enabled: true, Severity: High,
			Description: "A terminal command matched a destructive pattern such as rm -rf, mkfs or chmod 777.",
			PatternKind: "regex",
			Patterns: []string{
				`\brm\s+(-\S+\s+)*-(\w*[rR]\w*f\w*|\w*f\w*[rR]\w*)(\s|$)`,
				`\brm\s+(-\S+\s+)*(-[rR]|--recursive)\s+(-\S+\s+)*(-f|--force)(\s|$)`,
				`\brm\s+(-\S+\s+)*(-f|--force)\s+(-\S+\s+)*(-[rR]|--recursive)(\s|$)`,
				`\bmkfs(\.\w+)?\b`,
				`\bchmod\s+(-\S+\s+)*0?777\b`,
				`\bdd\s+[^|;&]*\bof=/dev/`,
				`>\s*/dev/(sd|nvme|vd|hd)`,
				`:\(\)\s*\{\s*:\|:&\s*\}\s*;`,
				`(?i)\bdrop\s+(table|database|schema)\b`,
				`(?i)\bRemove-Item\b.*-Recurse\b.*-Force\b`,
			}},
		{ID: NewDependency, Name: "Dependency Manifest Changed", Event: event.ActionCodeEdit, Enabled: true, Severity: Medium,
			Description: "A dependency manifest was edited. Review new packages before trusting them.",
			PatternKind: "filename",
			Patterns:    []string{"package.json", "requirements.txt", "go.mod", "pyproject.toml", "Pipfile", "Gemfile", "Cargo.toml", "pom.xml", "build.gradle"}},
		{ID: Excessive, Name: "Excessive AI Requests", Event: event.ActionRequest, Enabled: true, Severity: High,
			Description: "More AI requests than the threshold were made in one session within the window.",
			Threshold:   30, ThresholdUnit: "requests", WindowSeconds: 60},
		{ID: ModelSwitch, Name: "Model Switched During Session", Event: event.ActionRequest, Enabled: true, Severity: Low,
			Description: "The model differs from the one the session was using."},
		{ID: LongSession, Name: "Long Session Duration", Event: "session", Enabled: true, Severity: Medium,
			Description: "The session has lasted longer than the threshold. Raised once per session.",
			Threshold:   180, ThresholdUnit: "minutes"},
		{ID: MultiDelete, Name: "Multiple File Deletions", Event: event.ActionTerminal, Enabled: true, Severity: High,
			Description: "At least this many files were deleted within the window.",
			Threshold:   5, ThresholdUnit: "files", WindowSeconds: 60},
	}
}

// Override holds the editable part of a rule, stored per organization.
type Override struct {
	ID            string   `json:"id"`
	Enabled       bool     `json:"enabled"`
	Severity      Severity `json:"severity"`
	Patterns      []string `json:"patterns,omitempty"`
	Threshold     int      `json:"threshold,omitempty"`
	WindowSeconds int      `json:"window_seconds,omitempty"`
}

// Merge validates overrides and applies them to the defaults.
func Merge(overrides []Override) ([]Rule, error) {
	rs := Defaults()
	idx := map[string]int{}
	for i, r := range rs {
		idx[r.ID] = i
	}
	for _, o := range overrides {
		i, ok := idx[o.ID]
		if !ok {
			return nil, fmt.Errorf("unknown rule %q", event.Truncate(o.ID, 40))
		}
		r := &rs[i]
		if rank[o.Severity] == 0 {
			return nil, fmt.Errorf("rule %q: severity must be critical, high, medium or low", r.Name)
		}
		r.Enabled, r.Severity = o.Enabled, o.Severity
		if r.PatternKind != "" {
			if len(o.Patterns) > 100 {
				return nil, fmt.Errorf("rule %q: at most 100 patterns are allowed", r.Name)
			}
			r.Patterns = nil
			for _, p := range o.Patterns {
				if p = strings.TrimSpace(p); p == "" {
					continue
				}
				if err := checkPattern(r.PatternKind, p); err != nil {
					return nil, fmt.Errorf("rule %q: %w", r.Name, err)
				}
				r.Patterns = append(r.Patterns, p)
			}
		}
		if r.Threshold > 0 {
			if o.Threshold < 1 || o.Threshold > 100000 {
				return nil, fmt.Errorf("rule %q: threshold must be between 1 and 100000", r.Name)
			}
			r.Threshold = o.Threshold
		}
		if r.WindowSeconds > 0 {
			if o.WindowSeconds < 1 || o.WindowSeconds > 86400 {
				return nil, fmt.Errorf("rule %q: window must be between 1 and 86400 seconds", r.Name)
			}
			r.WindowSeconds = o.WindowSeconds
		}
	}
	return rs, nil
}

func checkPattern(kind, p string) error {
	if len(p) > 500 {
		return errors.New("patterns must be at most 500 characters")
	}
	if kind == "regex" {
		re, err := regexp.Compile(p)
		if err != nil {
			return fmt.Errorf("%q is not a valid regular expression", p)
		}
		if re.MatchString("") {
			return fmt.Errorf("%q matches empty text", p)
		}
		return nil
	}
	if _, err := path.Match(strings.TrimPrefix(p, "!"), "x"); err != nil {
		return fmt.Errorf("%q is not a valid file name pattern", p)
	}
	return nil
}

// Session is the session state rules compare an event against.
type Session struct {
	ID        string
	Model     string
	StartedAt time.Time
}

// Input is one event being evaluated.
type Input struct {
	event.Classified
	Model       string // model in use, when the event reports the main agent's
	SecretFound bool
	OccurredAt  time.Time
}

// History answers questions about earlier events of the same session. The
// event being evaluated is not yet stored and is never included.
type History interface {
	CountRequests(ctx context.Context, sessionID string, from, to time.Time) (int, error)
	CountDeletions(ctx context.Context, sessionID string, from, to time.Time) (int, error)
	RuleFired(ctx context.Context, sessionID, rule string, from, to time.Time) (bool, error)
}

// Match is a rule that fired.
type Match struct {
	Rule        string
	Severity    Severity
	Title       string
	Description string
}

// Engine is a compiled rule set, safe for concurrent use.
type Engine struct {
	rules map[string]Rule
	regex map[string][]*regexp.Regexp
}

// NewEngine compiles rules.
func NewEngine(rs []Rule) (*Engine, error) {
	e := &Engine{rules: map[string]Rule{}, regex: map[string][]*regexp.Regexp{}}
	for _, r := range rs {
		e.rules[r.ID] = r
		if r.PatternKind == "regex" {
			for _, p := range r.Patterns {
				re, err := regexp.Compile(p)
				if err != nil {
					return nil, fmt.Errorf("rule %s: %w", r.ID, err)
				}
				e.regex[r.ID] = append(e.regex[r.ID], re)
			}
		}
	}
	return e, nil
}

// Check evaluates every enabled rule. An event yields at most one alert, so
// the most severe match is returned and the others are named in it.
func (e *Engine) Check(ctx context.Context, in Input, s Session, h History) (*Match, error) {
	var all []Match
	fire := func(id, desc string) {
		r := e.rules[id]
		all = append(all, Match{Rule: id, Severity: r.Severity, Title: r.Name, Description: desc})
	}
	on := func(id string) bool { return e.rules[id].Enabled }
	p := in.Payload

	if in.Action == event.ActionPrompt && in.SecretFound && on(SecretInPrompt) {
		fire(SecretInPrompt, "Sensitive token pattern detected in prompt")
	}
	if in.Action == event.ActionCodeEdit && in.SecretFound && on(SecretInCode) {
		fire(SecretInCode, "Secret value written to "+text(p, "file_path"))
	}
	if on(SensitiveFile) {
		if f := e.sensitive(in); f != "" {
			fire(SensitiveFile, "Agent accessed "+f)
		}
	}
	if in.Action == event.ActionTerminal {
		cmd := text(p, "command")
		if on(Destructive) {
			for _, re := range e.regex[Destructive] {
				if re.MatchString(cmd) {
					fire(Destructive, "Command: "+event.Truncate(oneLine(cmd), 200))
					break
				}
			}
		}
		if n, _ := p["files_deleted"].(int); n > 0 && on(MultiDelete) {
			r := e.rules[MultiDelete]
			from := in.OccurredAt.Add(-time.Duration(r.WindowSeconds) * time.Second)
			prev, err := h.CountDeletions(ctx, s.ID, from, in.OccurredAt)
			if err != nil {
				return nil, err
			}
			if prev+n >= r.Threshold {
				fired, err := h.RuleFired(ctx, s.ID, MultiDelete, from, in.OccurredAt)
				if err != nil {
					return nil, err
				}
				if !fired {
					fire(MultiDelete, fmt.Sprintf("%d files deleted within %s", prev+n, window(r.WindowSeconds)))
				}
			}
		}
	}
	if in.Action == event.ActionCodeEdit && on(NewDependency) {
		if f := text(p, "file_path"); matchName(e.rules[NewDependency].Patterns, f) {
			fire(NewDependency, event.Base(f)+" was changed by the agent")
		}
	}
	if in.Action == event.ActionRequest && on(Excessive) {
		r := e.rules[Excessive]
		from := in.OccurredAt.Add(-time.Duration(r.WindowSeconds) * time.Second)
		prev, err := h.CountRequests(ctx, s.ID, from, in.OccurredAt)
		if err != nil {
			return nil, err
		}
		if prev+1 > r.Threshold {
			fired, err := h.RuleFired(ctx, s.ID, Excessive, from, in.OccurredAt)
			if err != nil {
				return nil, err
			}
			if !fired {
				fire(Excessive, fmt.Sprintf("%d requests within %s", prev+1, window(r.WindowSeconds)))
			}
		}
	}
	if in.Type == event.TypeResponse && in.Model != "" && s.Model != "" && in.Model != s.Model && on(ModelSwitch) {
		fire(ModelSwitch, fmt.Sprintf("Model changed from %s to %s", s.Model, in.Model))
	}
	if on(LongSession) && !s.StartedAt.IsZero() {
		limit := time.Duration(e.rules[LongSession].Threshold) * time.Minute
		if in.OccurredAt.Sub(s.StartedAt) > limit {
			fired, err := h.RuleFired(ctx, s.ID, LongSession, time.Time{}, in.OccurredAt)
			if err != nil {
				return nil, err
			}
			if !fired {
				fire(LongSession, "Session duration exceeded "+window(int(limit.Seconds())))
			}
		}
	}

	if len(all) == 0 {
		return nil, nil
	}
	best := 0
	for i := range all {
		if rank[all[i].Severity] > rank[all[best].Severity] {
			best = i
		}
	}
	m := all[best]
	var also []string
	for i := range all {
		if i != best {
			also = append(also, all[i].Title)
		}
	}
	if len(also) > 0 {
		m.Description += ". Also matched: " + strings.Join(also, ", ")
	}
	return &m, nil
}

var (
	mentionRe = regexp.MustCompile(`(?:^|\s)@("[^"]+"|\S+)`)
	tokenRe   = regexp.MustCompile("[^\\s\"'`=;|&<>(){}@,:]+")
)

// sensitive returns the first sensitive file an event touches, or "".
func (e *Engine) sensitive(in Input) string {
	pats := e.rules[SensitiveFile].Patterns
	p := in.Payload
	var names []string
	switch in.Type {
	case event.TypeFile, event.TypeCode:
		names = strings.Split(text(p, "file_path"), ", ")
	case event.TypePrompt: // attached or @-mentioned files are uploaded to the model
		if a, ok := p["attachments"].([]string); ok {
			names = append(names, a...)
		}
		for _, m := range mentionRe.FindAllStringSubmatch(text(p, "text"), -1) {
			names = append(names, strings.TrimRight(strings.Trim(m[1], `"`), ".,;:!?)"))
		}
	case event.TypeTerminal:
		names = tokenRe.FindAllString(text(p, "command"), -1)
	case event.TypeTool:
		if m, ok := p["input"].(map[string]any); ok {
			names = append(names, text(m, "path"), text(m, "file_path"))
		}
	}
	for _, n := range names {
		if matchName(pats, n) {
			return event.Truncate(n, 200)
		}
	}
	return ""
}

func matchName(patterns []string, file string) bool {
	base := strings.ToLower(event.Base(file))
	if base == "" {
		return false
	}
	hit := false
	for _, p := range patterns {
		neg := strings.HasPrefix(p, "!")
		if ok, _ := path.Match(strings.ToLower(strings.TrimPrefix(p, "!")), base); ok {
			if neg {
				return false
			}
			hit = true
		}
	}
	return hit
}

func text(m map[string]any, k string) string { s, _ := m[k].(string); return s }

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func window(sec int) string {
	switch {
	case sec%3600 == 0:
		return plural(sec/3600, "hour")
	case sec%60 == 0:
		return plural(sec/60, "minute")
	}
	return plural(sec, "second")
}

func plural(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

// Badge is the session risk level derived from its most severe alert.
func Badge(s Severity) string {
	switch s {
	case Critical:
		return "critical"
	case High, Medium:
		return "warning"
	}
	return "safe"
}
