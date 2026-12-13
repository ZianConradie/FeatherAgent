package tui

import (
	"context"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/gateway"
)

func TestClientQueueControlsRestoreAndSynchronize(t *testing.T) {
	m, api, _, id := clientModelFixture(t)
	a := api.(*client.GatewayAdapter)
	if err := a.PauseQueue(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"first", "second"} {
		if err := a.Queue(context.Background(), id, text); err != nil {
			t.Fatal(err)
		}
	}
	snapshot, err := api.Subscribe(context.Background(), id, 0)
	if err != nil {
		t.Fatal(err)
	}
	m.applyClientSnapshot(snapshot.Snapshot)
	snapshot.Close()
	if !m.clientQueuePaused || len(m.clientQueue) != 2 || m.clientQueue[0].Text != "first" || m.clientQueue[1].Text != "second" {
		t.Fatalf("queue restore: paused=%v queue=%+v", m.clientQueuePaused, m.clientQueue)
	}
	other, err := NewClientModel(api, id)
	if err != nil {
		t.Fatal(err)
	}
	defer other.CloseClient()
	if len(other.clientQueue) != 2 || !other.clientQueuePaused {
		t.Fatalf("reattach queue=%+v paused=%v", other.clientQueue, other.clientQueuePaused)
	}
	if cmd := m.clientQueueAction("clear"); cmd == nil {
		t.Fatal("clear command absent")
	} else {
		cmd()
	}
	if err := a.ResumeQueue(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(time.Second)
	for {
		sub, e := api.Subscribe(context.Background(), id, 0)
		if e != nil {
			t.Fatal(e)
		}
		state := sub.Snapshot
		sub.Close()
		if len(state.Queue.Messages) == 0 && !state.Queue.Paused {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("queue not cleared/resumed: %+v", state.Queue)
		case <-time.After(time.Millisecond):
		}
	}
	_ = gateway.ExecutionIdle
}

func TestClientQueueSubmissionUsesGatewayAndEvents(t *testing.T) {
	m, api, _, id := clientModelFixture(t)
	other, err := NewClientModel(api, id)
	if err != nil {
		t.Fatal(err)
	}
	defer other.CloseClient()
	cmd := m.handleInput("queued through gateway")
	if cmd == nil {
		t.Fatal("queue command absent")
	}
	if msg, ok := cmd().(clientQueueActionMsg); !ok || msg.err != nil {
		t.Fatalf("submit result=%#v", msg)
	}
	sub, err := api.Subscribe(context.Background(), id, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if sub.Snapshot.ExecutionState != gateway.ExecutionRunning {
		t.Fatalf("accepted idle message not automatically executed: %s", sub.Snapshot.ExecutionState)
	}
	// Synchronize from real subscription events while the active execution proceeds.
	for len(m.clientQueue) > 0 {
		select {
		case ev := <-m.attachment.Events:
			m.consumeClientEvent(ev)
		case <-time.After(time.Second):
			t.Fatal("queue state did not synchronize")
		}
	}
}
