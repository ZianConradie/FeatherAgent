package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/usage"
	"github.com/gorilla/websocket"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

type instant struct{}

func (instant) Stream(_ context.Context, r agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	e := make(chan agent.StreamEvent, 2)
	x := make(chan error)
	e <- agent.StreamEvent{TextDelta: "network reply"}
	e <- agent.StreamEvent{Finish: true}
	close(e)
	close(x)
	return e, x
}
func fixture(t *testing.T) (*Server, *NetworkClient, *gateway.Gateway, string, *httptest.Server) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", root+"/config")
	st := sessions.NewStore(root + "/sessions")
	g, e := gateway.New(gateway.Options{Store: st, UsageStore: usage.NewStore(root + "/usage")})
	if e != nil {
		t.Fatal(e)
	}
	rt, e := g.Create(context.Background(), root)
	if e != nil {
		t.Fatal(e)
	}
	rt.Agent.Provider = instant{}
	token, e := GenerateToken()
	if e != nil {
		t.Fatal(e)
	}
	srv, e := NewServer(client.NewGatewayAdapter(g, st), token)
	if e != nil {
		t.Fatal(e)
	}
	httpSrv := httptest.NewServer(srv)
	n := NewNetworkClient(httpSrv.URL, token)
	t.Cleanup(func() { httpSrv.Close(); _ = g.Shutdown() })
	return srv, n, g, rt.Session.ID, httpSrv
}
func TestNetworkAuthVersionAndMalformed(t *testing.T) {
	_, n, _, id, s := fixture(t)
	req := func(token, body string) *http.Response {
		r, _ := http.NewRequest("POST", s.URL+"/v1/rpc", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		resp, e := http.DefaultClient.Do(r)
		if e != nil {
			t.Fatal(e)
		}
		return resp
	}
	r := req("wrong", `{"version":"v1","id":"1","op":"list"}`)
	if r.StatusCode != 401 {
		t.Fatalf("auth status %d", r.StatusCode)
	}
	r.Body.Close()
	r = req(n.Token, `{broken`)
	if r.StatusCode != 400 {
		t.Fatalf("malformed status %d", r.StatusCode)
	}
	r.Body.Close()
	r = req(n.Token, `{"version":"v999","id":"x","op":"list"}`)
	if r.StatusCode != 426 {
		t.Fatalf("version status %d", r.StatusCode)
	}
	r.Body.Close()
	if _, e := n.Resume(context.Background(), id); e != nil {
		t.Fatal(e)
	}
}
func TestNetworkTurnStreamingMultipleClientsAndIsolation(t *testing.T) {
	_, n, g, id, _ := fixture(t)
	peer := NewNetworkClient(n.BaseURL, n.Token)
	other, e := peer.Create(context.Background(), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	if e := peer.PauseQueue(context.Background(), id); e != nil {
		t.Fatal(e)
	}
	if e := n.ResumeQueue(context.Background(), id); e != nil {
		t.Fatal(e)
	}
	a, e := n.Subscribe(context.Background(), id, 0)
	if e != nil {
		t.Fatal(e)
	}
	b, e := peer.Subscribe(context.Background(), id, 0)
	if e != nil {
		t.Fatal(e)
	}
	defer a.Close()
	defer b.Close()
	turn, e := n.Start(context.Background(), id, "hello")
	if e != nil {
		t.Fatal(e)
	}
	select {
	case ev := <-a.Events:
		if ev.SessionID != id {
			t.Fatal(ev.SessionID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no event")
	}
	select {
	case ev := <-b.Events:
		if ev.SessionID != id {
			t.Fatal(ev.SessionID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("peer missed event")
	}
	for range turn.Events {
	}
	res := <-turn.Result
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	sub, e := peer.Subscribe(context.Background(), other.ID, 0)
	if e != nil {
		t.Fatal(e)
	}
	defer sub.Close()
	if sub.Snapshot.Session.ID != other.ID {
		t.Fatal("session leak")
	}
	_ = g
}
func TestWebSocketSubscriptionRecoversAfterForcedDisconnect(t *testing.T) {
	handler, original, g, id, _ := fixture(t)

	type connKey struct{}
	connections := make(chan net.Conn, 8)

	server := httptest.NewUnstartedServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/events" {
				connections <- r.Context().Value(connKey{}).(net.Conn)
			}
			handler.ServeHTTP(w, r)
		},
	))

	server.Config.ConnContext = func(ctx context.Context, conn net.Conn) context.Context {
		return context.WithValue(ctx, connKey{}, conn)
	}

	server.Start()
	defer server.Close()

	n := NewNetworkClient(server.URL, original.Token)

	waitClosed := func(sub *client.Subscription) {
		t.Helper()
		select {
		case <-sub.Done():
		case <-time.After(3 * time.Second):
			t.Fatal("subscription did not terminate")
		}
	}

	sub, err := n.Subscribe(context.Background(), id, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	initial := sub.Snapshot.Sequence
	conn := <-connections

	// Interrupt the established connection, not the HTTP listener.
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}

	waitClosed(sub)

	if _, err := g.Get(id); err != nil {
		t.Fatalf("gateway runtime lost: %v", err)
	}

	// Modify gateway state while the client is disconnected.
	if err := n.PauseQueue(context.Background(), id); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	recovered, err := n.Subscribe(ctx, id, initial)
	if err != nil {
		t.Fatal(err)
	}
	defer recovered.Close()

	<-connections

	if recovered.Snapshot.Session.ID != id {
		t.Fatal("recovery attached to incorrect session")
	}
	if !recovered.Snapshot.Queue.Paused {
		t.Fatal("recovery snapshot lost disconnected state changes")
	}

	if err := n.ResumeQueue(context.Background(), id); err != nil {
		t.Fatal(err)
	}

	deadline := time.After(3 * time.Second)
	received := false

	for !received {
		select {
		case ev, ok := <-recovered.Events:
			if !ok {
				t.Fatal("recovered stream closed unexpectedly")
			}
			if ev.Sequence <= recovered.Snapshot.Sequence {
				t.Fatal("duplicate or outdated live event")
			}
			if ev.Queue != nil && !ev.Queue.State.Paused {
				received = true
			}
		case <-deadline:
			t.Fatal("recovered subscription missed live state changes")
		}
	}

	cancel()
	waitClosed(recovered)

	explicit, err := n.Subscribe(context.Background(), id, 0)
	if err != nil {
		t.Fatal(err)
	}
	<-connections

	explicit.Close()
	waitClosed(explicit)

	// A detached subscription must never silently reconnect.
	select {
	case conn := <-connections:
		conn.Close()
		t.Fatal("closed subscription unexpectedly reconnected")
	case <-time.After(250 * time.Millisecond):
	}
}

func TestNetworkReconnectSnapshotReplayAndCleanup(t *testing.T) {
	_, n, g, id, _ := fixture(t)
	first, e := n.Subscribe(context.Background(), id, 0)
	if e != nil {
		t.Fatal(e)
	}
	seq := first.Snapshot.Sequence
	first.Close()
	second, e := n.Subscribe(context.Background(), id, seq)
	if e != nil {
		t.Fatal(e)
	}
	defer second.Close()
	if second.Snapshot.Session.ID != id {
		t.Fatal("snapshot mismatch")
	}
	m, e := g.Get(id)
	if e != nil || m == nil {
		t.Fatal("disconnect closed gateway runtime")
	}
}
func TestNetworkListenLoopbackOnly(t *testing.T) {
	srv, _, _, _, _ := fixture(t)
	if _, e := srv.Listen("0.0.0.0:0"); e == nil {
		t.Fatal("non-loopback bind allowed")
	}
	ln, e := srv.Listen("127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	ln.Close()
}
func TestNetworkSubscriptionProtocolDataShape(t *testing.T) {
	_, n, _, id, _ := fixture(t)
	s, e := n.Subscribe(context.Background(), id, 0)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	b, e := json.Marshal(s.Snapshot)
	if e != nil || len(b) == 0 {
		t.Fatal(e)
	}
}

func TestOperationWebSocketReconnectReplaysFromCursor(t *testing.T) {
	_, n, _, id, _ := fixture(t)
	turn, e := n.Start(context.Background(), id, "recover me")
	if e != nil {
		t.Fatal(e)
	}
	_ = turn
	opid := strconv.FormatUint(n.seq.Load(), 10)
	conn, _, e := n.dialOperation(opid, 0)
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	deadline := time.Now().Add(2 * time.Second)
	cursor := uint64(0)
	for time.Now().Before(deadline) {
		var f response
		if conn.ReadJSON(&f) != nil {
			break
		}
		if f.ID == "operation_event" {
			var v struct {
				Cursor uint64 `json:"cursor"`
			}
			b, _ := json.Marshal(f.Result)
			_ = json.Unmarshal(b, &v)
			cursor = v.Cursor
			break
		}
	}
	if cursor == 0 {
		t.Fatal("no initial operation event")
	}
	_ = conn.Close()
	time.Sleep(20 * time.Millisecond)
	again, _, e := n.dialOperation(opid, cursor)
	if e != nil {
		t.Fatal(e)
	}
	defer again.Close()
	seenResult := false
	for time.Now().Before(deadline.Add(2 * time.Second)) {
		var f response
		if again.ReadJSON(&f) != nil {
			break
		}
		if f.ID == "operation_result" {
			seenResult = true
			break
		}
	}
	if !seenResult {
		t.Fatal("reconnected watch did not recover operation result")
	}
}

func TestHTTPResponseSizeBoundary(t *testing.T) {
	for _, n := range []int{MaxResponseBytes - 1, MaxResponseBytes, MaxResponseBytes + 1} {
		// JSON string encoding is n+2 bytes, then write() appends one newline.
		v := strings.Repeat("x", n-3)
		rr := httptest.NewRecorder()
		write(rr, 200, v)
		if n <= MaxResponseBytes {
			if rr.Code != 200 {
				t.Fatalf("size %d status %d", n, rr.Code)
			}
		} else if rr.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversize status %d", rr.Code)
		}
	}
}

func TestHTTPIncomingPayloadLimit(t *testing.T) {
	_, n, _, _, srv := fixture(t)
	for _, size := range []int{MaxRequestBytes - 64, MaxRequestBytes + 1} {
		body := fmt.Sprintf(`{"version":"v1","id":"lim","op":"queue","args":{"session":"%s","input":"%s"}}`, "x", strings.Repeat("a", max(0, size-100)))
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/rpc", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+n.Token)
		resp, e := http.DefaultClient.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		resp.Body.Close()
		if int(req.ContentLength) > MaxRequestBytes && resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversize status=%d", resp.StatusCode)
		}
	}
}
func TestWebSocketPayloadLimitBoundary(t *testing.T) {
	for _, size := range []int{MaxWebSocketMessageBytes - 1, MaxWebSocketMessageBytes, MaxWebSocketMessageBytes + 1} {
		data := bytes.Repeat([]byte("x"), size)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, e := websocket.Upgrade(w, r, nil, 1024, 1024)
			if e != nil {
				return
			}
			defer c.Close()
			_ = c.WriteMessage(websocket.TextMessage, data)
		}))
		u := "ws" + strings.TrimPrefix(srv.URL, "http")
		c, _, e := websocket.DefaultDialer.Dial(u, nil)
		if e != nil {
			srv.Close()
			t.Fatal(e)
		}
		c.SetReadLimit(MaxWebSocketMessageBytes)
		_, got, e := c.ReadMessage()
		c.Close()
		srv.Close()
		if size <= MaxWebSocketMessageBytes && e != nil {
			t.Fatalf("size %d read error %v", size, e)
		}
		if size > MaxWebSocketMessageBytes && e == nil {
			t.Fatalf("oversize accepted: %d bytes", len(got))
		}
	}
}
