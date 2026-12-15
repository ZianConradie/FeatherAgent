package tui

import (
	"context"
	"fmt"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
)

func TestPresentationSubscriptionPreservesGatewayContext(t *testing.T) {
	m, api, g, id := clientModelFixture(t)
	defer g.Shutdown()
	defer m.CloseClient()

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

	ctx := context.Background()

	presentation, err := client.SubscribePresentation(ctx, api, id, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer presentation.Close()

	full, err := api.Subscribe(ctx, id, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer full.Close()

	if len(presentation.Snapshot.Messages) != 64 {
		t.Fatal("presentation snapshot is not bounded")
	}
	if len(full.Snapshot.Messages) != 1200 {
		t.Fatal("full gateway context was altered")
	}
	if presentation.Snapshot.Messages[63].Content != "message-1199" {
		t.Fatal("newest message missing")
	}
	if presentation.Snapshot.ContextUsage != full.Snapshot.ContextUsage {
		t.Fatal("context usage differs between subscription modes")
	}
}
