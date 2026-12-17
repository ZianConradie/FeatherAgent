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
		ev := usage.Event{Type: r.Type, At: r.At, SessionID: r.SessionID, AgentID: r.AgentID, Model: r.Model, Category: r.Category, InputTokens: int(r.InputTokens), OutputTokens: int(r.OutputTokens), CachedTokens: int(r.CachedTokens), CacheCreationTokens: int(r.CacheCreationTokens), ReasoningTokens: int(r.ReasoningTokens), CachedKnown: r.CachedKnown, CacheCreationKnown: r.CacheCreationKnown, ReasoningKnown: r.ReasoningKnown, Reported: r.Reported, ProviderCostUSD: r.ProviderCostUSD, PromptTokens: int(r.PromptTokens), ToolTokens: int(r.ToolTokens), HistoryTokens: int(r.HistoryTokens), ToolResultTokens: int(r.ToolResultTokens), OverheadTokens: int(r.OverheadTokens), CostUSD: r.CostUSD, CacheSavingsUSD: r.EstimatedCacheSavingsUSD, PreserveCostUSD: r.EstimatedPreserveCostUSD, RebuildCostUSD: r.EstimatedRebuildCostUSD, CacheConfidence: r.CacheDecisionConfidence, EstimatedKeepaliveSavingsUSD: r.EstimatedNetKeepaliveSavingsUSD}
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
	t.CacheCreationTokens += r.CacheCreationTokens
	uncached := r.InputTokens - r.CachedTokens - r.CacheCreationTokens
	if uncached > 0 {
		t.UncachedTokens += uncached
	}
	t.ReasoningTokens += r.ReasoningTokens
	t.TotalTokens += r.InputTokens + r.OutputTokens
	if r.CostUSD != nil {
		t.CostUSD += *r.CostUSD
		t.EstimatedPreserveCostUSD += *r.CostUSD
	} else {
		t.CostUnknownCalls++
	}
	t.CostKnown = t.CostUnknownCalls == 0
	if r.ProviderCostUSD != nil {
		t.ReportedCostUSD += *r.ProviderCostUSD
		t.ReportedCostCalls++
	}
	if r.EstimatedCacheSavingsUSD != nil {
		t.EstimatedCacheSavingsUSD += *r.EstimatedCacheSavingsUSD
	} else {
		t.CacheEconomicsUnknownCalls++
	}
	if r.EstimatedRebuildCostUSD != nil {
		t.EstimatedRebuildCostUSD += *r.EstimatedRebuildCostUSD
	}
	if r.EstimatedNetKeepaliveSavingsUSD != nil {
		t.EstimatedNetKeepaliveSavingsUSD += *r.EstimatedNetKeepaliveSavingsUSD
	}
	if r.Category == "cache-keepalive" {
		t.KeepaliveCalls++
		t.KeepaliveTokens += r.InputTokens + r.OutputTokens
		if r.CostUSD != nil {
			t.KeepaliveCostUSD += *r.CostUSD
		}
	}
	if r.InputTokens > 0 {
		t.CacheHitRate = float64(t.CachedTokens) / float64(t.InputTokens)
	}
	if r.CachedKnown || r.Reported {
		t.CacheDecisionConfidence = (t.CacheDecisionConfidence*float64(t.Calls-1) + r.CacheDecisionConfidence) / float64(t.Calls)
	}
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
