package tui

import (
	"fmt"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/usage"
	"strings"
	"time"
)

func clientUsageOverlay(records []client.Usage, session string, context gateway.ContextUsage) string {
	now := time.Now()
	snapshot := usage.Snapshot{}
	global := usage.Totals{Models: map[string]*usage.Totals{}, Subagents: map[string]*usage.Totals{}, InternalCalls: map[string]int64{}}
	tracker := &usage.Tracker{}
	tracker.SetSession(session)
	for _, r := range records {
		ev := usage.Event{Type: r.Type, At: r.At, SessionID: r.SessionID, AgentID: r.AgentID, Model: r.Model, Category: r.Category, InputTokens: int(r.InputTokens), OutputTokens: int(r.OutputTokens), CachedTokens: int(r.CachedTokens), ReasoningTokens: int(r.ReasoningTokens), CachedKnown: r.CachedKnown, ReasoningKnown: r.ReasoningKnown, Reported: r.Reported, PromptTokens: int(r.PromptTokens), ToolTokens: int(r.ToolTokens), HistoryTokens: int(r.HistoryTokens), ToolResultTokens: int(r.ToolResultTokens), OverheadTokens: int(r.OverheadTokens), CostUSD: r.CostUSD}
		tracker.RecordEvent(ev)
		if ev.Type == "call" {
			addClientGlobal(&global, r)
		}
	}
	snapshot = tracker.Snapshot(now)
	var out strings.Builder
	fmt.Fprintf(&out, "Usage\n\ncontext: %s", formatTokens(int64(context.UsedTokens)))
	if context.WindowTokens > 0 {
		fmt.Fprintf(&out, " / %s (%.1f%%)", formatTokens(int64(context.WindowTokens)), float64(context.UsedTokens)*100/float64(context.WindowTokens))
	} else {
		out.WriteString(" / window unknown")
	}
	fmt.Fprintf(&out, "\nsession: %s\n\n", session)
	writeScope(&out, "Current session", snapshot.Session)
	out.WriteString("\n")
	writeScope(&out, "Today (global)", snapshot.Today)
	out.WriteString("\n")
	writeScope(&out, "Lifetime (global)", global)
	return strings.TrimRight(out.String(), "\n")
}
func addClientGlobal(t *usage.Totals, r client.Usage) {
	t.Calls++
	t.InputTokens += r.InputTokens
	t.OutputTokens += r.OutputTokens
	t.CachedTokens += r.CachedTokens
	t.ReasoningTokens += r.ReasoningTokens
	t.TotalTokens += r.InputTokens + r.OutputTokens
	if r.CostUSD != nil {
		t.CostUSD += *r.CostUSD
	} else {
		t.CostUnknownCalls++
	}
	t.CostKnown = t.CostUnknownCalls == 0
	if r.Model != "" {
		m := t.Models[r.Model]
		if m == nil {
			m = &usage.Totals{}
			t.Models[r.Model] = m
		}
		m.Calls++
		m.InputTokens += r.InputTokens
		m.OutputTokens += r.OutputTokens
		m.TotalTokens += r.InputTokens + r.OutputTokens
		if r.CostUSD != nil {
			m.CostUSD += *r.CostUSD
			m.CostKnown = true
		}
	}
	if r.Category != "" && r.Category != "main" {
		m := t.Subagents[r.Category]
		if m == nil {
			m = &usage.Totals{}
			t.Subagents[r.Category] = m
		}
		m.Calls++
		m.TotalTokens += r.InputTokens + r.OutputTokens
	}
}
