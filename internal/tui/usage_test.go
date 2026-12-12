package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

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
	model.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	model.handleInput("/usage")
	for _, want := range []string{"Current session", "Today", "Lifetime", "input 135", "2 reported, 1 estimated", "cl100k_base", "cached 20", "reasoning 10", "RTK saved 75", "compaction=1", "model main", "cost", "unpriced calls"} {
		if !strings.Contains(strings.Join(model.usageLines, "\n"), want) {
			t.Fatalf("usage overlay missing %q:\n%s", want, model.overlay)
		}
	}
	if strings.Contains(strings.Join(model.usageLines, "\n"), "cost $0.0000 (") {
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

func TestUsageOverlayBoundsScrollAndResize(t *testing.T) {
	m := New(nil)
	m.Update(tea.WindowSizeMsg{Width: 10, Height: 3})
	m.handleInput("/usage")
	view := ansi.Strip(m.View())
	if strings.Count(view, "\n")+1 > 3 {
		t.Fatalf("small overlay overflow: %q", view)
	}
	if !strings.Contains(view, "close") {
		t.Fatalf("close hint missing: %q", view)
	}
	m.width, m.height = 42, 12
	m.usageLines = []string{"Usage"}
	for i := 0; i < 70; i++ {
		m.usageLines = append(m.usageLines, fmt.Sprintf("statistic-%02d long content", i))
	}
	m.renderUsageOverlay()
	before := m.input.Value()
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if m.input.Value() != before || m.usageScroll != 1 {
		t.Fatal("down key affected chat or failed to scroll")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	if m.usageScroll <= 1 {
		t.Fatal("PageDown failed")
	}
	m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelDown})
	if m.input.Value() != before {
		t.Fatal("mouse wheel affected chat")
	}
	m.Update(tea.WindowSizeMsg{Width: 20, Height: 7})
	if len(strings.Split(m.overlay, "\n")) > 2 {
		t.Fatalf("resize overflow %q", m.overlay)
	}
	for _, line := range strings.Split(m.overlay, "\n") {
		if ansi.StringWidth(line) > 12 {
			t.Fatalf("horizontal overflow: %q", line)
		}
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.usageLines != nil {
		t.Fatal("usage overlay stayed open")
	}
}
