package tokens

import (
	"encoding/json"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
)

func TestCl100kExactCountsAndCache(t *testing.T) {
	counter := New()
	for text, want := range map[string]int{
		"hello world":                  2,
		"FeatherAgent":                 3,
		"package main\nfunc main() {}": 7,
		"":                             0,
	} {
		if got := counter.CountText(text); got != want {
			t.Fatalf("CountText(%q) = %d, want %d", text, got, want)
		}
		if got := counter.CountText(text); got != want {
			t.Fatalf("cached CountText(%q) = %d, want %d", text, got, want)
		}
	}
}

func TestRequestBreakdownIncludesToolsResultsAndOverhead(t *testing.T) {
	counter := New()
	messages := []agent.Message{
		{Role: "system", Content: "system prompt"},
		{Role: "user", Content: "question"},
		{Role: "assistant", Content: "calling", ToolCalls: []agent.ToolCall{{ID: "c1", Name: "read_file", Arguments: json.RawMessage(`{"path":"a"}`)}}},
		{Role: "tool", ToolCallID: "c1", Content: "file contents"},
	}
	tools := []agent.ToolSpec{{Name: "read_file", Description: "read", Parameters: json.RawMessage(`{"type":"object"}`)}}
	breakdown := counter.Request("", messages, tools)
	if breakdown.Prompt == 0 || breakdown.Tools == 0 || breakdown.History == 0 || breakdown.ToolResults == 0 || breakdown.Overhead == 0 {
		t.Fatalf("breakdown missing categories: %+v", breakdown)
	}
	if breakdown.Total != breakdown.Prompt+breakdown.Tools+breakdown.History+breakdown.ToolResults+breakdown.Overhead {
		t.Fatalf("total mismatch: %+v", breakdown)
	}
	if got := counter.CountRequest("", messages, tools); got != breakdown.Total {
		t.Fatalf("CountRequest = %d, want %d", got, breakdown.Total)
	}
	if output := counter.CountOutput("answer", []agent.ToolCall{{ID: "c2", Name: "echo", Arguments: json.RawMessage(`{}`)}}); output <= 3 {
		t.Fatalf("output estimate = %d", output)
	}
}
