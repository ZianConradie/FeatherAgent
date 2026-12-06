package sessions

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
)

type historyProvider struct{ requests chan agent.Request }

func (p *historyProvider) Stream(_ context.Context, request agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.requests <- request
	out := make(chan agent.StreamEvent, 2)
	out <- agent.StreamEvent{TextDelta: "resumed"}
	out <- agent.StreamEvent{Finish: true}
	close(out)
	errs := make(chan error)
	close(errs)
	return out, errs
}

func TestResumeRestoresMessagesForNextRuntimeTurn(t *testing.T) {
	store := NewStore(t.TempDir())
	metadata, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	call := agent.ToolCall{ID: "saved-call", Name: "echo", Arguments: json.RawMessage(`{"message":"saved"}`)}
	for _, record := range []Record{
		{Type: "user_message", Content: "old question"},
		{Type: "assistant_delta", Content: "old answer"},
		{Type: "tool_calls", Calls: []agent.ToolCall{call}},
		{Type: "tool_result", ToolCallID: call.ID, Output: "saved result"},
	} {
		if err := store.Append(metadata.ID, record); err != nil {
			t.Fatal(err)
		}
	}
	provider := &historyProvider{requests: make(chan agent.Request, 1)}
	resumed, err := Resume(store, metadata.ID, agent.Runtime{Provider: provider, Model: "test"})
	if err != nil {
		t.Fatal(err)
	}
	events, results := resumed.Run(context.Background(), "new question")
	for range events {
	}
	if result := <-results; result.Err != nil || result.Text != "resumed" {
		t.Fatalf("result = %+v", result)
	}
	request := <-provider.requests
	if len(request.Messages) != 4 || request.Messages[0].Content != "old question" || request.Messages[1].Content != "old answer" || len(request.Messages[1].ToolCalls) != 1 || request.Messages[2].ToolCallID != "saved-call" || request.Messages[3].Content != "new question" {
		t.Fatalf("resumed messages = %+v", request.Messages)
	}
}
