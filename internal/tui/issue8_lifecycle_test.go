package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/tui/layout"
)

func TestIssue8PaneManagerFinalStatesIgnoreLateAndDuplicateEvents(t *testing.T) {
	now := time.Unix(100, 0)
	manager := NewPaneManager(160, 50)
	manager.Max = 8
	manager.Timeout = time.Second
	manager.Now = func() time.Time { return now }

	manager.Add(Pane{ID: "ok", Tool: "terminal", Kind: "terminal", Content: "started"})
	manager.Complete("ok", "finished output", false, nil)
	finishedAt := manager.Panes["ok"].VisibleAt
	if finishedAt != now {
		t.Fatalf("completion retention start = %v, want %v", finishedAt, now)
	}
	now = now.Add(time.Second)
	manager.Complete("ok", "late failure", true, nil)
	manager.Finish("ok", "late cancel", PaneCancelled, nil)
	manager.Add(Pane{ID: "ok", Tool: "terminal", Kind: "terminal", Status: PaneFailed, Content: "late add"})
	manager.Append("ok", "late append")
	ok := manager.Panes["ok"]
	if ok == nil || ok.Status != PaneCompleted || ok.Content != "finished output" || ok.VisibleAt != finishedAt {
		t.Fatalf("completed pane was overwritten by late events: %+v", ok)
	}

	manager.Add(Pane{ID: "failed", Tool: "terminal", Kind: "terminal"})
	manager.Complete("failed", "error: boom", true, nil)
	manager.Complete("failed", "late success", false, nil)
	manager.Add(Pane{ID: "failed", Tool: "terminal", Kind: "terminal", Status: PaneCancelled, Content: "late cancel"})
	failed := manager.Panes["failed"]
	if failed == nil || failed.Status != PaneFailed || failed.Content != "error: boom" {
		t.Fatalf("failed pane was overwritten by late events: %+v", failed)
	}

	manager.Add(Pane{ID: "cancelled", Tool: "read_file", Kind: "code"})
	now = now.Add(time.Second)
	manager.Finish("cancelled", "tool interrupted: turn cancelled", PaneCancelled, nil)
	manager.Complete("cancelled", "late success", false, nil)
	manager.Add(Pane{ID: "cancelled", Tool: "read_file", Kind: "code", Status: PaneCompleted, Content: "late complete"})
	cancelled := manager.Panes["cancelled"]
	if cancelled == nil || cancelled.Status != PaneCancelled || cancelled.Content != "tool interrupted: turn cancelled" {
		t.Fatalf("cancelled pane was overwritten by late events: %+v", cancelled)
	}
	if cancelled.StateText() != "cancelled" {
		t.Fatalf("cancelled pane state text = %q, want cancelled", cancelled.StateText())
	}
}

func TestIssue8ModelToolAndTurnTerminalStates(t *testing.T) {
	model := New(nil)
	start := func(id, name string) *agent.ToolCall {
		call := &agent.ToolCall{ID: id, Name: name}
		model.handleEvent(agent.Event{Type: agent.EventToolStarted, ToolName: name, Call: call})
		if model.callPanes[id] == "" {
			t.Fatalf("pane for %s was not created", id)
		}
		return call
	}
	okCall := start("ok", "read_file")
	model.handleEvent(agent.Event{Type: agent.EventToolCompleted, ToolName: "read_file", Call: okCall, Output: "done"})
	failCall := start("fail", "terminal")
	model.handleEvent(agent.Event{Type: agent.EventToolFailed, ToolName: "terminal", Call: failCall, Err: errors.New("boom")})
	cancelCall := start("cancel", "terminal")
	model.handleEvent(agent.Event{Type: agent.EventCancelled})
	failedTurnCall := start("failed-turn", "terminal")
	model.handleEvent(agent.Event{Type: agent.EventFailed, Err: errors.New("provider down")})
	completedTurnCall := start("completed-turn", "terminal")
	model.handleEvent(agent.Event{Type: agent.EventCompleted})

	// Late or duplicate lifecycle events must not rewrite any terminal pane.
	model.handleEvent(agent.Event{Type: agent.EventToolFailed, ToolName: "read_file", Call: okCall, Err: errors.New("late failure")})
	model.handleEvent(agent.Event{Type: agent.EventToolCompleted, ToolName: "terminal", Call: failCall, Output: "late success"})
	model.handleEvent(agent.Event{Type: agent.EventToolCompleted, ToolName: "terminal", Call: cancelCall, Output: "late success"})
	model.handleEvent(agent.Event{Type: agent.EventCancelled})
	model.handleEvent(agent.Event{Type: agent.EventCompleted})

	assertPane := func(call *agent.ToolCall, status PaneStatus, contentPart string) {
		t.Helper()
		pane := model.panes.Panes[model.callPanes[call.ID]]
		if pane == nil || pane.Status != status {
			t.Fatalf("pane %s = %+v, want status %v", call.ID, pane, status)
		}
		if contentPart != "" && !strings.Contains(pane.Content, contentPart) {
			t.Fatalf("pane %s content = %q, want to contain %q", call.ID, pane.Content, contentPart)
		}
	}
	assertPane(okCall, PaneCompleted, "done")
	assertPane(failCall, PaneFailed, "boom")
	assertPane(cancelCall, PaneCancelled, "turn cancelled")
	assertPane(failedTurnCall, PaneFailed, "turn failed")
	assertPane(completedTurnCall, PaneFailed, "turn completed without tool result")
}

func TestIssue8OutOfOrderAndRemovedPaneEvents(t *testing.T) {
	model := New(nil)

	// Terminal event arriving before start must finalize a materialized pane.
	early := &agent.ToolCall{ID: "early", Name: "read_file"}
	model.handleEvent(agent.Event{Type: agent.EventToolCompleted, ToolName: "read_file", Call: early, Output: "early output"})
	pane := model.panes.Panes[layout.ID("early")]
	if pane == nil || pane.Status != PaneCompleted || pane.Content != "early output" {
		t.Fatalf("early completed pane = %+v", pane)
	}
	model.handleEvent(agent.Event{Type: agent.EventToolStarted, ToolName: "read_file", Call: early})
	pane = model.panes.Panes[layout.ID("early")]
	if pane == nil || pane.Status != PaneCompleted || pane.Content != "early output" {
		t.Fatalf("delayed start rewrote out-of-order terminal pane: %+v", pane)
	}

	// Delayed events for a removed pane must not recreate it.
	removed := &agent.ToolCall{ID: "removed", Name: "read_file"}
	model.handleEvent(agent.Event{Type: agent.EventToolStarted, ToolName: "read_file", Call: removed})
	model.panes.Remove(layout.ID("removed"))
	delete(model.callPanes, "removed")
	model.handleEvent(agent.Event{Type: agent.EventToolStarted, ToolName: "read_file", Call: removed})
	model.handleEvent(agent.Event{Type: agent.EventToolCompleted, ToolName: "read_file", Call: removed, Output: "late"})
	if pane := model.panes.Panes[layout.ID("removed")]; pane != nil {
		t.Fatalf("removed pane recreated by delayed event: %+v", pane)
	}

	// Clearing a finished pane tombstones it as well.
	finished := &agent.ToolCall{ID: "finished", Name: "read_file"}
	model.handleEvent(agent.Event{Type: agent.EventToolStarted, ToolName: "read_file", Call: finished})
	model.handleEvent(agent.Event{Type: agent.EventToolCompleted, ToolName: "read_file", Call: finished, Output: "done"})
	model.clearCompletedPanes()
	if pane := model.panes.Panes[layout.ID("finished")]; pane != nil {
		t.Fatalf("finished pane was not cleared: %+v", pane)
	}
	model.handleEvent(agent.Event{Type: agent.EventToolStarted, ToolName: "read_file", Call: finished})
	model.handleEvent(agent.Event{Type: agent.EventToolCompleted, ToolName: "read_file", Call: finished, Output: "late"})
	if pane := model.panes.Panes[layout.ID("finished")]; pane != nil {
		t.Fatalf("cleared pane recreated by delayed event: %+v", pane)
	}
}

func TestIssue8RetentionLongRunningAndConcurrentPanes(t *testing.T) {
	now := time.Unix(200, 0)
	manager := NewPaneManager(160, 50)
	manager.Max = 4
	manager.Timeout = time.Second
	manager.Now = func() time.Time { return now }

	for _, id := range []layout.ID{"long", "peer"} {
		if _, queued := manager.Add(Pane{ID: id, Tool: "terminal", Kind: "terminal"}); queued {
			t.Fatalf("pane %s was queued below capacity", id)
		}
	}
	now = now.Add(10 * time.Second)
	if expired := manager.Expire(now); len(expired) != 0 {
		t.Fatalf("long-running panes expired before finishing: %v", expired)
	}
	for _, id := range []layout.ID{"long", "peer"} {
		pane := manager.Panes[id]
		if pane == nil || pane.Status != PaneRunning || !pane.VisibleAt.IsZero() {
			t.Fatalf("running pane %s was removed or started retention early: %+v", id, pane)
		}
	}

	manager.Complete("long", "finished output", false, nil)
	if pane := manager.Panes["long"]; pane == nil || pane.VisibleAt != now || pane.Status != PaneCompleted {
		t.Fatalf("completed pane retention = %+v, want start at %v", pane, now)
	}
	if expired := manager.Expire(now.Add(manager.Timeout - time.Nanosecond)); len(expired) != 0 {
		t.Fatalf("completed pane expired before retention elapsed: %v", expired)
	}
	if expired := manager.Expire(now.Add(manager.Timeout)); len(expired) != 1 || expired[0] != "long" {
		t.Fatalf("expired visible panes = %v, want only long", expired)
	}
	if pane := manager.Panes["peer"]; pane == nil || pane.Status != PaneRunning || !pane.VisibleAt.IsZero() {
		t.Fatalf("concurrent running pane was disturbed: %+v", pane)
	}
}

func TestIssue8QueuedRetentionCancellationAndCleanupCapacity(t *testing.T) {
	now := time.Unix(300, 0)
	manager := NewPaneManager(160, 50)
	manager.Max = 3 // chat plus two visible tools
	manager.Timeout = time.Second
	manager.Now = func() time.Time { return now }

	for _, id := range []layout.ID{"busy1", "busy2"} {
		if _, queued := manager.Add(Pane{ID: id, Tool: "terminal", Kind: "terminal"}); queued {
			t.Fatalf("running pane %s was queued below capacity", id)
		}
	}
	if _, queued := manager.Add(Pane{ID: "queued", Tool: "terminal", Kind: "terminal"}); !queued {
		t.Fatal("third running pane did not wait for capacity")
	}
	now = now.Add(5 * time.Second)
	if expired := manager.Expire(now); len(expired) != 0 {
		t.Fatalf("running panes expired: %v", expired)
	}
	if len(manager.Queue) != 1 || manager.Queue[0].Pane.Status != PaneRunning || !manager.Queue[0].Pane.VisibleAt.IsZero() {
		t.Fatalf("queued running pane = %+v", manager.Queue)
	}

	manager.Complete("queued", "queued output", false, nil)
	if len(manager.Queue) != 1 || manager.Queue[0].Pane.Status != PaneCompleted || manager.Queue[0].Pane.VisibleAt != now {
		t.Fatalf("queued completed pane = %+v", manager.Queue)
	}
	if expired := manager.Expire(now.Add(manager.Timeout - time.Nanosecond)); len(expired) != 0 {
		t.Fatalf("queued completed pane expired early: %v", expired)
	}
	if expired := manager.Expire(now.Add(manager.Timeout)); len(expired) != 1 || expired[0] != "queued" {
		t.Fatalf("expired queued panes = %v, want queued", expired)
	}
	if len(manager.Queue) != 0 || manager.Panes["busy1"] == nil || manager.Panes["busy2"] == nil {
		t.Fatalf("running panes disturbed by queue cleanup: panes=%v queue=%v", manager.Panes, manager.Queue)
	}

	changed := manager.CancelRunning("tool interrupted: turn cancelled")
	if len(changed) != 2 {
		t.Fatalf("cancelled visible panes = %v, want busy1 and busy2", changed)
	}
	for _, id := range []layout.ID{"busy1", "busy2"} {
		pane := manager.Panes[id]
		if pane == nil || pane.Status != PaneCancelled || pane.VisibleAt != now || !strings.Contains(pane.Content, "interrupted") {
			t.Fatalf("cancelled pane %s = %+v", id, pane)
		}
	}
	removed := manager.ClearCompleted()
	if len(removed) != 2 || manager.Panes["busy1"] != nil || manager.Panes["busy2"] != nil || manager.Panes[ChatPaneID] == nil {
		t.Fatalf("cleanup after cancellation removed=%v panes=%v", removed, manager.Panes)
	}

	// Removing a queued pane must not allow it to revive when capacity opens.
	manager.Add(Pane{ID: "busy3", Tool: "terminal", Kind: "terminal"})
	manager.Add(Pane{ID: "busy4", Tool: "terminal", Kind: "terminal"})
	manager.Add(Pane{ID: "queued-remove", Tool: "terminal", Kind: "terminal"})
	if len(manager.Queue) != 1 {
		t.Fatalf("queued pane was not queued: %+v", manager.Queue)
	}
	manager.Remove("queued-remove")
	if len(manager.Queue) != 0 || manager.Panes["queued-remove"] != nil {
		t.Fatalf("removed queued pane remained: panes=%v queue=%v", manager.Panes, manager.Queue)
	}
	manager.Complete("busy3", "done", false, nil)
	manager.ClearCompleted()
	if manager.Panes["queued-remove"] != nil {
		t.Fatalf("removed queued pane revived: %+v", manager.Panes["queued-remove"])
	}
}

type issue8HistoryAPI struct {
	client.API
	records []client.HistoryRecord
}

func (a *issue8HistoryAPI) History(context.Context, string) ([]client.HistoryRecord, error) {
	return a.records, nil
}

func TestIssue8RestoreKeepsTerminalOutcomesAndGenuinelyRunningWork(t *testing.T) {
	records := []client.HistoryRecord{
		{Type: "tool_calls", TurnID: "t-cancel", Calls: []client.ToolCall{{ID: "cancel", Name: "read_file"}}},
		{Type: "turn_cancelled", TurnID: "t-cancel", At: time.Unix(10, 0)},
		{Type: "tool_result", TurnID: "t-cancel", ToolCallID: "cancel", ToolName: "read_file", Output: "late success", At: time.Unix(11, 0)},
		{Type: "tool_calls", TurnID: "t-fail", Calls: []client.ToolCall{{ID: "fail", Name: "terminal"}}},
		{Type: "turn_failed", TurnID: "t-fail", At: time.Unix(12, 0)},
		{Type: "tool_calls", TurnID: "t-done", Calls: []client.ToolCall{{ID: "done", Name: "read_file"}}},
		{Type: "tool_result", TurnID: "t-done", ToolCallID: "done", ToolName: "read_file", Output: "final output", At: time.Unix(13, 0)},
		{Type: "tool_calls", TurnID: "t-pending", Calls: []client.ToolCall{{ID: "pending", Name: "terminal"}}},
		{Type: "turn_completed", TurnID: "t-pending", At: time.Unix(14, 0)},
		{Type: "tool_calls", TurnID: "t-running", Calls: []client.ToolCall{{ID: "running", Name: "terminal"}}},
	}

	model := New(nil)
	model.executionAPI = &issue8HistoryAPI{records: records}
	model.executionSession = "session"
	for _, id := range []layout.ID{"cancel", "fail", "done", "pending", "running"} {
		model.panes.Add(Pane{ID: id, Tool: "terminal", Kind: "terminal"})
	}
	model.restoreToolPanesFromHistory(nil)
	assertRestored := func(m *Model) {
		t.Helper()
		cancel := m.panes.Panes["cancel"]
		if cancel == nil || cancel.Status != PaneCancelled || strings.Contains(cancel.Content, "late success") {
			t.Fatalf("restored cancelled pane = %+v, want cancelled original outcome", cancel)
		}
		fail := m.panes.Panes["fail"]
		if fail == nil || fail.Status != PaneFailed {
			t.Fatalf("restored failed pane = %+v, want failed", fail)
		}
		done := m.panes.Panes["done"]
		if done == nil || done.Status != PaneCompleted || done.Content != "final output" {
			t.Fatalf("restored completed pane = %+v, want completed output", done)
		}
		pending := m.panes.Panes["pending"]
		if pending == nil || pending.Status != PaneFailed || !strings.Contains(pending.Content, "turn completed") {
			t.Fatalf("restored turn-completed pending pane = %+v, want failed", pending)
		}
		running := m.panes.Panes["running"]
		if running == nil || running.Status != PaneRunning || !running.VisibleAt.IsZero() {
			t.Fatalf("restored running pane = %+v, want running without retention clock", running)
		}
	}
	assertRestored(model)

	clientModel := New(nil)
	clientModel.restoreClientHistory(records)
	assertRestored(clientModel)
}

func TestIssue8RestoreSnapshotInterruptedToolIsFailed(t *testing.T) {
	model := New(nil)
	model.panes.Add(Pane{ID: "old", Tool: "read_file", Kind: "code"})
	model.restoreToolPanesFromHistory([]client.Message{{Role: "tool", ToolCallID: "old", Content: "not executed: previous turn interrupted"}})
	pane := model.panes.Panes["old"]
	if pane == nil || pane.Status != PaneFailed || !strings.Contains(pane.Content, "interrupted") {
		t.Fatalf("restored interrupted snapshot pane = %+v, want failed", pane)
	}
}

type issue8SubagentAPI struct {
	client.API
	items []client.Subagent
}

func (a *issue8SubagentAPI) ListSubagents(context.Context, string) ([]client.Subagent, error) {
	return a.items, nil
}

func TestIssue8SubagentEventKeepsUnrelatedPanes(t *testing.T) {
	items := []client.Subagent{
		{ID: "one", Profile: "review", Task: "first", Status: "running"},
		{ID: "two", Profile: "review", Task: "second", Status: "running"},
	}
	model := New(nil)
	model.executionSession = "session"
	model.executionAPI = &issue8SubagentAPI{items: items}
	model.renderClientSubagents(items)
	items[1].Status = "completed"
	model.handleClientSubagentEvent(client.Event{Event: agent.Event{Type: agent.EventSubagent}})
	for _, id := range []layout.ID{"subagent-one", "subagent-two"} {
		if pane := model.panes.Panes[id]; pane == nil {
			t.Fatalf("subagent event removed unrelated pane %s", id)
		}
	}
	if pane := model.panes.Panes["subagent-two"]; pane.Status != PaneCompleted {
		t.Fatalf("updated subagent status = %v, want completed", pane.Status)
	}
}
