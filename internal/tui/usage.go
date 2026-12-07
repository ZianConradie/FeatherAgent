package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/featheragent/featheragent/internal/usage"
)

func usageOverlay(tracker *usage.Tracker, sessionID string, contextTokens, contextWindow int) string {
	if tracker == nil {
		return "Usage tracking is unavailable for this runtime."
	}
	snapshot := tracker.Snapshot(time.Now())
	var out strings.Builder
	out.WriteString("Usage\n\n")
	fmt.Fprintf(&out, "context: %s", formatTokens(int64(contextTokens)))
	if contextWindow > 0 {
		percent := 0.0
		if contextWindow > 0 {
			percent = float64(contextTokens) / float64(contextWindow) * 100
		}
		fmt.Fprintf(&out, " / %s (%.1f%%)", formatTokens(int64(contextWindow)), percent)
	} else {
		out.WriteString(" / window unknown")
	}
	fmt.Fprintf(&out, "\nsession: %s\n\n", sessionID)
	writeScope(&out, "Current session", snapshot.Session)
	out.WriteString("\n")
	writeScope(&out, "Today", snapshot.Today)
	out.WriteString("\n")
	writeScope(&out, "Lifetime", snapshot.Lifetime)
	return strings.TrimRight(out.String(), "\n")
}

func writeScope(out *strings.Builder, name string, totals usage.Totals) {
	fmt.Fprintf(out, "%s\n", name)
	fmt.Fprintf(out, "  input %s · output %s · total %s · calls %d (%d reported, %d estimated)\n", formatTokens(totals.InputTokens), formatTokens(totals.OutputTokens), formatTokens(totals.TotalTokens), totals.Calls, totals.ReportedCalls, totals.EstimatedCalls)
	if totals.EstimatedCalls > 0 {
		out.WriteString("  estimated counts use cl100k_base; provider-reported values take precedence\n")
	}
	cached := formatTokens(totals.CachedTokens)
	if totals.CachedUnknown > 0 {
		cached += fmt.Sprintf(" + unknown (%d calls)", totals.CachedUnknown)
	}
	reasoning := formatTokens(totals.ReasoningTokens)
	if totals.ReasoningUnknown > 0 {
		reasoning += fmt.Sprintf(" + unknown (%d calls)", totals.ReasoningUnknown)
	}
	fmt.Fprintf(out, "  cached %s · reasoning %s\n", cached, reasoning)
	if totals.Calls == 0 {
		out.WriteString("  cost unknown (no calls)\n")
	} else if totals.CostKnown {
		fmt.Fprintf(out, "  cost $%.4f\n", totals.CostUSD)
	} else {
		fmt.Fprintf(out, "  cost unknown (%d unpriced calls, known subtotal $%.4f)\n", totals.CostUnknownCalls, totals.CostUSD)
	}
	fmt.Fprintf(out, "  prompt %s · tools %s · history %s · tool results %s · overhead %s\n",
		formatTokens(totals.PromptTokens), formatTokens(totals.ToolTokens), formatTokens(totals.HistoryTokens), formatTokens(totals.ToolResultTokens), formatTokens(totals.OverheadTokens))
	fmt.Fprintf(out, "  RTK saved %s tokens\n", formatTokens(totals.RTKSavedTokens))
	if len(totals.InternalCalls) > 0 {
		var names []string
		for category := range totals.InternalCalls {
			names = append(names, category)
		}
		sort.Strings(names)
		out.WriteString("  internal:")
		for _, category := range names {
			fmt.Fprintf(out, " %s=%d", category, totals.InternalCalls[category])
		}
		out.WriteString("\n")
	}
	if len(totals.Subagents) > 0 {
		var agents []string
		for agent := range totals.Subagents {
			agents = append(agents, agent)
		}
		sort.Strings(agents)
		for _, agent := range agents {
			usage := totals.Subagents[agent]
			fmt.Fprintf(out, "  subagent %s: %s total (%d calls)\n", agent, formatTokens(usage.TotalTokens), usage.Calls)
		}
	}
	if len(totals.Models) > 0 {
		var models []string
		for model := range totals.Models {
			models = append(models, model)
		}
		sort.Strings(models)
		for _, model := range models {
			m := totals.Models[model]
			cost := "unknown"
			if m.CostKnown {
				cost = fmt.Sprintf("$%.4f", m.CostUSD)
			}
			fmt.Fprintf(out, "  model %s: %s in / %s out / %s total / %s (%d calls)\n", model, formatTokens(m.InputTokens), formatTokens(m.OutputTokens), formatTokens(m.TotalTokens), cost, m.Calls)
		}
	}
}

func formatTokens(value int64) string {
	if value < 1000 {
		return fmt.Sprintf("%d", value)
	}
	return fmt.Sprintf("%.1fk", float64(value)/1000)
}
