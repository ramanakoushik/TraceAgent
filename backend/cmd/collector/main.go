// Command collector is traceagent-collector, the local TraceAgent collector.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"traceagent/internal/collector"
	"traceagent/internal/event"
)

const usage = `traceagent-collector records AI coding sessions for your organization.

  setup --server <address>  connect this machine and configure your AI tools
  token                     replace the personal token after rotating it
  status                    show connection, queue and recording state
  pause | resume            stop or continue recording
  serve                     run the collector in the foreground
  install-service           start the collector when you log in (needed for Gemini CLI)
  uninstall                 remove the hooks, plugin, telemetry settings and local data

Claude Code runs "traceagent-collector --event <kind>" from its hooks, and
OpenCode does so from the TraceAgent plugin.
`

func main() {
	if len(os.Args) > 1 && strings.TrimLeft(os.Args[1], "-") != os.Args[1] && strings.HasPrefix(strings.TrimLeft(os.Args[1], "-"), "event") {
		hook(os.Args[1:])
		return
	}
	if len(os.Args) < 2 {
		fmt.Print(usage)
		os.Exit(2)
	}
	dir, err := collector.Dir()
	if err == nil {
		switch os.Args[1] {
		case "setup":
			err = setup(dir, os.Args[2:])
		case "token":
			err = token(dir)
		case "status":
			err = status(dir)
		case "pause", "resume":
			err = pause(dir, os.Args[1] == "pause")
		case "serve":
			err = serve(dir, os.Args[2:])
		case "install-service":
			var exe string
			if exe, err = executable(); err == nil {
				if err = collector.InstallService(runtime.GOOS, exe); err == nil {
					fmt.Println("The collector now starts when you log in.")
				}
			}
		case "uninstall":
			err = uninstall(dir)
		case "help", "-h", "--help":
			fmt.Print(usage)
		default:
			err = fmt.Errorf("unknown command %q; run traceagent-collector help", os.Args[1])
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// hook records one event. It always succeeds and prints nothing, because
// Claude Code would show output to the model and errors to the developer.
func hook(args []string) {
	now := time.Now()
	fs := flag.NewFlagSet("hook", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	kind := fs.String("event", "", "")
	source := fs.String("source", "", "")
	dir, err := collector.Dir()
	if fs.Parse(args) != nil || err != nil || !event.ValidKind(*kind) {
		return
	}
	fail := func(err error) {
		if f, e := os.OpenFile(collector.LogFile(dir), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); e == nil {
			fmt.Fprintf(f, "time=%s level=ERROR msg=%q event=%s\n", now.Format(time.RFC3339), err, *kind)
			f.Close()
		}
	}
	c, err := collector.Load(dir)
	if err != nil || c.Paused {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, 32<<20))
	if err != nil {
		fail(err)
		return
	}
	var events []event.Envelope
	if *source == "opencode" {
		events, err = collector.FromOpenCode(*kind, raw, now)
	} else {
		events = make([]event.Envelope, 1)
		events[0], err = collector.FromHook(*kind, raw, now)
	}
	if err != nil {
		fail(err)
		return
	}
	for _, e := range events {
		if err := collector.Capture(dir, c, e); err != nil {
			fail(err)
		}
	}
	if err := collector.EnsureAgent(dir); err != nil {
		fail(err)
	}
}

func executable() (string, error) {
	p, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(p)
}

func readToken() (string, error) {
	fmt.Print("Paste your personal token and press Enter: ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	fmt.Println()
	if line = strings.TrimSpace(line); line == "" {
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		return "", errors.New("no token was entered")
	}
	return line, nil
}

func setup(dir string, args []string) error {
	fs := flag.NewFlagSet("setup", flag.ExitOnError)
	server := fs.String("server", "", "address of your TraceAgent server")
	insecure := fs.Bool("insecure", false, "allow plain http to another machine")
	httpAddr := fs.String("otlp-http", "127.0.0.1:4318", "local OTLP/HTTP address")
	grpcAddr := fs.String("otlp-grpc", "127.0.0.1:4317", "local OTLP/gRPC address")
	_ = fs.Parse(args)
	if *server == "" {
		return errors.New("--server is required, for example: traceagent-collector setup --server https://traceagent.example.com")
	}
	addr, err := collector.CheckServer(*server, *insecure)
	if err != nil {
		return err
	}
	exe, err := executable()
	if err != nil {
		return err
	}
	if !strings.Contains(filepath.Base(exe), "traceagent-collector") {
		return errors.New("the program must keep the name traceagent-collector so its hooks can be found again")
	}
	tok, err := readToken()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	name, org, consent, err := collector.Login(ctx, dir, collector.Config{Server: addr, Token: tok, Insecure: *insecure, Hooks: true, OTLPHTTP: *httpAddr, OTLPGRPC: *grpcAddr})
	if err != nil {
		return err
	}
	fmt.Printf("Connected as %s (%s).\n", name, org)
	if !consent {
		fmt.Println("You have not agreed to recording yet. Nothing is recorded until you do so on the Account page.")
	}

	p, err := collector.ClaudeSettings()
	if err != nil {
		return err
	}
	otel, err := collector.ConfigureClaude(p, exe, *httpAddr)
	if err != nil {
		return err
	}
	fmt.Println("Claude Code: added hooks to", p)
	if !otel {
		fmt.Println("Claude Code: kept your existing telemetry destination, so token use, request bursts and mid-turn model changes are not recorded.")
	}
	if p, err = collector.GeminiSettings(); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Dir(p)); err == nil {
		set, err := collector.ConfigureGemini(p, *httpAddr)
		if err != nil {
			return err
		}
		if set {
			fmt.Println("Gemini CLI: enabled telemetry in", p)
			fmt.Println("Gemini CLI: also run \"traceagent-collector install-service\" so the collector is running when you use it.")
		} else {
			fmt.Println("Gemini CLI: kept your existing telemetry destination, so it is not recorded.")
		}
	}
	if p, err = collector.OpenCodeDir(); err != nil {
		return err
	}
	if _, err := os.Stat(p); err == nil {
		file, err := collector.ConfigureOpenCode(p, exe)
		if err != nil {
			return err
		}
		fmt.Println("OpenCode: added a plugin at", file)
		if _, err := os.Stat(filepath.Join(p, "node_modules", "@opencode-ai", "plugin")); err != nil {
			fmt.Printf("OpenCode: if it hangs when you next start it, run this once: npm install --prefix %q @opencode-ai/plugin\n", p)
		}
	}
	fmt.Println("Done. Restart any open AI coding sessions to start recording.")
	return nil
}

func token(dir string) error {
	c, err := collector.Load(dir)
	if err != nil {
		return err
	}
	if c.Token, err = readToken(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	name, org, _, err := collector.Login(ctx, dir, *c)
	if err != nil {
		return err
	}
	fmt.Printf("Token saved. Connected as %s (%s).\n", name, org)
	return nil
}

func status(dir string) error {
	c, err := collector.Load(dir)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	q := collector.NewQueue(dir)
	names, err := q.List()
	if err != nil {
		return err
	}
	yes := func(b bool, y, n string) string {
		if b {
			return y
		}
		return n
	}
	fmt.Println("Server:    ", c.Server)
	_, cerr := collector.Check(ctx, dir)
	if cerr != nil {
		fmt.Println("Connection:", cerr)
	} else {
		fmt.Println("Connection: ok")
	}
	fmt.Println("Recording: ", yes(c.Paused, "paused", "on"))
	fmt.Println("Collector: ", yes(collector.Running(dir), "running", "not running (starts with the next event)"))
	fmt.Printf("Queue:      %d waiting, %d dropped\n", len(names), q.Dropped())
	return nil
}

func pause(dir string, on bool) error {
	c, err := collector.Load(dir)
	if err != nil {
		return err
	}
	c.Paused = on
	if err := c.Save(dir); err != nil {
		return err
	}
	if on {
		fmt.Println("Recording is paused. Nothing is captured until you run: traceagent-collector resume")
	} else {
		fmt.Println("Recording is on.")
	}
	return nil
}

func serve(dir string, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	idle := fs.Duration("idle-exit", 0, "exit after this long without activity")
	_ = fs.Parse(args)
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := (&collector.Agent{Dir: dir, IdleExit: *idle}).Run(ctx)
	if errors.Is(err, collector.ErrRunning) && *idle > 0 {
		return nil // lost a race with another hook's agent
	}
	return err
}

func uninstall(dir string) error {
	c, err := collector.Load(dir)
	if errors.Is(err, collector.ErrNotSetUp) {
		c = &collector.Config{OTLPHTTP: "127.0.0.1:4318"}
	} else if err != nil {
		return err
	}
	p, err := collector.ClaudeSettings()
	if err != nil {
		return err
	}
	if err := collector.UnconfigureClaude(p, c.OTLPHTTP); err != nil {
		return err
	}
	if p, err = collector.GeminiSettings(); err != nil {
		return err
	}
	if err := collector.UnconfigureGemini(p, c.OTLPHTTP); err != nil {
		return err
	}
	if p, err = collector.OpenCodeDir(); err != nil {
		return err
	}
	if err := collector.UnconfigureOpenCode(p); err != nil {
		return err
	}
	collector.UninstallService(runtime.GOOS)
	for _, n := range []string{"queue", "config.json", "dropped", "agent.log", "agent.lock"} {
		if err := os.RemoveAll(filepath.Join(dir, n)); err != nil {
			return err
		}
	}
	_ = os.Remove(dir) // only if nothing else is in it
	fmt.Println("Removed the TraceAgent hooks, plugin, telemetry settings and local data.")
	return nil
}
