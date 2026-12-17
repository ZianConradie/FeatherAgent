package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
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

// usageVisibleRows reserves a row for the title and close instructions, plus
// overlay borders. For tiny terminals favor keeping the controls visible.
func (m *Model) usageVisibleRows() int { return max(1, m.height-5) }

func (m *Model) renderUsageOverlay() {
	if len(m.usageLines) == 0 {
		return
	}
	rows := m.usageVisibleRows()
	maxOffset := max(0, len(m.usageLines)-rows)
	m.usageScroll = max(0, min(m.usageScroll, maxOffset))
	width := max(1, m.width-8)
	end := min(len(m.usageLines), m.usageScroll+rows)
	lines := make([]string, 0, end-m.usageScroll)
	for _, line := range m.usageLines[m.usageScroll:end] {
		lines = append(lines, ansi.Truncate(line, width, "…"))
	}
	m.overlay = strings.Join(lines, "\n")
}

func (m *Model) handleUsageKey(key string) {
	switch key {
	case "up":
		m.usageScroll--
	case "down":
		m.usageScroll++
	case "pgup":
		m.usageScroll -= m.usageVisibleRows()
	case "pgdown":
		m.usageScroll += m.usageVisibleRows()
	case "home":
		m.usageScroll = 0
	case "end":
		m.usageScroll = len(m.usageLines)
	}
	m.renderUsageOverlay()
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
	writeTokens := formatTokens(totals.CacheCreationTokens)
	if totals.CacheCreationUnknown > 0 {
		writeTokens += fmt.Sprintf(" + unknown (%d calls)", totals.CacheCreationUnknown)
	}
	fmt.Fprintf(out, "  cached %s · cache write %s · uncached %s · reasoning %s\n", cached, writeTokens, formatTokens(totals.UncachedTokens), reasoning)
	if totals.Calls == 0 {
		out.WriteString("  estimated cost unknown (no calls)\n")
	} else if totals.CostKnown {
		fmt.Fprintf(out, "  estimated cost $%.4f (locally calculated)\n", totals.CostUSD)
	} else {
		fmt.Fprintf(out, "  estimated cost unknown (%d unpriced calls, known subtotal $%.4f)\n", totals.CostUnknownCalls, totals.CostUSD)
	}
	if totals.ReportedCostCalls > 0 {
		fmt.Fprintf(out, "  provider-reported cost $%.4f (%d calls; distinct from local estimate)\n", totals.ReportedCostUSD, totals.ReportedCostCalls)
	} else {
		out.WriteString("  provider-reported cost not available\n")
	}
	fmt.Fprintf(out, "  cache economics: hit rate %.1f%% · decision confidence %.0f%% · est. cache savings $%.4f (counterfactual, not realized) · est. preserve $%.4f · est. rebuild $%.4f\n", totals.CacheHitRate*100, totals.CacheDecisionConfidence*100, totals.EstimatedCacheSavingsUSD, totals.EstimatedPreserveCostUSD, totals.EstimatedRebuildCostUSD)
	if totals.CacheEconomicsUnknownCalls > 0 {
		fmt.Fprintf(out, "  cache economics unknown for %d calls (pricing missing)\n", totals.CacheEconomicsUnknownCalls)
	}
	if totals.KeepaliveCalls > 0 || totals.EstimatedNetKeepaliveSavingsUSD != 0 {
		fmt.Fprintf(out, "  keepalive: calls %d · tokens %s · est. cost $%.4f · est. net keepalive savings $%.4f (estimated)\n", totals.KeepaliveCalls, formatTokens(totals.KeepaliveTokens), totals.KeepaliveCostUSD, totals.EstimatedNetKeepaliveSavingsUSD)
	}
	fmt.Fprintf(out, "  prompt %s · tools %s · history %s · tool results %s · overhead %s\n", formatTokens(totals.PromptTokens), formatTokens(totals.ToolTokens), formatTokens(totals.HistoryTokens), formatTokens(totals.ToolResultTokens), formatTokens(totals.OverheadTokens))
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
			u := totals.Subagents[agent]
			fmt.Fprintf(out, "  subagent %s: %s total (%d calls)\n", agent, formatTokens(u.TotalTokens), u.Calls)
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

// renderBoundedOverlay keeps the header/footer visible even when the terminal
// is too small to draw a border around the full overlay.
func renderBoundedOverlay(width, height int, content string) string {
	width, height = max(1, width), max(1, height)
	rows := make([]string, 0, height)
	if height == 1 {
		return ansi.Truncate("Usage", width, "…")
	}
	rows = append(rows, ansi.Truncate("Usage", width, "…"))
	for _, line := range strings.Split(content, "\n") {
		if len(rows) >= height-1 {
			break
		}
		rows = append(rows, ansi.Truncate(line, width, "…"))
	}
	footer := "Esc"
	if width >= 8 {
		footer = "Esc close"
	}
	footer = ansi.Truncate(footer, width, "…")
	if len(rows) < height {
		rows = append(rows, footer)
	} else {
		rows[height-1] = footer
	}
	return strings.Join(rows, "\n")
}
