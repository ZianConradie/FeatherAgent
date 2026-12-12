package agent

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

type longHistoryProvider struct {
	requests  []Request
	turn      int
	firstCall bool
}

func (p *longHistoryProvider) Stream(_ context.Context, r Request) (<-chan StreamEvent, <-chan error) {
	p.requests = append(p.requests, r)
	out := make(chan StreamEvent, 4)
	errs := make(chan error)
	if !p.firstCall {
		p.firstCall = true
		out <- StreamEvent{ToolCall: &ToolCall{ID: "new-call", Name: "work", Arguments: json.RawMessage(`{"n":1}`)}}
		out <- StreamEvent{Finish: true}
	} else {
		out <- StreamEvent{TextDelta: "finished"}
		out <- StreamEvent{Finish: true}
	}
	p.turn++
	close(out)
	close(errs)
	return out, errs
}

type longHistoryCompactor struct {
	result  []Message
	request CompactionRequest
}

func (c *longHistoryCompactor) Compact(_ context.Context, r CompactionRequest) (CompactionResult, error) {
	c.request = r
	return CompactionResult{Summary: "preserved requirements and task state", Context: c.result, Removed: len(r.Messages) - len(c.result)}, nil
}

type fixedTokenCounter struct{}

func (fixedTokenCounter) CountRequest(string, []Message, []ToolSpec) int { return 1000 }

type historyWork struct{ calls int }

func (w *historyWork) Spec() ToolSpec {
	return ToolSpec{Name: "work", Parameters: json.RawMessage(`{"type":"object"}`)}
}
func (w *historyWork) Execute(context.Context, json.RawMessage) (string, error) {
	w.calls++
	return "completed tool result", nil
}

func TestLongToolHeavyHistoryCompactsIntoValidNextRequest(t *testing.T) {
	var history []Message
	history = append(history, Message{Role: "system", Content: "critical system instructions"})
	for i := 0; i < 12; i++ {
		history = append(history, Message{Role: "user", Content: "task step"}, Message{Role: "assistant", ToolCalls: []ToolCall{{ID: "old-" + string(rune('a'+i)), Name: "work", Arguments: json.RawMessage(`{"n":1}`)}}}, Message{Role: "tool", ToolCallID: "old-" + string(rune('a'+i)), Content: "result"}, Message{Role: "assistant", Content: "progress"})
	}
	// A valid compacted summary keeps the system prefix plus recent paired work.
	compacted := []Message{history[0], {Role: "system", Content: "Conversation summary: requirements and active task"}, history[len(history)-4], history[len(history)-3], history[len(history)-2], history[len(history)-1]}
	provider := &longHistoryProvider{}
	compactor := &longHistoryCompactor{result: compacted}
	tool := &historyWork{}
	registry, err := NewRegistry(tool)
	if err != nil {
		t.Fatal(err)
	}
	runtime := Runtime{Provider: provider, Registry: registry, SystemPrompt: "critical system instructions", History: history, Compactor: compactor, Tokens: fixedTokenCounter{}, ContextWindow: 100, CompactAt: 0.8}
	events, result := collect(t, &runtime, "continue active task")
	if result.Err != nil || result.Text != "finished" {
		t.Fatalf("result=%+v", result)
	}
	if tool.calls != 1 {
		t.Fatalf("new tool execution count=%d", tool.calls)
	}
	if len(provider.requests) != 2 || !reflect.DeepEqual(provider.requests[0].Messages, compacted) || !reflect.DeepEqual(provider.requests[1].Messages, compacted) {
		t.Fatalf("provider requests=%+v", provider.requests)
	}
	if len(provider.requests[1].Messages) != len(compacted) {
		t.Fatalf("subsequent request mutated compacted context: %+v", provider.requests[1].Messages)
	}

	var compactEvents int
	for _, e := range events {
		if e.Type == EventContextCompacted {
			compactEvents++
		}
	}
	if compactEvents != 2 {
		t.Fatalf("compaction events=%d", compactEvents)
	}
	if compactor.request.Messages[0].Content != "critical system instructions" {
		t.Fatal("system instructions missing from compaction input")
	}
}
