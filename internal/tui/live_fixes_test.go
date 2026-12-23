package tui

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/subagents"
)

// TestFailedWebToolPanesShowErrorDetails covers the live-test bug where failed
// web_search and web_fetch panes showed only their arguments.
func TestFailedWebToolPanesShowErrorDetails(t *testing.T) {
	for _, tool := range []string{"web_search", "web_extract", "web_fetch", "web_browse", "web_crawl", "web_recall", "web_capabilities"} {
		t.Run(tool, func(t *testing.T) {
			model := New(nil)
			call := &agent.ToolCall{ID: "call-" + tool, Name: tool, Arguments: json.RawMessage(`{"query":"public docs"}`)}
			model.handleEvent(agent.Event{Type: agent.EventToolStarted, ToolName: tool, Call: call})
			paneID := model.callPanes[call.ID]
			if paneID == "" {
				t.Fatal("tool pane was not created")
			}
			model.handleEvent(agent.Event{
				Type: agent.EventToolFailed, ToolName: tool, Call: call,
				Err: errors.New("network unreachable"),
			})
			pane := model.panes.Panes[paneID]
			if pane == nil || pane.Status != PaneFailed {
				t.Fatalf("pane = %+v, want failed", pane)
			}
			if !strings.Contains(pane.Content, "network unreachable") {
				t.Fatalf("pane content lacks the failure detail: %q", pane.Content)
			}
			rendered := ansi.Strip(renderPane(pane, 60, 16, false))
			if !strings.Contains(rendered, "network unreachable") {
				t.Fatalf("rendered failed pane lacks the error: %q", rendered)
			}
		})
	}
}

func TestCancelledTurnFinalizesRunningToolPanesButNotSubagentsOrTodos(t *testing.T) {
	model := New(nil)
	call := &agent.ToolCall{ID: "call-term", Name: "terminal", Arguments: json.RawMessage(`{"command":"sleep 30"}`)}
	model.handleEvent(agent.Event{Type: agent.EventToolStarted, ToolName: "terminal", Call: call})
	paneID := model.callPanes[call.ID]
	subagentID, _ := model.panes.Add(Pane{ID: "subagent-running", Tool: "subagent", Kind: "subagent", Status: PaneRunning})
	todoID := model.panes.AddPersistent(Pane{ID: todoPaneID, Tool: "todo", Kind: "todo", Status: PaneRunning})

	model.handleEvent(agent.Event{Type: agent.EventCancelled})

	pane := model.panes.Panes[paneID]
	if pane == nil || pane.Status != PaneCancelled {
		t.Fatalf("cancelled tool pane = %+v, want cancelled", pane)
	}
	if !strings.Contains(pane.Content, "interrupted") {
		t.Fatalf("cancelled tool pane has no explanation: %q", pane.Content)
	}
	if sub := model.panes.Panes[subagentID]; sub == nil || sub.Status != PaneRunning {
		t.Fatalf("subagent pane was finalized by cancellation: %+v", sub)
	}
	if todo := model.panes.Panes[todoID]; todo == nil || todo.Status != PaneRunning {
		t.Fatalf("persistent todo pane was finalized by cancellation: %+v", todo)
	}

	model.clearCompletedPanes()
	if model.panes.Panes[paneID] != nil {
		t.Fatal("cancelled tool pane was not eligible for ordinary cleanup")
	}
	if model.panes.Panes[subagentID] == nil || model.panes.Panes[todoID] == nil {
		t.Fatal("ordinary cleanup removed a protected pane")
	}
}

func todoPayload(t *testing.T) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(map[string]any{
		"revision": 1,
		"items": []map[string]string{
			{"id": "t-1", "content": "Keep this task", "status": "in_progress"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestTodoPaneHidesAfterInactivityAndReopens(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	model := New(nil)
	model.panes.Now = func() time.Time { return now }
	model.agentState = "READY"
	model.applyTodo(todoPayload(t))
	if model.panes.Panes[todoPaneID] == nil {
		t.Fatal("todo pane was not created")
	}

	// An active owner keeps the pane, even past the timeout.
	model.agentState = "WORKING"
	now = now.Add(31 * time.Minute)
	model.Update(tickMsg(now))
	if model.panes.Panes[todoPaneID] == nil {
		t.Fatal("todo pane expired while its agent was working")
	}

	// Once idle, the expired pane is hidden without discarding the checklist.
	model.agentState = "READY"
	now = now.Add(time.Minute)
	model.Update(tickMsg(now))
	if model.panes.Panes[todoPaneID] != nil {
		t.Fatal("idle todo pane was not hidden after 30 minutes")
	}
	if model.focus == todoPaneID {
		t.Fatal("focus stayed on the hidden todo pane")
	}

	model.applyTodo(todoPayload(t))
	pane := model.panes.Panes[todoPaneID]
	if pane == nil || !strings.Contains(pane.Content, "Keep this task") {
		t.Fatalf("using the todo tool did not reopen the preserved checklist: %+v", pane)
	}
}

func TestTodoInactivityIsIndependentPerClient(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	parent := New(nil)
	parent.panes.Now = clock
	child := New(nil)
	child.panes.Now = clock
	parent.agentState, child.agentState = "READY", "READY"
	parent.applyTodo(todoPayload(t))
	child.applyTodo(todoPayload(t))

	now = now.Add(31 * time.Minute)
	// The child's owning subagent is still working, so only the parent hides.
	child.agentState = "WORKING"
	if !parent.expireTodoPane(now) {
		t.Fatal("idle parent todo pane did not expire")
	}
	if child.expireTodoPane(now) {
		t.Fatal("child todo pane expired while its agent was working")
	}
	if child.panes.Panes[todoPaneID] == nil {
		t.Fatal("child todo pane was removed")
	}
	child.agentState = "READY"
	now = now.Add(time.Minute)
	if !child.expireTodoPane(now) {
		t.Fatal("idle child todo pane did not expire independently")
	}
}

// completedWorkerProvider finishes immediately so workers reach a terminal
// state before session rebinding.
type completedWorkerProvider struct{}

func (completedWorkerProvider) Stream(context.Context, agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out := make(chan agent.StreamEvent, 2)
	errs := make(chan error, 1)
	out <- agent.StreamEvent{TextDelta: "done"}
	out <- agent.StreamEvent{Finish: true}
	close(out)
	close(errs)
	return out, errs
}

func TestSessionRebindClearsFinishedSubagentClientsAndStaleEvents(t *testing.T) {
	manager := subagents.NewManager(subagents.Options{
		Profiles:      map[string]subagents.Profile{"worker": {Description: "worker"}},
		MaxConcurrent: 1,
		Factory: func(subagents.Profile, string) (subagents.WorkerDeps, error) {
			return subagents.WorkerDeps{Runtime: agent.Runtime{Provider: completedWorkerProvider{}}}, nil
		},
	})
	t.Cleanup(func() { _ = manager.Close() })
	worker, err := manager.Delegate("worker", "finished task", "")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-worker.DoneChan():
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not finish")
	}

	model := New(&sessions.Runtime{Subagents: manager})
	if cmd := model.attachSubagent(worker.ID, worker.Profile, worker.Task); cmd == nil {
		t.Fatal("nested client was not attached")
	}
	paneID := model.nestedPane[worker.ID]
	model.focus = paneID
	model.callPanes["old-call"] = paneID
	model.queued = []string{"old queued message"}

	store := sessions.NewStore(t.TempDir())
	meta, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	model.rebindRuntime(&sessions.Runtime{
		Store: store, Session: meta, Subagents: manager,
		Agent: agent.Runtime{Provider: completedWorkerProvider{}},
	})

	if len(model.nested) != 0 || len(model.nestedPane) != 0 || len(model.nestedEvents) != 0 || len(model.nestedIDs) != 0 {
		t.Fatalf("previous-session subagent state survived: nested=%d panes=%d events=%d ids=%d",
			len(model.nested), len(model.nestedPane), len(model.nestedEvents), len(model.nestedIDs))
	}
	if len(model.callPanes) != 0 || len(model.queued) != 0 {
		t.Fatalf("previous-session pane/queue state survived: calls=%v queued=%v", model.callPanes, model.queued)
	}
	if model.focus != ChatPaneID {
		t.Fatalf("focus = %q, want chat", model.focus)
	}
	if model.panes.Panes[paneID] != nil {
		t.Fatal("previous-session subagent pane survived rebinding")
	}

	// Neither the periodic sync nor a late spawn event may recreate it.
	if cmds := model.syncSubagents(); len(cmds) != 0 {
		t.Fatalf("sync reattached finished workers: %d command(s)", len(cmds))
	}
	model.handleSubagentEvent(subagents.Event{Type: subagents.EventSpawned, AgentID: worker.ID, Profile: worker.Profile, Task: worker.Task})
	if len(model.nested) != 0 || model.panes.Panes[paneID] != nil {
		t.Fatal("stale worker event recreated a previous-session pane")
	}
}
