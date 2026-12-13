// Package transport exposes the gateway client contract over authenticated, versioned local HTTP and WebSocket connections.
package transport

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/gorilla/websocket"
)

const Version = "v1"
const MaxRequestBytes = 1 << 20

type operation struct {
	mu        sync.Mutex
	events    []agent.Event
	base      uint64
	done      chan struct{}
	result    agent.Result
	completed bool
	cancel    func()
}

var operations sync.Map

type Server struct {
	API      client.API
	Token    string
	upgrader websocket.Upgrader
}
type envelope struct {
	Version string          `json:"version"`
	ID      string          `json:"id,omitempty"`
	Op      string          `json:"op"`
	Args    json.RawMessage `json:"args,omitempty"`
}
type response struct {
	Version string     `json:"version"`
	ID      string     `json:"id,omitempty"`
	Result  any        `json:"result,omitempty"`
	Error   *wireError `json:"error,omitempty"`
}
type wireError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func NewServer(api client.API, token string) (*Server, error) {
	if api == nil {
		return nil, errors.New("transport API required")
	}
	if len(token) < 32 {
		return nil, errors.New("authentication token must be at least 32 bytes")
	}
	return &Server{API: api, Token: token, upgrader: websocket.Upgrader{HandshakeTimeout: 5 * time.Second, CheckOrigin: func(r *http.Request) bool { return r.Header.Get("Origin") == "" || sameOrigin(r) }}}, nil
}
func sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	u := strings.TrimPrefix(strings.TrimPrefix(o, "http://"), "https://")
	return strings.EqualFold(u, r.Host)
}
func (s *Server) Handler() http.Handler { return s }
func (s *Server) Listen(addr string) (net.Listener, error) {
	h, _, e := net.SplitHostPort(addr)
	if e != nil {
		return nil, e
	}
	ip := net.ParseIP(h)
	if ip == nil || !ip.IsLoopback() {
		return nil, errors.New("network gateway may bind only to loopback")
	}
	return net.Listen("tcp", addr)
}
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(r) {
		write(w, 401, response{Version: Version, Error: &wireError{"unauthorized", "authentication required"}})
		return
	}
	switch r.URL.Path {
	case "/v1/rpc":
		s.rpc(w, r)
	case "/v1/events":
		s.events(w, r)
	default:
		write(w, 404, response{Version: Version, Error: &wireError{"not_found", "endpoint not found"}})
	}
}
func (s *Server) authorized(r *http.Request) bool {
	v := r.Header.Get("Authorization")
	if !strings.HasPrefix(v, "Bearer ") {
		return false
	}
	a, b := []byte(strings.TrimPrefix(v, "Bearer ")), []byte(s.Token)
	return len(a) == len(b) && subtle.ConstantTimeCompare(a, b) == 1
}
func (s *Server) rpc(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		write(w, 405, response{Version: Version, Error: &wireError{"method", "POST required"}})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBytes)
	defer r.Body.Close()
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	var q envelope
	if d.Decode(&q) != nil {
		write(w, 400, response{Version: Version, Error: &wireError{"bad_request", "invalid request"}})
		return
	}
	if q.Version != Version {
		write(w, 426, response{Version: Version, ID: q.ID, Error: &wireError{"version", "unsupported protocol version"}})
		return
	}
	if d.Decode(&struct{}{}) != io.EOF {
		write(w, 400, response{Version: Version, Error: &wireError{"bad_request", "invalid request"}})
		return
	}
	v, e := s.dispatch(r, q)
	out := response{Version: Version, ID: q.ID, Result: v}
	status := 200
	if e != nil {
		out.Result = nil
		msg := e.Error()
		if len(msg) > 256 {
			msg = msg[:256]
		}
		out.Error = &wireError{"operation_failed", msg}
		status = 400
	}
	write(w, status, out)
}
func write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Upgrade") != "websocket" {
		write(w, 400, response{Version: Version, Error: &wireError{"bad_request", "WebSocket upgrade required"}})
		return
	}
	watchID := r.URL.Query().Get("watch")
	if r.Method != http.MethodGet {
		write(w, 405, response{Version: Version, Error: &wireError{"method", "GET required"}})
		return
	}
	if r.URL.Query().Get("version") != Version {
		write(w, 426, response{Version: Version, Error: &wireError{"version", "unsupported protocol version"}})
		return
	}
	id := r.URL.Query().Get("session")
	after := uint64(0)
	var e error
	if x := r.URL.Query().Get("after"); x != "" {
		after, e = strconv.ParseUint(x, 10, 64)
	}
	if e != nil {
		write(w, 400, response{Version: Version, Error: &wireError{"bad_request", "invalid cursor"}})
		return
	}
	var sub *client.Subscription
	if watchID == "" {
		sub, e = s.API.Subscribe(r.Context(), id, after)
		if e != nil {
			write(w, 400, response{Version: Version, Error: &wireError{"operation_failed", "subscription failed"}})
			return
		}
		defer sub.Close()
	}
	c, e := s.upgrader.Upgrade(w, r, nil)
	if e != nil {
		return
	}
	defer c.Close()
	var o *operation
	if watchID != "" {
		raw, ok := operations.Load(watchID)
		if !ok {
			_ = c.WriteJSON(response{Version: Version, ID: "error", Error: &wireError{"not_found", "operation not found"}})
			return
		}
		o = raw.(*operation)
	}
	_ = c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	init := struct {
		Snapshot client.Snapshot `json:"snapshot"`
		Replay   []client.Event  `json:"replay"`
		Recovery bool            `json:"recovery_required"`
	}{}
	if sub != nil {
		init = struct {
			Snapshot client.Snapshot `json:"snapshot"`
			Replay   []client.Event  `json:"replay"`
			Recovery bool            `json:"recovery_required"`
		}{sub.Snapshot, sub.Replay, sub.RecoveryRequired}
		if c.WriteJSON(response{Version: Version, ID: "snapshot", Result: init}) != nil {
			return
		}
	}
	if watchID != "" {
		s.streamOperation(c, watchID, o, r)
		return
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case ev, ok := <-sub.Events:
			if !ok {
				return
			}
			_ = c.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if c.WriteJSON(response{Version: Version, ID: "event", Result: ev}) != nil {
				return
			}
		}
	}

}

func (s *Server) streamOperation(c *websocket.Conn, id string, o *operation, r *http.Request) {
	cursor, _ := strconv.ParseUint(r.URL.Query().Get("cursor"), 10, 64)

	o.mu.Lock()
	start := 0
	if cursor > o.base {
		start = int(cursor - o.base)
	}
	if start > len(o.events) {
		start = len(o.events)
	}
	items := append([]agent.Event(nil), o.events[start:]...)
	base := o.base
	done := o.completed
	result := o.result
	o.mu.Unlock()
	for i, ev := range items {
		frame := struct {
			Cursor uint64      `json:"cursor"`
			Event  agent.Event `json:"event"`
		}{base + uint64(start+i) + 1, ev}
		if c.WriteJSON(response{Version: Version, ID: "operation_event", Result: frame}) != nil {
			return
		}
	}
	if done {
		_ = c.WriteJSON(response{Version: Version, ID: "operation_result", Result: result})
		return
	}
	last := uint64(start + len(items))
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			o.mu.Lock()
			if last < o.base {
				last = o.base
			}
			for last < o.base+uint64(len(o.events)) {
				idx := last - o.base
				ev := o.events[int(idx)]
				last++
				frame := struct {
					Cursor uint64      `json:"cursor"`
					Event  agent.Event `json:"event"`
				}{last, ev}
				o.mu.Unlock()
				if c.WriteJSON(response{Version: Version, ID: "operation_event", Result: frame}) != nil {
					return
				}
				o.mu.Lock()
			}
			done = o.completed
			result = o.result
			o.mu.Unlock()
			if done {
				_ = c.WriteJSON(response{Version: Version, ID: "operation_result", Result: result})
				return
			}
		}
	}
}
func (s *Server) ownOperation(id string, turn *client.Turn, comp *client.Compaction) {
	o := &operation{done: make(chan struct{})}
	operations.Store(id, o)
	events := turn.Events
	result := turn.Result
	if comp != nil {
		events = comp.Events
		result = comp.Result
		o.cancel = comp.Cancel
	}
	go func() {
		for ev := range events {
			o.mu.Lock()
			if len(o.events) == 2048 {
				o.events = append([]agent.Event(nil), o.events[1:]...)
				o.base++
			}
			o.events = append(o.events, ev)
			o.mu.Unlock()
		}
		got := agent.Result{}
		if result != nil {
			got = <-result
		}
		o.mu.Lock()
		o.result = got
		o.completed = true
		close(o.done)
		o.mu.Unlock()
	}()
}
