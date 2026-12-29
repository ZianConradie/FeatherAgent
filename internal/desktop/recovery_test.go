package desktop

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
	"github.com/featheragent/featheragent/internal/deployment"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/transport"
	"github.com/featheragent/featheragent/internal/usage"
)

func TestDesktopAutomaticWebSocketRecovery(t *testing.T) {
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

	handler, err := transport.NewServer(client.NewGatewayAdapter(g, store), token)
	if err != nil {
		t.Fatal(err)
	}

	type connKey struct{}
	connections := make(chan net.Conn, 16)
	rejected := make(chan struct{}, 16)
	var unavailable atomic.Bool
	var useReplacement atomic.Bool
	var primaryAddress string

	gatewayHandler := http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/events" {
				if unavailable.Load() && r.Host == primaryAddress {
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
	)
	server := httptest.NewUnstartedServer(gatewayHandler)

	server.Config.ConnContext = func(ctx context.Context, c net.Conn) context.Context {
		return context.WithValue(ctx, connKey{}, c)
	}

	server.Start()
	defer server.Close()
	primaryAddress = server.Listener.Addr().String()
	replacement := httptest.NewUnstartedServer(gatewayHandler)
	replacement.Config.ConnContext = server.Config.ConnContext
	replacement.Start()
	defer replacement.Close()

	api := transport.NewNetworkClient(server.URL, token)
	b := NewBackendWithAPI(api)
	b.connectionInfo = func() (deployment.Info, error) {
		if useReplacement.Load() {
			return deployment.Info{URL: replacement.URL, Token: token}, nil
		}
		return deployment.Info{URL: server.URL, Token: token}, nil
	}
	defer b.Close()

	current := func() *client.Subscription {
		b.mu.Lock()
		defer b.mu.Unlock()
		return b.sub
	}

	waitConnection := func() net.Conn {
		t.Helper()
		select {
		case conn := <-connections:
			return conn
		case <-time.After(5 * time.Second):
			t.Fatal("expected WebSocket connection")
			return nil
		}
	}

	waitClosed := func(sub *client.Subscription) {
		t.Helper()
		select {
		case <-sub.Done():
		case <-time.After(3 * time.Second):
			t.Fatal("subscription failed to close")
		}
	}

	if _, err := b.OpenSession(id); err != nil {
		t.Fatal(err)
	}

	first := current()
	conn := waitConnection()

	unavailable.Store(true)

	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	waitClosed(first)

	// Confirm that automatic recovery was attempted and failed.
	select {
	case <-rejected:
	case <-time.After(5 * time.Second):
		t.Fatal("desktop did not attempt automatic reconnection")
	}

	// Change gateway state during the outage.
	if err := api.PauseQueue(context.Background(), id); err != nil {
		t.Fatal(err)
	}

	unavailable.Store(false)
	useReplacement.Store(true)
	waitConnection()

	deadline := time.Now().Add(5 * time.Second)
	var recovered *client.Subscription

	for time.Now().Before(deadline) {
		sub := current()
		if sub != nil && sub != first {
			recovered = sub
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if recovered == nil {
		t.Fatal("desktop failed to install recovered subscription")
	}

	if recovered.Snapshot.Session.ID != id {
		t.Fatal("recovery attached to incorrect session")
	}

	if !recovered.Snapshot.Queue.Paused {
		t.Fatal("recovered snapshot lost gateway state")
	}

	select {
	case <-recovered.Done():
		t.Fatal("recovered subscription was prematurely cancelled")
	case <-time.After(250 * time.Millisecond):
	}

	b.Close()
	waitClosed(recovered)

	select {
	case conn := <-connections:
		conn.Close()
		t.Fatal("desktop reconnected after detachment")
	case <-time.After(750 * time.Millisecond):
	}
}
