package desktop

import (
	"context"
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/transport"
	"github.com/featheragent/featheragent/internal/usage"
	"net"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fastProvider struct{}

func (fastProvider) Stream(_ context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out := make(chan agent.StreamEvent, 1)
	errs := make(chan error)
	out <- agent.StreamEvent{TextDelta: "hello from real gateway provider"}
	close(out)
	close(errs)
	return out, errs
}
func setupBackend(t *testing.T) (*Backend, *gateway.Gateway, func()) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "config"))
	store := sessions.NewStore(filepath.Join(root, "sessions"))
	gw, e := gateway.New(gateway.Options{Store: store, UsageStore: usage.NewStore(filepath.Join(root, "usage"))})
	if e != nil {
		t.Fatal(e)
	}
	srv, e := transport.NewServer(client.NewGatewayAdapter(gw, store), strings.Repeat("x", 64))
	if e != nil {
		t.Fatal(e)
	}
	ln, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	hs := httptest.NewUnstartedServer(srv.Handler())
	hs.Listener = ln
	hs.Start()
	b := NewBackendWithAPI(transport.NewNetworkClient(hs.URL, strings.Repeat("x", 64)))
	return b, gw, func() { b.Close(); hs.Close(); _ = gw.Shutdown() }
}
func TestBackendCreateStreamAndResume(t *testing.T) {
	b, gw, done := setupBackend(t)
	defer done()
	s, e := b.NewSession(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	rt, e := gw.Get(s.ID)
	if e != nil {
		t.Fatal(e)
	}
	rt.Agent.Provider = fastProvider{}
	if e = b.Send("hello"); e != nil {
		t.Fatal(e)
	}
	deadline := time.After(3 * time.Second)
	for {
		h, e := b.api.History(context.Background(), s.ID)
		if e == nil && len(h) > 0 {
			found := false
			for _, r := range h {
				if strings.Contains(r.Content, "hello from real gateway provider") {
					found = true
				}
			}
			if found {
				break
			}
		}
		select {
		case <-deadline:
			t.Fatal("streamed response was not persisted")
		case <-time.After(20 * time.Millisecond):
		}
	}
	state, e := b.OpenSession(s.ID)
	if e != nil {
		t.Fatal(e)
	}
	if state.Session.ID != s.ID || len(state.History) == 0 {
		t.Fatalf("recovery state %+v", state)
	}
	sessions, e := b.Sessions()
	if e != nil || len(sessions) != 1 {
		t.Fatalf("sessions %v %v", sessions, e)
	}
}
func TestBackendSwitchingSessions(t *testing.T) {
	b, _, done := setupBackend(t)
	defer done()
	a, e := b.NewSession(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	c, e := b.api.Create(context.Background(), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	if _, e = b.OpenSession(a.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = b.OpenSession(c.ID); e != nil {
		t.Fatal(e)
	}
	if b.active != c.ID {
		t.Fatal("active session was not switched")
	}
}
func TestBackendDetachesWithoutCancellingTurn(t *testing.T) {
	b, gw, done := setupBackend(t)
	defer done()
	s, e := b.NewSession(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	rt, _ := gw.Get(s.ID)
	started := make(chan struct{})
	release := make(chan struct{})
	rt.Agent.Provider = blockingProvider{started, release}
	if e = b.Send("continue after detach"); e != nil {
		t.Fatal(e)
	}
	<-started
	b.Close()
	close(release)
	time.Sleep(50 * time.Millisecond)
	h, e := b.api.History(context.Background(), s.ID)
	if e != nil {
		t.Fatal(e)
	}
	if len(h) == 0 {
		t.Fatal("detached turn did not persist")
	}
}

type blockingProvider struct {
	started chan struct{}
	release chan struct{}
}

func (p blockingProvider) Stream(ctx context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out := make(chan agent.StreamEvent, 2)
	errs := make(chan error, 1)
	go func() {
		close(p.started)
		select {
		case <-p.release:
			out <- agent.StreamEvent{TextDelta: "finished detached"}
		case <-ctx.Done():
			errs <- ctx.Err()
		}
		close(out)
		close(errs)
	}()
	return out, errs
}
