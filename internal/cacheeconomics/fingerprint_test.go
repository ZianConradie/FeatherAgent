package cacheeconomics

import (
	"encoding/json"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
)

func baseRequest() agent.Request {
	return agent.Request{
		Model:  "m1",
		Effort: "medium",
		Tools: []agent.ToolSpec{
			{Name: "read", Description: "read file", Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`)},
			{Name: "search", Description: "search", Parameters: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`)},
		},
		Messages: []agent.Message{
			{Role: "system", Content: "instructions"},
			{Role: "user", Content: "hello"},
		},
	}
}

func TestPrefixFingerprintDeterministicAndStructural(t *testing.T) {
	fp := NewPrefixFingerprinter()
	req := baseRequest()
	a := fp.Fingerprint(req)
	b := fp.Fingerprint(req)
	if a.Fingerprint == "" || a.Fingerprint != b.Fingerprint || a.Tools != b.Tools || a.Messages != b.Messages {
		t.Fatalf("deterministic fingerprints differ: %+v %+v", a, b)
	}
	// Same text with different role/structure must change the fingerprint.
	changedRole := baseRequest()
	changedRole.Messages[1].Role = "assistant"
	if fp.Fingerprint(changedRole).Fingerprint == a.Fingerprint {
		t.Fatal("role change did not invalidate fingerprint")
	}
	// Tool parameter JSON key order is canonicalized but schema semantics change
	// the fingerprint.
	reordered := baseRequest()
	reordered.Tools[0].Parameters = json.RawMessage(`{"properties":{"path":{"type":"string"}},"type":"object"}`)
	if got := fp.Fingerprint(reordered).Fingerprint; got != a.Fingerprint {
		t.Fatalf("canonical JSON tool schema changed fingerprint: %s vs %s", got, a.Fingerprint)
	}
	changedSchema := baseRequest()
	changedSchema.Tools[0].Parameters = json.RawMessage(`{"type":"object","properties":{"file":{"type":"string"}}}`)
	if fp.Fingerprint(changedSchema).Fingerprint == a.Fingerprint {
		t.Fatal("tool schema change did not change fingerprint")
	}
	toolOrder := baseRequest()
	toolOrder.Tools[0], toolOrder.Tools[1] = toolOrder.Tools[1], toolOrder.Tools[0]
	if fp.Fingerprint(toolOrder).Fingerprint == a.Fingerprint {
		t.Fatal("tool ordering change did not change fingerprint")
	}
	changedModel := baseRequest()
	changedModel.Model = "m2"
	if fp.Fingerprint(changedModel).Fingerprint == a.Fingerprint {
		t.Fatal("model change did not change fingerprint")
	}
}

func TestPrefixFingerprintIncrementalGrowthAndInvalidation(t *testing.T) {
	fp := NewPrefixFingerprinter()
	req := baseRequest()
	first := fp.Fingerprint(req)
	if first.Incremental {
		t.Fatal("first fingerprint should not be incremental")
	}
	req.Messages = append(req.Messages, agent.Message{Role: "assistant", ToolCalls: []agent.ToolCall{{ID: "c1", Name: "read", Arguments: json.RawMessage(`{"path":"a.go"}`)}}})
	second := fp.Fingerprint(req)
	if !second.Incremental || second.Fingerprint == first.Fingerprint {
		t.Fatalf("append should incrementally extend prefix: first=%+v second=%+v", first, second)
	}
	// Tool call arguments and results are structural and must be fingerprinted.
	req.Messages = append(req.Messages, agent.Message{Role: "tool", ToolCallID: "c1", Content: "result A"})
	third := fp.Fingerprint(req)
	if !third.Incremental {
		t.Fatalf("tool result append should be incremental: %+v", third)
	}
	changedResult := req
	changedResult.Messages = append([]agent.Message(nil), req.Messages...)
	changedResult.Messages[len(changedResult.Messages)-1].Content = "result B"
	changed := fp.Fingerprint(changedResult)
	if changed.Fingerprint == third.Fingerprint {
		t.Fatal("tool result change must invalidate fingerprint")
	}
	// Compaction/invalidation resets prefix matching.
	fp.Invalidate()
	compacted := fp.Fingerprint(changedResult)
	if compacted.Incremental {
		t.Fatalf("invalidated fingerprinter must recompute: %+v", compacted)
	}
}
