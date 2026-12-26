// Package collector is the program on a developer's machine that turns agent
// activity into events and forwards them to the backend.
package collector

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"traceagent/internal/redact"
)

// Config is the collector's local configuration file.
type Config struct {
	Server    string        `json:"server"`
	Token     string        `json:"token"`
	Paused    bool          `json:"paused"`
	Insecure  bool          `json:"insecure,omitempty"`
	Hooks     bool          `json:"claude_hooks"` // hooks are primary; matching telemetry is skipped
	OTLPHTTP  string        `json:"otlp_http_addr"`
	OTLPGRPC  string        `json:"otlp_grpc_addr"`
	Redaction redact.Config `json:"redaction"` // last copy of the organization's patterns
}

// Dir is where configuration and the queue live.
func Dir() (string, error) {
	if d := os.Getenv("TRACEAGENT_HOME"); d != "" {
		return d, nil
	}
	d, err := os.UserConfigDir()
	return filepath.Join(d, "traceagent"), err
}

// ErrNotSetUp means setup has not been run.
var ErrNotSetUp = errors.New("the collector is not set up; run: traceagent-collector setup --server <address>")

func Load(dir string) (*Config, error) {
	b, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotSetUp
	}
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("config.json is damaged: %w", err)
	}
	return &c, nil
}

func (c *Config) Save(dir string) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(dir, "config.json"), append(b, '\n'), 0o600)
}

// update changes the saved configuration without disturbing other fields.
func update(dir string, fn func(*Config)) error {
	c, err := Load(dir)
	if err != nil {
		return err
	}
	fn(c)
	return c.Save(dir)
}

// writeFile replaces a file atomically.
func writeFile(path string, b []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := f.Chmod(mode); err != nil && !errors.Is(err, errors.ErrUnsupported) {
		f.Close()
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// CheckServer validates the backend address. Plain HTTP is allowed only to
// this machine unless the user insists.
func CheckServer(raw string, insecure bool) (string, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(raw), "/"))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", errors.New("the server address must start with https:// or http://")
	}
	if u.Scheme == "http" && !insecure {
		h := u.Hostname()
		if ip := net.ParseIP(h); h != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return "", errors.New("refusing to send events over plain http; use https, or pass --insecure on a network you trust")
		}
	}
	return u.String(), nil
}
