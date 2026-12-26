// Package hub is the WebSocket hub that pushes events and alerts to dashboards.
package hub

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"traceagent/internal/store"
)

const (
	sendBuffer = 256
	writeWait  = 10 * time.Second
	pingEvery  = 30 * time.Second
	pongWait   = 70 * time.Second
)

// Message is one push to a dashboard.
type Message struct {
	Type string `json:"type"` // event, alert, session or resync
	Data any    `json:"data,omitempty"`
}

type client struct {
	viewer store.Viewer
	conn   *websocket.Conn
	send   chan []byte
	once   sync.Once
	done   chan struct{}
}

func (c *client) close() { c.once.Do(func() { close(c.done) }) }

// Hub tracks connected clients grouped by organization.
type Hub struct {
	store   *store.Store
	mu      sync.RWMutex
	clients map[string]map[*client]struct{}
	queue   chan store.Notice
	dropped atomic.Int64
	count   atomic.Int64
}

func New(s *store.Store) *Hub {
	return &Hub{store: s, clients: map[string]map[*client]struct{}{}, queue: make(chan store.Notice, 4096)}
}

// Clients is the number of connected dashboards.
func (h *Hub) Clients() int64 { return h.count.Load() }

// QueueDepth is the number of notices waiting to be broadcast.
func (h *Hub) QueueDepth() int64 { return int64(len(h.queue)) }

// Dropped counts clients disconnected because they could not keep up.
func (h *Hub) Dropped() int64 { return h.dropped.Load() }

// Run relays database notices to local clients until ctx ends. Notices come
// from every backend instance, so any of them can serve any dashboard.
func (h *Hub) Run(ctx context.Context) {
	go func() {
		for {
			select {
			case n := <-h.queue:
				h.deliver(ctx, n)
			case <-ctx.Done():
				return
			}
		}
	}()
	for ctx.Err() == nil {
		err := h.store.Listen(ctx, h.resync, func(n store.Notice) {
			if !h.watching(n.OrgID) {
				return
			}
			select {
			case h.queue <- n:
			case <-ctx.Done():
			}
		})
		if ctx.Err() != nil {
			break
		}
		slog.Warn("realtime listener disconnected, retrying", "error", err)
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
		}
	}
	h.mu.Lock()
	for _, set := range h.clients {
		for c := range set {
			c.close()
		}
	}
	h.mu.Unlock()
}

func (h *Hub) watching(org string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients[org]) > 0
}

func (h *Hub) deliver(ctx context.Context, n store.Notice) {
	v := store.Viewer{OrgID: n.OrgID, EmpID: n.EmpID, Role: "employer"}
	if n.AlertID != "" {
		if a, err := h.store.Alert(ctx, v, n.AlertID); err == nil {
			h.Broadcast(n.OrgID, n.EmpID, Message{"alert", a})
		} else if !errors.Is(err, store.ErrNotFound) {
			slog.Warn("load alert for broadcast", "error", err)
		}
	}
	if n.EventID != "" {
		if e, err := h.store.Event(ctx, n.EventID); err == nil {
			h.Broadcast(n.OrgID, n.EmpID, Message{"event", e})
		} else if !errors.Is(err, store.ErrNotFound) {
			slog.Warn("load event for broadcast", "error", err)
		}
	}
	if s, err := h.store.Session(ctx, v, n.SessionID); err == nil {
		h.Broadcast(n.OrgID, n.EmpID, Message{"session", s})
	}
}

// Broadcast sends msg to the organization's employers and to the developer
// whose session it concerns.
func (h *Hub) Broadcast(orgID, empID string, msg Message) {
	b, err := json.Marshal(msg)
	if err != nil {
		slog.Error("encode broadcast", "error", err)
		return
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.clients[orgID] {
		if c.viewer.Role == "employer" || c.viewer.EmpID == empID {
			h.push(c, b)
		}
	}
}

func (h *Hub) push(c *client, b []byte) {
	select {
	case c.send <- b:
	default: // too slow: disconnect, the dashboard reloads when it reconnects
		h.dropped.Add(1)
		c.close()
	}
}

// resync tells every client to reload, because notices may have been missed.
func (h *Hub) resync() {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, set := range h.clients {
		for c := range set {
			h.push(c, []byte(`{"type":"resync"}`))
		}
	}
}

// Serve upgrades a request and blocks until the client leaves. valid is
// re-checked on every ping so a revoked token ends the stream.
func (h *Hub) Serve(w http.ResponseWriter, r *http.Request, v store.Viewer, originOK func(*http.Request) bool, valid func(context.Context) bool) {
	up := websocket.Upgrader{ReadBufferSize: 1024, WriteBufferSize: 4096, CheckOrigin: originOK}
	conn, err := up.Upgrade(w, r, nil)
	if err != nil {
		return // Upgrade already replied
	}
	c := &client{viewer: v, conn: conn, send: make(chan []byte, sendBuffer), done: make(chan struct{})}
	h.mu.Lock()
	if h.clients[v.OrgID] == nil {
		h.clients[v.OrgID] = map[*client]struct{}{}
	}
	h.clients[v.OrgID][c] = struct{}{}
	h.mu.Unlock()
	h.count.Add(1)
	defer func() {
		h.mu.Lock()
		delete(h.clients[v.OrgID], c)
		if len(h.clients[v.OrgID]) == 0 {
			delete(h.clients, v.OrgID)
		}
		h.mu.Unlock()
		h.count.Add(-1)
		conn.Close()
	}()

	go func() { // the dashboard sends nothing; reading handles pongs and close
		defer c.close()
		conn.SetReadLimit(1024)
		_ = conn.SetReadDeadline(time.Now().Add(pongWait))
		conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(pongWait)) })
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()

	tick := time.NewTicker(pingEvery)
	defer tick.Stop()
	for {
		select {
		case b := <-c.send:
			_ = conn.SetWriteDeadline(time.Now().Add(writeWait))
			if conn.WriteMessage(websocket.TextMessage, b) != nil {
				return
			}
		case <-tick.C:
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			ok := valid(ctx)
			cancel()
			if !ok {
				_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "token no longer valid"), time.Now().Add(writeWait))
				return
			}
			if conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeWait)) != nil {
				return
			}
		case <-c.done:
			_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseGoingAway, ""), time.Now().Add(time.Second))
			return
		}
	}
}
