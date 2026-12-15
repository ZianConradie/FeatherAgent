package tui

import (
	"errors"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/sessions"
)

func TestClientContextUsageFreshAcrossMultipleModelRounds(t *testing.T) {
	m, _, _, id := clientModelFixture(t)
	seq := m.lastSequence
	m.consumeClientEvent(client.Event{
		SessionID: id,
		Sequence:  seq + 1,
		Event: agent.Event{
			Type:         agent.EventContextSnapshot,
			Messages:     []agent.Message{{Role: "user", Content: "round one"}},
			ContextUsage: &gateway.ContextUsage{UsedTokens: 120, WindowTokens: 1000},
		},
	})
	if got := m.contextTokenCount(); got != 120 {
		t.Fatalf("round one context tokens = %d, want 120", got)
	}
	m.consumeClientEvent(client.Event{
		SessionID: id,
		Sequence:  seq + 2,
		Event: agent.Event{
			Type:         agent.EventContextSnapshot,
			Messages:     []agent.Message{{Role: "user", Content: "round two"}},
			ContextUsage: &gateway.ContextUsage{UsedTokens: 260, WindowTokens: 1000},
		},
	})
	if got := m.contextTokenCount(); got != 260 {
		t.Fatalf("round two context tokens = %d, want 260 (stale cache)", got)
	}
	if m.clientContext.WindowTokens != 1000 {
		t.Fatalf("window tokens = %d, want 1000", m.clientContext.WindowTokens)
	}
	m.applyClientSnapshotState(client.Snapshot{ContextUsage: gateway.ContextUsage{UsedTokens: 390, WindowTokens: 1000}}, false)
	if got := m.contextTokenCount(); got != 390 {
		t.Fatalf("snapshot context tokens = %d, want 390", got)
	}
}

func TestStaleClientAsyncResponsesIgnoredAfterSessionSwitch(t *testing.T) {
	m, _, _, oldID := clientModelFixture(t)
	m.executionSession = "new-session"
	m.status = "current"
	m.overlay = "current"
	m.clientUsage = nil
	m.clientUsageCost = "unknown"
	beforeSnapshot := len(m.snapshot)
	stale := errors.New("stale session failure")

	_, _ = m.Update(clientSteerMsg{session: oldID, err: stale})
	_, _ = m.Update(clientQueueActionMsg{session: oldID, action: "submit", err: stale})
	_, _ = m.Update(clientUsageMsg{session: oldID, records: []client.Usage{{Category: "old"}}})
	_, _ = m.Update(clientUsageRefreshMsg{session: oldID, records: []client.Usage{{Category: "old"}}})
	_, _ = m.Update(clientMCPMsg{session: oldID, err: stale})
	_, _ = m.Update(clientMCPSetMsg{session: oldID, err: stale})
	_, _ = m.Update(clientSkillMsg{session: oldID, err: stale})
	_, _ = m.Update(clientSubagentsMsg{session: oldID, err: stale})
	_, _ = m.Update(clientSubagentActionMsg{session: oldID, err: stale})
	_, _ = m.Update(clientCompactionStartedMsg{session: oldID, err: stale})
	_, _ = m.Update(clientCompactionDoneMsg{session: oldID, err: stale})
	_, _ = m.Update(clientRefreshMsg{
		session: oldID,
		snapshot: client.Snapshot{
			Sequence: 99,
			Messages: []client.Message{{Role: "assistant", Content: "stale snapshot"}},
		},
	})

	if m.status != "current" || m.overlay != "current" {
		t.Fatalf("stale response changed UI: status=%q overlay=%q", m.status, m.overlay)
	}
	if len(m.clientUsage) != 0 || m.clientUsageCost != "unknown" {
		t.Fatalf("stale response changed usage: %+v cost=%q", m.clientUsage, m.clientUsageCost)
	}
	if len(m.snapshot) != beforeSnapshot {
		t.Fatalf("stale snapshot changed conversation: %+v", m.snapshot)
	}
	if m.turnActive {
		t.Fatal("stale compaction response activated turn")
	}
}

func TestHelpListsEveryAdvertisedCommandIncludingCopy(t *testing.T) {
	m := New(nil)
	m.handleInput("/help")
	for _, command := range Commands {
		if !strings.Contains(m.overlay, command.Name) {
			t.Errorf("help overlay omits advertised command %s", command.Name)
		}
	}
	if !strings.Contains(m.overlay, "/copy") {
		t.Fatal("help overlay omits /copy")
	}
	completed := map[string]bool{}
	for _, entry := range slashCommands {
		completed[strings.TrimSpace(entry)] = true
	}
	if len(completed) != len(Commands) {
		t.Fatalf("completion has %d commands, advertised %d", len(completed), len(Commands))
	}
	for _, command := range Commands {
		if !completed[command.Name] {
			t.Errorf("completion omits advertised command %s", command.Name)
		}
	}
}

func TestDemoRuntimeStatusDoesNotReportLiveMode(t *testing.T) {
	model := New(&sessions.Runtime{Agent: agent.Runtime{Provider: completedWorkerProvider{}, Model: "demo"}})
	model.width, model.height = 160, 40
	model.panes.Resize(model.width, max(1, model.height-7))
	view := ansi.Strip(model.View())
	if !strings.Contains(view, "demo · mode demo") || strings.Contains(view, "mode live") {
		t.Fatalf("demo runtime status misreported mode: %q", view)
	}
}

func TestConfigBusyErrorsExplainHowToProceed(t *testing.T) {
	err := configUpdateError(gateway.ErrConfigBusy)
	if !errors.Is(err, gateway.ErrConfigBusy) {
		t.Fatalf("wrapped error lost ErrConfigBusy: %v", err)
	}
	for _, want := range []string{"wait", "cancel", "try again"} {
		if !strings.Contains(strings.ToLower(err.Error()), want) {
			t.Fatalf("config busy error %q missing %q", err.Error(), want)
		}
	}
}
