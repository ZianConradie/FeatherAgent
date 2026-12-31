package agent

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
)

// writeContentProvider is a scripted provider local to this file so it cannot
// collide with provider fixtures in runtime_test.go.
type writeContentProvider struct {
	mu       sync.Mutex
	requests []Request
	steps    [][]StreamEvent
}

func (p *writeContentProvider) Stream(_ context.Context, req Request) (<-chan StreamEvent, <-chan error) {
	p.mu.Lock()
	p.requests = append(p.requests, req)
	idx := len(p.requests) - 1
	p.mu.Unlock()
	out := make(chan StreamEvent, len(p.steps[idx]))
	errs := make(chan error)
	for _, event := range p.steps[idx] {
		out <- event
	}
	close(out)
	close(errs)
	return out, errs
}

// writeContentTool records the exact raw tool arguments and returns a result
// that contains the content-derived marker without rewriting either side.
type writeContentTool struct {
	mu        sync.Mutex
	path      string
	arguments []byte
	content   string
	result    string
}

func (t *writeContentTool) Spec() ToolSpec {
	return ToolSpec{Name: "write_file", Parameters: json.RawMessage(`{"type":"object"}`)}
}

func (t *writeContentTool) Execute(_ context.Context, raw json.RawMessage) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.arguments = append([]byte(nil), raw...)
	var in struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return "", err
	}
	t.path, t.content = in.Path, in.Content
	t.result = "created " + in.Path + " (" + itoaWrite(len(in.Content)) + " bytes; SHA-256 marker)\n" + in.Content
	return t.result, nil
}

func itoaWrite(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func TestRuntimeWriteContentArgumentsAndToolResultReachFollowupUnchanged(t *testing.T) {
	content := "héllo 世界 🚀\r\nline-two\n\n```json\n{\"k\":\"v\\n\"}\n```\n" + strings.Repeat("marker-line 世界\r\n", 2000)
	args, err := json.Marshal(map[string]string{"path": "out.txt", "content": content})
	if err != nil {
		t.Fatal(err)
	}
	call := &ToolCall{ID: "call-write-1", Name: "write_file", Arguments: args}
	provider := &writeContentProvider{steps: [][]StreamEvent{
		{{ToolCall: call}, {Finish: true}},
		{{TextDelta: "written"}, {Finish: true}},
	}}
	tool := &writeContentTool{}
	registry, err := NewRegistry(tool)
	if err != nil {
		t.Fatal(err)
	}
	runtime := Runtime{Provider: provider, Registry: registry, Model: "mock"}
	events, results := runtime.Run(context.Background(), "write the file")

	var completedOutput string
	var completedCall *ToolCall
	for event := range events {
		switch event.Type {
		case EventToolCalls:
			if len(event.Calls) != 1 || string(event.Calls[0].Arguments) != string(args) {
				t.Fatalf("runtime tool-call event arguments changed: %+v", event.Calls)
			}
		case EventToolCompleted:
			completedOutput = event.Output
			completedCall = event.Call
		}
	}
	result := <-results
	if result.Err != nil || result.Text != "written" {
		t.Fatalf("result = %+v", result)
	}
	if string(tool.arguments) != string(args) {
		t.Fatalf("raw arguments changed before reaching the tool:\n got %d bytes\nwant %d bytes", len(tool.arguments), len(args))
	}
	if tool.content != content || tool.path != "out.txt" {
		t.Fatalf("decoded content changed: len=%d want=%d path=%q", len(tool.content), len(content), tool.path)
	}
	if completedCall == nil || completedCall.ID != "call-write-1" || completedOutput != tool.result {
		t.Fatalf("tool completion event changed output (len=%d want=%d)", len(completedOutput), len(tool.result))
	}
	if !strings.Contains(completedOutput, content) {
		t.Fatal("tool completion output lost generated content")
	}

	provider.mu.Lock()
	defer provider.mu.Unlock()
	if len(provider.requests) != 2 {
		t.Fatalf("provider requests = %d, want 2", len(provider.requests))
	}
	followup := provider.requests[1]
	var assistant *Message
	var toolMessage *Message
	for i := range followup.Messages {
		message := &followup.Messages[i]
		if message.Role == "assistant" && len(message.ToolCalls) > 0 {
			assistant = message
		}
		if message.Role == "tool" && message.ToolCallID == "call-write-1" {
			toolMessage = message
		}
	}
	if assistant == nil || len(assistant.ToolCalls) != 1 {
		t.Fatalf("follow-up request missing assistant tool call: %+v", followup.Messages)
	}
	if string(assistant.ToolCalls[0].Arguments) != string(args) {
		t.Fatalf("follow-up assistant tool arguments changed:\n got %d bytes\nwant %d bytes", len(assistant.ToolCalls[0].Arguments), len(args))
	}
	if toolMessage == nil || toolMessage.Content != tool.result {
		t.Fatalf("follow-up tool result changed: got %d bytes want %d bytes", len(toolMessage.Content), len(tool.result))
	}
	if !strings.Contains(toolMessage.Content, content) {
		t.Fatal("follow-up tool result lost generated content")
	}
}
