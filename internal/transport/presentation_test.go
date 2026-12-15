package transport

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
)

func TestNetworkPresentationSubscription(t *testing.T) {
	_, n, g, id, _ := fixture(t)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	rt, err := g.Get(id)
	if err != nil {
		t.Fatal(err)
	}

	messages := make([]agent.Message, 1200)
	for i := range messages {
		messages[i] = agent.Message{
			Role:    "user",
			Content: fmt.Sprintf("message-%d", i),
		}
	}
	rt.UpdateAgentHistory(messages)

	sub, err := n.SubscribePresentation(ctx, id, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	if len(sub.Snapshot.Messages) != 64 {
		t.Fatal("network presentation snapshot is not bounded")
	}
	if sub.Snapshot.Messages[63].Content != "message-1199" {
		t.Fatal("newest message missing")
	}

	full, err := n.Subscribe(ctx, id, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer full.Close()

	if len(full.Snapshot.Messages) != 1200 {
		t.Fatal("full context was altered")
	}
	if full.Snapshot.ContextUsage != sub.Snapshot.ContextUsage {
		t.Fatal("context usage mismatch")
	}

	full.Close()

	turn, err := n.Start(ctx, id, "presentation test")
	if err != nil {
		t.Fatal(err)
	}

	go func() {
		for range turn.Events {
		}
	}()

	var cursor uint64
	sawContext := false
	completed := false

	for !completed {
		select {
		case ev, ok := <-sub.Events:
			if !ok {
				t.Fatal("subscription closed prematurely")
			}
			if cursor == 0 {
				cursor = ev.Sequence
			}
			switch ev.Event.Type {
			case agent.EventContextSnapshot:
				sawContext = true
				if len(ev.Event.Messages) > 64 {
					t.Fatal("unbounded live context event")
				}
			case agent.EventCompleted:
				completed = true
			case agent.EventFailed:
				t.Fatal("turn failed")
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}

	if !sawContext {
		t.Fatal("no live context snapshot received")
	}

	sub.Close()

	replay, err := n.SubscribePresentation(ctx, id, cursor)
	if err != nil {
		t.Fatal(err)
	}
	defer replay.Close()

	if replay.RecoveryRequired {
		t.Fatal("unexpected replay gap")
	}

	sawReplay := false
	for _, ev := range replay.Replay {
		if ev.Event.Type == agent.EventContextSnapshot {
			sawReplay = true
			if len(ev.Event.Messages) > 64 {
				t.Fatal("unbounded replay context event")
			}
		}
	}

	if !sawReplay {
		t.Fatal("no context snapshot in replay")
	}
}
