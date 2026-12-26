package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// EnsureAgent starts the background agent unless one is running.
func EnsureAgent(dir string) error {
	if lockHeld(dir) {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	mode := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if st, err := os.Stat(LogFile(dir)); err == nil && st.Size() > 1<<20 {
		mode |= os.O_TRUNC
	}
	log, err := os.OpenFile(LogFile(dir), mode, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command(exe, "serve", "--idle-exit", "30m")
	cmd.Dir = dir // do not hold the project directory open
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = detached()
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

const marker = "traceagent-collector"

// claudeHooks maps Claude Code hook events to collector event kinds.
var claudeHooks = []struct {
	event, kind string
	tool        bool
}{
	{"SessionStart", "session_start", false},
	{"UserPromptSubmit", "prompt", false},
	{"PreToolUse", "tool", true},
	{"PostToolUse", "tool_result", true},
	{"PostToolUseFailure", "tool_error", true},
	{"Stop", "response", false},
	{"SessionEnd", "session_end", false},
}

func otelEnv(httpAddr string) map[string]string {
	return map[string]string{
		"CLAUDE_CODE_ENABLE_TELEMETRY": "1",
		"OTEL_LOGS_EXPORTER":           "otlp",
		"OTEL_EXPORTER_OTLP_PROTOCOL":  "http/protobuf",
		"OTEL_EXPORTER_OTLP_ENDPOINT":  "http://" + httpAddr,
		"OTEL_LOGS_EXPORT_INTERVAL":    "1000",
	}
}

// ClaudeSettings is the user's Claude Code settings file.
func ClaudeSettings() (string, error) {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return filepath.Join(d, "settings.json"), nil
	}
	h, err := os.UserHomeDir()
	return filepath.Join(h, ".claude", "settings.json"), err
}

// GeminiSettings is the user's Gemini CLI settings file.
func GeminiSettings() (string, error) {
	h, err := os.UserHomeDir()
	return filepath.Join(h, ".gemini", "settings.json"), err
}

func readSettings(path string) (map[string]any, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) || (err == nil && len(bytes.TrimSpace(b)) == 0) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	m := map[string]any{}
	if err := d.Decode(&m); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON, so it was left unchanged: %w", path, err)
	}
	return m, nil
}

// writeSettings saves settings, keeping the previous file as a backup.
func writeSettings(path string, m map[string]any) error {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real // keep a symlinked dotfile a symlink
	}
	mode := os.FileMode(0o600)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
		old, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := writeFile(path+".traceagent-backup", old, mode); err != nil {
			return err
		}
	}
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	if err := e.Encode(m); err != nil {
		return err
	}
	return writeFile(path, b.Bytes(), mode)
}

func removeHooks(m map[string]any) {
	hooks, _ := m["hooks"].(map[string]any)
	for ev, v := range hooks {
		groups, ok := v.([]any)
		if !ok {
			continue
		}
		var keep []any
		for _, g := range groups {
			gm, ok := g.(map[string]any)
			list, ok2 := gm["hooks"].([]any)
			if !ok || !ok2 {
				keep = append(keep, g)
				continue
			}
			var hs []any
			for _, h := range list {
				hm, _ := h.(map[string]any)
				if c, _ := hm["command"].(string); !strings.Contains(c, marker) {
					hs = append(hs, h)
				}
			}
			if len(hs) > 0 {
				gm["hooks"] = hs
				keep = append(keep, gm)
			}
		}
		if len(keep) > 0 {
			hooks[ev] = keep
		} else {
			delete(hooks, ev)
		}
	}
	if hooks != nil && len(hooks) == 0 {
		delete(m, "hooks")
	}
}

// ConfigureClaude adds the hooks and telemetry variables, keeping every other
// setting. A telemetry destination the user already chose is not replaced;
// otelSet is false in that case.
func ConfigureClaude(path, exe, httpAddr string) (otelSet bool, err error) {
	m, err := readSettings(path)
	if err != nil {
		return false, err
	}
	removeHooks(m)
	hooks, ok := m["hooks"].(map[string]any)
	if !ok {
		hooks = map[string]any{}
		m["hooks"] = hooks
	}
	for _, h := range claudeHooks {
		g := map[string]any{"hooks": []any{map[string]any{"type": "command", "command": shellQuote(exe) + " --event " + h.kind, "timeout": 10}}}
		if h.tool {
			g["matcher"] = "*"
		}
		list, _ := hooks[h.event].([]any)
		hooks[h.event] = append(list, g)
	}
	env, _ := m["env"].(map[string]any)
	if env == nil {
		env = map[string]any{}
	}
	want := otelEnv(httpAddr)
	otelSet = true
	for _, k := range []string{"OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", "OTEL_LOGS_EXPORTER"} {
		if v, ok := env[k].(string); (ok && v != want[k]) || (!ok && os.Getenv(k) != "" && os.Getenv(k) != want[k]) {
			otelSet = false
		}
	}
	if otelSet {
		for k, v := range want {
			env[k] = v
		}
		m["env"] = env
	}
	return otelSet, writeSettings(path, m)
}

// UnconfigureClaude removes what ConfigureClaude added.
func UnconfigureClaude(path, httpAddr string) error {
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	m, err := readSettings(path)
	if err != nil {
		return err
	}
	removeHooks(m)
	if env, ok := m["env"].(map[string]any); ok {
		want := otelEnv(httpAddr)
		if env["OTEL_EXPORTER_OTLP_ENDPOINT"] == want["OTEL_EXPORTER_OTLP_ENDPOINT"] {
			for k, v := range want {
				if env[k] == v {
					delete(env, k)
				}
			}
		}
		if len(env) == 0 {
			delete(m, "env")
		}
	}
	return writeSettings(path, m)
}

// ConfigureGemini points Gemini CLI's telemetry at the local receiver.
func ConfigureGemini(path, httpAddr string) (bool, error) {
	m, err := readSettings(path)
	if err != nil {
		return false, err
	}
	t, _ := m["telemetry"].(map[string]any)
	if t == nil {
		t = map[string]any{}
	}
	ep := "http://" + httpAddr
	if v, ok := t["otlpEndpoint"].(string); ok && v != ep && t["enabled"] == true {
		return false, nil
	}
	t["enabled"], t["target"], t["otlpEndpoint"], t["otlpProtocol"], t["logPrompts"] = true, "local", ep, "http", true
	delete(t, "outfile") // it would override the endpoint
	m["telemetry"] = t
	return true, writeSettings(path, m)
}

// UnconfigureGemini removes what ConfigureGemini added.
func UnconfigureGemini(path, httpAddr string) error {
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	m, err := readSettings(path)
	if err != nil {
		return err
	}
	if t, ok := m["telemetry"].(map[string]any); !ok || t["otlpEndpoint"] != "http://"+httpAddr {
		return nil
	}
	delete(m, "telemetry")
	return writeSettings(path, m)
}

func shellQuote(s string) string {
	safe := func(r rune) bool {
		return r == '/' || r == '.' || r == '-' || r == '_' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
	}
	if strings.IndexFunc(s, func(r rune) bool { return !safe(r) }) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Login checks a token with the server and saves it.
func Login(ctx context.Context, dir string, c Config) (name, org string, consent bool, err error) {
	prev, _ := os.ReadFile(filepath.Join(dir, "config.json"))
	if err := c.Save(dir); err != nil {
		return "", "", false, err
	}
	a := &Agent{Dir: dir, Client: httpClient(15 * time.Second)}
	rc, err := a.fetchConfig(ctx)
	if err != nil { // leave the previous configuration in place
		if prev != nil {
			_ = writeFile(filepath.Join(dir, "config.json"), prev, 0o600)
		} else {
			_ = os.Remove(filepath.Join(dir, "config.json"))
		}
		return "", "", false, err
	}
	return rc.Name, rc.OrgName, rc.Consent, update(dir, func(c *Config) { c.Redaction = rc.Redaction })
}

// Check reports whether the server is reachable and accepts the token.
func Check(ctx context.Context, dir string) (health bool, err error) {
	a := &Agent{Dir: dir, Client: httpClient(5 * time.Second)}
	if !a.healthy(ctx) {
		return false, errors.New("the server is not reachable")
	}
	_, err = a.fetchConfig(ctx)
	return true, err
}

// Running reports whether the background agent is alive.
func Running(dir string) bool { return lockHeld(dir) }

// --- login service ---

const unit = `[Unit]
Description=TraceAgent collector

[Service]
ExecStart="%s" serve
Restart=on-failure
RestartSec=5

[Install]
WantedBy=default.target
`

const plist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>Label</key><string>dev.traceagent.collector</string>
  <key>ProgramArguments</key><array><string>%s</string><string>serve</string></array>
  <key>RunAtLoad</key><true/><key>KeepAlive</key><true/>
</dict></plist>
`

// InstallService makes the agent start at login. Gemini CLI needs this because
// it has no hook that could start the agent on demand.
func InstallService(goos, exe string) error {
	h, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	run := func(name string, args ...string) error {
		out, err := exec.Command(name, args...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("%s: %w: %s", name, err, bytes.TrimSpace(out))
		}
		return nil
	}
	switch goos {
	case "linux":
		p := filepath.Join(h, ".config", "systemd", "user", "traceagent-collector.service")
		if err := writeFile(p, fmt.Appendf(nil, unit, exe), 0o644); err != nil {
			return err
		}
		if err := run("systemctl", "--user", "daemon-reload"); err != nil {
			return err
		}
		return run("systemctl", "--user", "enable", "--now", "traceagent-collector.service")
	case "darwin":
		p := filepath.Join(h, "Library", "LaunchAgents", "dev.traceagent.collector.plist")
		if err := writeFile(p, fmt.Appendf(nil, plist, exe), 0o644); err != nil {
			return err
		}
		return run("launchctl", "load", "-w", p)
	}
	return errors.New("not supported on this system; start \"traceagent-collector serve\" at login instead")
}

// UninstallService reverses InstallService if it was used.
func UninstallService(goos string) {
	h, err := os.UserHomeDir()
	if err != nil {
		return
	}
	switch goos {
	case "linux":
		p := filepath.Join(h, ".config", "systemd", "user", "traceagent-collector.service")
		if _, err := os.Stat(p); err == nil {
			_ = exec.Command("systemctl", "--user", "disable", "--now", "traceagent-collector.service").Run()
			_ = os.Remove(p)
		}
	case "darwin":
		p := filepath.Join(h, "Library", "LaunchAgents", "dev.traceagent.collector.plist")
		if _, err := os.Stat(p); err == nil {
			_ = exec.Command("launchctl", "unload", "-w", p).Run()
			_ = os.Remove(p)
		}
	}
}
