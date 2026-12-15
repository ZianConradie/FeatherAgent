package gateway

import (
	"strings"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
)

func TestPresentationMessageLimit(t *testing.T) {
	messages := make([]agent.Message, 1200)
	for i := range messages {
		messages[i] = agent.Message{Role: "user", Content: "history"}
	}
	messages[1199].Content = "newest"

	tail := presentationMessages(messages)

	if len(tail) != presentationMessageLimit {
		t.Fatalf("unexpected tail length: %d", len(tail))
	}
	if tail[len(tail)-1].Content != "newest" {
		t.Fatal("newest message lost")
	}

	tail[0].Content = "modified"
	if messages[1200-presentationMessageLimit].Content != "history" {
		t.Fatal("authoritative context modified")
	}
}

func TestPresentationContentBudget(t *testing.T) {
	messages := []agent.Message{
		{Role: "user", Content: strings.Repeat("x", presentationContentBudget)},
		{Role: "assistant", Content: "latest response"},
	}

	event := Event{
		Sequence: 42,
		Event: agent.Event{
			Type:     agent.EventContextSnapshot,
			Messages: messages,
		},
	}

	out := presentationEvent(event)

	if len(out.Event.Messages) != 1 ||
		out.Event.Messages[0].Content != "latest response" {
		t.Fatal("presentation budget not respected")
	}
	if len(event.Event.Messages) != 2 {
		t.Fatal("original event modified")
	}
	if out.Sequence != 42 {
		t.Fatal("event sequence modified")
	}
}
