package tui

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/transport"
	"github.com/featheragent/featheragent/internal/usage"
)

func TestTUIAutomaticWebSocketRecovery(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "config"))

	store := sessions.NewStore(filepath.Join(root, "sessions"))
	g, err := gateway.New(gateway.Options{
		Store:      store,
		UsageStore: usage.NewStore(filepath.Join(root, "usage")),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Shutdown()

	rt, err := g.Create(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	id := rt.Session.ID

	token, err := transport.GenerateToken()
	if err != nil {
		t.Fatal(err)
	}

	handler, err := transport.NewServer(
		client.NewGatewayAdapter(g, store), token,
	)
	if err != nil {
		t.Fatal(err)
	}

	type connKey struct{}
	connections := make(chan net.Conn, 16)
	rejected := make(chan struct{}, 16)
	var unavailable atomic.Bool

	server := httptest.NewUnstartedServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/events" {
				if unavailable.Load() {
					select {
					case rejected <- struct{}{}:
					default:
					}
					http.Error(w, "temporarily unavailable", 503)
					return
				}
				connections <- r.Context().Value(connKey{}).(net.Conn)
			}
			handler.ServeHTTP(w, r)
		},
	))

	server.Config.ConnContext = func(ctx context.Context, c net.Conn) context.Context {
		return context.WithValue(ctx, connKey{}, c)
	}

	server.Start()
	defer server.Close()

	api := transport.NewNetworkClient(server.URL, token)
	m, err := NewClientModel(api, id)
	if err != nil {
		t.Fatal(err)
	}
	defer m.CloseClient()

	first := m.attachment
	wait := m.waitClientEvent()

	unavailable.Store(true)

	select {
	case conn := <-connections:
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("initial connection missing")
	}

	select {
	case <-first.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("initial subscription did not close")
	}

	closed, ok := wait().(clientStreamClosedMsg)
	if !ok {
		t.Fatal("TUI did not receive stream closure")
	}

	_, reconnect := m.Update(closed)
	if reconnect == nil {
		t.Fatal("TUI did not schedule reconnection")
	}

	results := make(chan any, 1)
	go func() {
		results <- reconnect()
	}()

	select {
	case <-rejected:
	case <-time.After(5 * time.Second):
		t.Fatal("TUI did not attempt reconnection")
	}

	if err := api.PauseQueue(context.Background(), id); err != nil {
		t.Fatal(err)
	}

	unavailable.Store(false)

	select {
	case <-connections:
	case <-time.After(5 * time.Second):
		t.Fatal("TUI did not retry reconnection")
	}

	select {
	case result := <-results:
		msg, ok := result.(clientReconnectMsg)
		if !ok {
			t.Fatal("unexpected reconnection result")
		}

		_, next := m.Update(msg)
		if next == nil {
			t.Fatal("TUI failed to resume event listening")
		}

	case <-time.After(5 * time.Second):
		t.Fatal("TUI reconnection timed out")
	}

	recovered := m.attachment

	if recovered == first || recovered == nil {
		t.Fatal("TUI did not replace its subscription")
	}

	if !m.clientQueuePaused {
		t.Fatal("TUI did not restore recovered queue state")
	}

	// A delayed closure from the original subscription must be ignored.
	_, stale := m.Update(clientStreamClosedMsg{subscription: first})

	if stale != nil || m.attachment != recovered {
		t.Fatal("stale closure affected recovered subscription")
	}

	// Verify that the recovered TUI receives new live events.
	if err := api.ResumeQueue(context.Background(), id); err != nil {
		t.Fatal(err)
	}

	deadline := time.After(5 * time.Second)

	for m.clientQueuePaused {
		wait := m.waitClientEvent()
		if wait == nil {
			t.Fatal("recovered event listener missing")
		}

		events := make(chan any, 1)
		go func() {
			events <- wait()
		}()

		select {
		case result := <-events:
			msg, ok := result.(clientEventMsg)
			if !ok {
				t.Fatal("recovered event stream closed")
			}
			m.Update(msg)

		case <-deadline:
			t.Fatal("TUI missed live queue update")
		}
	}

	m.CloseClient()

	select {
	case <-recovered.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("TUI detachment failed to close subscription")
	}
}
