package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
)

type writeRuntimeProvider struct {
	mu       sync.Mutex
	requests []agent.Request
	args     json.RawMessage
}

func (p *writeRuntimeProvider) Stream(_ context.Context, req agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.mu.Lock()
	p.requests = append(p.requests, req)
	round := len(p.requests)
	p.mu.Unlock()
	events := make(chan agent.StreamEvent, 2)
	errs := make(chan error)
	if round == 1 {
		call := agent.ToolCall{ID: "write-1", Name: "write_file", Arguments: p.args}
		events <- agent.StreamEvent{ToolCall: &call}
		events <- agent.StreamEvent{Finish: true}
	} else {
		events <- agent.StreamEvent{TextDelta: "saved"}
		events <- agent.StreamEvent{Finish: true}
	}
	close(events)
	close(errs)
	return events, errs
}

func TestRuntimeActualWriteFileToolRoundTrip(t *testing.T) {
	root := t.TempDir()
	fs, err := NewFileSystem(root)
	if err != nil {
		t.Fatal(err)
	}
	registry, err := agent.NewRegistry(&WriteFileTool{FS: fs})
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for i := 0; b.Len() < 64<<10; i++ {
		b.WriteString("line 世界 🚀\r\n")
	}
	content := b.String()
	args, err := json.Marshal(map[string]string{"path": "runtime_out.txt", "content": content})
	if err != nil {
		t.Fatal(err)
	}
	provider := &writeRuntimeProvider{args: args}
	runtime := agent.Runtime{Provider: provider, Registry: registry, Model: "mock"}
	events, results := runtime.Run(context.Background(), "write runtime_out.txt")

	var toolOutput string
	var callArgs string
	for event := range events {
		switch event.Type {
		case agent.EventToolCalls:
			for _, call := range event.Calls {
				callArgs = string(call.Arguments)
			}
		case agent.EventToolCompleted:
			if event.ToolName == "write_file" {
				toolOutput = event.Output
			}
		}
	}
	result := <-results
	if result.Err != nil || result.Text != "saved" {
		t.Fatalf("result = %+v", result)
	}
	if callArgs != string(args) {
		t.Fatal("runtime altered the provider tool-call arguments")
	}
	disk, err := os.ReadFile(root + "/runtime_out.txt")
	if err != nil {
		t.Fatal(err)
	}
	if string(disk) != content {
		t.Fatalf("disk content differs: got %d bytes want %d", len(disk), len(content))
	}
	if !strings.Contains(toolOutput, fmt.Sprintf("(%d bytes; SHA-256 %s)", len(content), sha256Hex([]byte(content)))) {
		t.Fatalf("tool result missing exact size/hash: %q", firstLine(toolOutput))
	}
	provider.mu.Lock()
	defer provider.mu.Unlock()
	if len(provider.requests) != 2 {
		t.Fatalf("requests = %d", len(provider.requests))
	}
	followup := provider.requests[1]
	var toolMessage string
	var assistantArgs string
	for _, message := range followup.Messages {
		if message.Role == "assistant" && len(message.ToolCalls) == 1 {
			assistantArgs = string(message.ToolCalls[0].Arguments)
		}
		if message.Role == "tool" && message.ToolCallID == "write-1" {
			toolMessage = message.Content
		}
	}
	if assistantArgs != string(args) {
		t.Fatal("follow-up request altered assistant tool-call arguments")
	}
	if toolMessage != toolOutput {
		t.Fatalf("follow-up tool result differs from tool event: got %d bytes want %d", len(toolMessage), len(toolOutput))
	}
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
