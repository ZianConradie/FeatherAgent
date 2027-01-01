package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/client"
)

func TestClientSteerRoutesThroughGatewayAndIsSessionIsolated(t *testing.T) {
	m, api, g, id := clientModelFixture(t)
	runtime, err := g.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	runtime.Agent.Provider = tuiClientProvider{text: "held", started: started, release: release}
	cmd := m.startTurn("active")
	if cmd == nil {
		t.Fatal("start command absent")
	}
	go cmd()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("provider did not start")
	}
	// Use the real adapter independently to verify the gateway owns active-turn steering.
	adapter := api.(*client.GatewayAdapter)
	steerCmd := m.handleInput("/steer remain concise")
	if steerCmd == nil {
		t.Fatal("steering command absent")
	}
	if msg, ok := steerCmd().(clientSteerMsg); !ok || msg.err != nil {
		t.Fatalf("steering result=%#v", msg)
	}
	if !strings.Contains(m.status, "sending steering") {
		t.Fatalf("request should await Bubble Tea result dispatch; status=%q", m.status)
	}
	updateModelStatus(m, clientSteerMsg{})
	if m.status != "steering accepted by gateway" {
		t.Fatalf("acceptance status=%q", m.status)
	}
	other, err := adapter.Create(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := adapter.Steer(context.Background(), other.ID, "must not cross sessions"); err == nil {
		t.Fatal("steering leaked to inactive session")
	}
	close(release)
	deadline := time.After(2 * time.Second)
	for {
		sub, e := api.Subscribe(context.Background(), id, 0)
		if e != nil {
			t.Fatal(e)
		}
		done := sub.Snapshot.ExecutionState == "idle"
		sub.Close()
		if done {
			break
		}
		select {
		case <-deadline:
			t.Fatal("active turn did not complete")
		case <-time.After(time.Millisecond):
		}
	}
}

func updateModelStatus(m *Model, msg clientSteerMsg) { _, _ = m.Update(msg) }
