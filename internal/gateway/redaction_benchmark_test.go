package gateway

import (
	"encoding/json"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
)

// BenchmarkRedactMessages measures the ownership-preserving redaction path on
// a representative conversation snapshot with nested tool-call arguments.
func BenchmarkRedactMessages(b *testing.B) {
	messages := []agent.Message{{Role: "assistant", Content: "inspect workspace", ToolCalls: []agent.ToolCall{{ID: "c1", Name: "read_file", Arguments: json.RawMessage(`{"path":"README.md","token":"sensitive"}`)}, {ID: "c2", Name: "terminal", Arguments: json.RawMessage(`{"command":"go test ./..."}`)}}}, {Role: "tool", ToolCallID: "c1", Content: "contents"}}
	rd := newRedactor("sensitive")
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = redactMessages(messages, rd)
	}
}
