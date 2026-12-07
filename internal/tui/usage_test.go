package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/usage"
)

type tuiCompactor struct{ result agent.CompactionResult }

func (c *tuiCompactor) Compact(context.Context, agent.CompactionRequest) (agent.CompactionResult, error) {
	return c.result, nil
}

func TestUsageOverlayShowsScopesBreakdownsAndUnknowns(t *testing.T) {
	tracker, err := usage.NewTracker(nil)
	if err != nil {
		t.Fatal(err)
	}
	tracker.SetSession("session-id")
	tracker.SetPricing(map[string]usage.Pricing{"main": {InputPerMillion: 1, OutputPerMillion: 2, Known: true}})
	for _, call := range []usage.Call{
		{Model: "main", Category: "main", InputTokens: 100, OutputTokens: 50, CachedTokens: 20, ReasoningTokens: 10, CachedKnown: true, ReasoningKnown: true, Reported: true, PromptTokens: 10, ToolTokens: 5, HistoryTokens: 80, ToolResultTokens: 5, OverheadTokens: 2},
		{Model: "main", Category: "compaction", InputTokens: 30, OutputTokens: 10, Reported: true},
		{Model: "other", Category: "service", InputTokens: 5, OutputTokens: 1, Reported: false},
	} {
		if err := tracker.RecordCall(call); err != nil {
			t.Fatal(err)
		}
	}
	if err := tracker.RecordRTKEvent("session-id", 100, 25, 75); err != nil {
		t.Fatal(err)
	}
	model := New(&sessions.Runtime{Session: sessions.Metadata{ID: "session-id"}, Usage: tracker, Agent: agent.Runtime{Model: "main"}})
	model.handleInput("/usage")
	for _, want := range []string{"Current session", "Today", "Lifetime", "input 135", "2 reported, 1 estimated", "cl100k_base", "cached 20", "reasoning 10", "RTK saved 75", "compaction=1", "model main", "cost", "unpriced calls"} {
		if !strings.Contains(model.overlay, want) {
			t.Fatalf("usage overlay missing %q:\n%s", want, model.overlay)
		}
	}
	if strings.Contains(model.overlay, "cost $0.0000 (") {
		t.Fatalf("unknown cost was displayed as zero:\n%s", model.overlay)
	}
}

func TestCompactCommandUsesRuntimeAndReportsResult(t *testing.T) {
	store := sessions.NewStore(t.TempDir())
	metadata, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append(metadata.ID, sessions.Record{Type: "user_message", Content: "old"}); err != nil {
		t.Fatal(err)
	}
	runtime := &sessions.Runtime{
		Agent:   agent.Runtime{Compactor: &tuiCompactor{result: agent.CompactionResult{Summary: "summary", Context: []agent.Message{{Role: "system", Content: "summary"}}, Removed: 1}}},
		Store:   store,
		Session: metadata,
	}
	model := New(runtime)
	cmd := model.handleInput("/compact")
	if cmd == nil {
		t.Fatal("/compact did not start compaction")
	}
	msg := cmd()
	updated, _ := model.Update(msg)
	if !strings.Contains(updated.(*Model).overlay, "Context compacted") || !strings.Contains(updated.(*Model).overlay, "summary") {
		t.Fatalf("compact overlay = %q", updated.(*Model).overlay)
	}

	noCompactor := New(&sessions.Runtime{})
	noCompactor.handleInput("/compact")
	if !strings.Contains(noCompactor.status, "not configured") {
		t.Fatalf("status = %q", noCompactor.status)
	}
}
