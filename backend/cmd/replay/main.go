// Command replay is the mock data path: it sends the labelled sample sessions
// through a running backend and reports latency, storage and alert accuracy.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"traceagent/internal/event"
	"traceagent/internal/samples"
	"traceagent/internal/store"
)

type client struct{ base, token string }

func (c client) do(method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	r, err := http.NewRequest(method, c.base+path, body)
	if err != nil {
		return err
	}
	if c.token != "" {
		r.Header.Set("Authorization", "Bearer "+c.token)
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return err
	}
	if res.StatusCode >= 300 {
		return fmt.Errorf("%s %s: %d %s", method, path, res.StatusCode, bytes.TrimSpace(b))
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

type account struct {
	Token    string         `json:"token"`
	Employee store.Employee `json:"employee"`
}

func main() {
	server := flag.String("server", "http://localhost:8080", "backend address")
	flag.Parse()
	if err := run(strings.TrimRight(*server, "/")); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(base string) error {
	pub := client{base: base}
	var boss account
	if err := pub.do("POST", "/api/orgs", map[string]any{"org_name": "TraceAgent Demo", "name": "Demo Employer", "consent": true}, &boss); err != nil {
		return err
	}
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(base, "http")+"/ws", http.Header{"Authorization": {"Bearer " + boss.Token}})
	if err != nil {
		return fmt.Errorf("live stream: %w", err)
	}
	defer conn.Close()
	var mu sync.Mutex
	arrived := map[string]time.Time{}
	go func() {
		for {
			var m struct {
				Type string `json:"type"`
				Data struct {
					ID string `json:"event_id"`
				} `json:"data"`
			}
			if conn.ReadJSON(&m) != nil {
				return
			}
			if m.Type == "event" {
				mu.Lock()
				if _, ok := arrived[m.Data.ID]; !ok {
					arrived[m.Data.ID] = time.Now()
				}
				mu.Unlock()
			}
		}
	}()

	devs := map[string]client{}
	sent, expect := map[string]time.Time{}, map[string]string{}
	list := samples.Load()
	now := time.Now()
	for _, s := range list {
		c, ok := devs[s.Developer]
		if !ok {
			var a account
			if err := pub.do("POST", "/api/orgs/join", map[string]any{"org_id": boss.Employee.OrgID, "name": s.Developer, "consent": true}, &a); err != nil {
				return err
			}
			c = client{base, a.Token}
			devs[s.Developer] = c
		}
		for _, e := range s.Envelopes(now) {
			t := time.Now()
			if err := c.do("POST", "/api/events", e.Envelope, nil); err != nil {
				return err
			}
			if e.Event != event.KindSessionStart && e.Event != event.KindSessionEnd {
				mu.Lock()
				sent[e.EventID] = t
				mu.Unlock()
				expect[e.EventID] = e.Expect
			}
		}
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		mu.Lock()
		n := len(arrived)
		mu.Unlock()
		if n >= len(sent) {
			break
		}
	}
	mu.Lock()
	defer mu.Unlock()
	var lat []float64
	for id, t := range sent {
		a, ok := arrived[id]
		if !ok {
			return fmt.Errorf("event %s never reached the live stream", id)
		}
		lat = append(lat, float64(a.Sub(t).Microseconds())/1000)
	}
	sort.Float64s(lat)

	admin := client{base, boss.Token}
	var ss struct {
		Sessions []store.Session `json:"sessions"`
	}
	if err := admin.do("GET", "/api/sessions?limit=200", nil, &ss); err != nil {
		return err
	}
	size, hits, missed, wrong := 0, 0, 0, 0
	for _, s := range ss.Sessions {
		var evs struct {
			Events []store.Event `json:"events"`
		}
		if err := admin.do("GET", "/api/sessions/"+s.ID+"/events", nil, &evs); err != nil {
			return err
		}
		for _, e := range evs.Events {
			b, _ := json.Marshal(e)
			size += len(b)
			if bytes.Contains(b, []byte(samples.FakeKey)) {
				return errors.New("a secret was stored without redaction")
			}
			got := ""
			if e.Alert != nil {
				got = e.Alert.Rule
			}
			switch want := expect[e.ID]; {
			case got == want && want != "":
				hits++
			case got == want:
			default:
				if want != "" {
					missed++
				} else {
					wrong++
				}
				fmt.Printf("mismatch: event %s expected rule %q, got %q\n", e.ID, want, got)
			}
		}
	}
	fmt.Printf("Sessions replayed      %d (%d events)\n", len(ss.Sessions), len(sent))
	fmt.Printf("End-to-end latency     median %.1f ms, p95 %.1f ms, max %.1f ms\n", lat[len(lat)/2], lat[len(lat)*95/100], lat[len(lat)-1])
	fmt.Printf("Storage per session    %.1f KB on average (these samples are short)\n", float64(size)/1024/float64(len(ss.Sessions)))
	fmt.Printf("Alert accuracy         %d of %d labelled actions matched, %d missed, %d unexpected\n", hits, hits+missed, missed, wrong)
	fmt.Printf("\nSign in to the dashboard to see them (demo data only):\n  employer token  %s\n", boss.Token)
	if missed+wrong > 0 {
		return errors.New("alerts do not match the labels")
	}
	return nil
}
