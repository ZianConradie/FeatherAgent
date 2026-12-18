package tui

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/interaction"
	"github.com/featheragent/featheragent/internal/permissions"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/subagents"
)

type blockingProvider struct{}

func (blockingProvider) Stream(ctx context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out := make(chan agent.StreamEvent)
	errs := make(chan error)
	go func() {
		defer close(out)
		defer close(errs)
		<-ctx.Done()
		errs <- ctx.Err()
	}()
	return out, errs
}

func nestedTestModel(t *testing.T) (*Model, *subagents.Manager, *subagents.Worker) {
	t.Helper()
	return nestedTestModelWithDeps(t, subagents.WorkerDeps{Runtime: agent.Runtime{Provider: blockingProvider{}}})
}

func nestedTestModelWithDeps(t *testing.T, deps subagents.WorkerDeps) (*Model, *subagents.Manager, *subagents.Worker) {
	t.Helper()
	manager := subagents.NewManager(subagents.Options{
		Profiles:      map[string]subagents.Profile{"worker": {Description: "worker"}},
		MaxConcurrent: 2,
		Factory: func(profile subagents.Profile, id string) (subagents.WorkerDeps, error) {
			return deps, nil
		},
	})
	t.Cleanup(func() { _ = manager.Close() })
	worker, err := manager.Delegate("worker", "nested task", "")
	if err != nil {
		t.Fatal(err)
	}
	model := New(&sessions.Runtime{Subagents: manager})
	if cmd := model.attachSubagent(worker.ID, worker.Profile, worker.Task); cmd == nil {
		t.Fatal("nested client was not attached")
	}
	return model, manager, worker
}

func TestNestedClientRoutingFocusResizeAndPaneLimit(t *testing.T) {
	model, _, worker := nestedTestModel(t)
	child := model.nested[worker.ID]
	if child == nil {
		t.Fatal("missing nested client")
	}
	paneID := model.nestedPane[worker.ID]
	if model.panes.Panes[paneID] == nil || model.panes.Panes[paneID].Kind != "subagent" {
		t.Fatal("missing subagent pane")
	}
	model.focus = paneID
	model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")})
	if child.input.Value() != "" {
		t.Fatalf("focused subagent pane accepted direct input: %q", child.input.Value())
	}
	if model.input.Value() != "" {
		t.Fatal("parent input received nested keystroke")
	}
	if !strings.Contains(model.status, "observation only") {
		t.Fatalf("focused subagent status = %q", model.status)
	}
	model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if child.input.Value() != "" || model.input.Value() != "" {
		t.Fatal("focused subagent pane accepted direct prompt submission")
	}
	model.Update(nestedEventMsg{id: worker.ID, event: agent.Event{Type: agent.EventTextDelta, Text: "nested output"}})
	if !strings.Contains(ansi.Strip(renderChatPane(child.panes.Panes[ChatPaneID], 80)), "nested output") {
		t.Fatal("worker event was not routed to the nested client")
	}

	model.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	rect, ok := model.panes.Tree.Find(paneID, model.panes.Width, model.panes.Height)
	if !ok || child.width != rect.Width || child.height != rect.Height {
		t.Fatalf("nested client did not resize: child=%dx%d rect=%+v", child.width, child.height, rect)
	}

	for i := 0; i < 12; i++ {
		child.handleEvent(agent.Event{
			Type: agent.EventToolStarted, ToolName: "terminal",
			Call: &agent.ToolCall{ID: "call-" + string(rune('a'+i)), Name: "terminal"},
		})
	}
	if len(child.panes.Panes) > DefaultMaxPanes {
		t.Fatalf("nested client exceeded pane limit: %d", len(child.panes.Panes))
	}
}

func TestNestedPermissionRequestRoutesToChildClient(t *testing.T) {
	root := permissions.New(permissions.ModeManual)
	childPermissions := root.Fork()
	childPermissions.SetPrompter(childPermissions.Broker())
	model, _, worker := nestedTestModelWithDeps(t, subagents.WorkerDeps{
		Runtime: agent.Runtime{Provider: blockingProvider{}}, Permissions: childPermissions,
	})
	child := model.nested[worker.ID]
	if child == nil || child.permissions == nil {
		t.Fatal("nested client has no permission manager")
	}
	waiter := model.waitNestedApproval(worker.ID)
	if waiter == nil {
		t.Fatal("nested approval waiter was not started")
	}
	messages := make(chan tea.Msg, 1)
	go func() { messages <- waiter() }()
	decisions := make(chan agent.PermissionDecision, 1)
	errors := make(chan error, 1)
	go func() {
		decision, err := child.permissions.Authorize(context.Background(), agent.PermissionRequest{
			ToolName: "write_file", Arguments: json.RawMessage(`{"path":"a","content":"b"}`),
		})
		decisions <- decision
		errors <- err
	}()
	select {
	case msg := <-messages:
		model.Update(msg)
	case <-time.After(2 * time.Second):
		t.Fatal("nested approval request was not routed")
	}
	if child.approval == nil {
		t.Fatal("nested client did not receive the approval")
	}
	model.focus = model.nestedPane[worker.ID]
	model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	select {
	case decision := <-decisions:
		if err := <-errors; err != nil || !decision.Allowed {
			t.Fatalf("nested approval decision = %+v err=%v", decision, err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("nested approval response did not reach the child")
	}
}

func TestNestedClarificationRoutesToChildClient(t *testing.T) {
	clarifications := interaction.NewBroker()
	model, _, worker := nestedTestModelWithDeps(t, subagents.WorkerDeps{
		Runtime: agent.Runtime{Provider: blockingProvider{}}, Clarifications: clarifications,
	})
	child := model.nested[worker.ID]
	if child == nil || child.clarifications == nil {
		t.Fatal("nested client has no clarification broker")
	}
	waiter := model.waitNestedClarification(worker.ID)
	if waiter == nil {
		t.Fatal("nested clarification waiter was not started")
	}
	messages := make(chan tea.Msg, 1)
	go func() { messages <- waiter() }()
	answers := make(chan []string, 1)
	errors := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	go func() {
		answer, err := clarifications.Ask(ctx, []interaction.Question{{Question: "Proceed?"}})
		answers <- answer
		errors <- err
	}()
	select {
	case msg := <-messages:
		model.Update(msg)
	case <-time.After(2 * time.Second):
		t.Fatal("nested clarification request was not routed")
	}
	if child.clarification == nil {
		t.Fatal("nested client did not receive the clarification")
	}
	model.focus = model.nestedPane[worker.ID]
	model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("yes")})
	model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	select {
	case answer := <-answers:
		if err := <-errors; err != nil || len(answer) != 1 || answer[0] != "yes" {
			t.Fatalf("nested clarification answer = %v err=%v", answer, err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("nested clarification answer did not reach the child")
	}
}

func TestNestedSubagentRejectsDirectMessageSteerAndCancel(t *testing.T) {
	model, manager, worker := nestedTestModel(t)
	child := model.nested[worker.ID]
	model.focus = model.nestedPane[worker.ID]
	if cmd := child.startTurn("direct prompt"); cmd != nil {
		t.Fatal("nested subagent started a user-controlled turn")
	}
	if cmd := child.handleInput("/steer direct guidance"); cmd != nil {
		t.Fatal("nested subagent accepted direct steering")
	}
	if cmd := child.handleInput("/cancel"); cmd != nil {
		t.Fatal("nested subagent accepted direct cancellation")
	}
	if !strings.Contains(child.status, "observation only") {
		t.Fatalf("nested subagent status = %q", child.status)
	}
	if manager.Active() != 1 || worker.Done() {
		t.Fatalf("direct nested control altered worker: active=%d done=%v", manager.Active(), worker.Done())
	}
	model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("hello")})
	model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if child.input.Value() != "" || model.input.Value() != "" {
		t.Fatal("focused nested key input reached a composer")
	}
	if manager.Active() != 1 || worker.Done() {
		t.Fatal("focused nested input cancelled or finished the worker")
	}
}

func TestParentCancelStopsActiveSubagents(t *testing.T) {
	model, _, worker := nestedTestModel(t)
	model.handleInput("/cancel")
	select {
	case <-worker.DoneChan():
	case <-time.After(2 * time.Second):
		t.Fatal("parent cancellation did not stop the subagent")
	}
}

func TestCompletedSubagentPaneBecomesExpirable(t *testing.T) {
	model, _, worker := nestedTestModel(t)
	paneID := model.nestedPane[worker.ID]
	model.handleSubagentEvent(subagents.Event{Type: subagents.EventCompleted, AgentID: worker.ID})
	pane := model.panes.Panes[paneID]
	if pane == nil || pane.Status != PaneCompleted {
		t.Fatal("completion did not finish the subagent pane")
	}
	if !pane.VisibleAt.IsZero() {
		pane.VisibleAt = time.Now().Add(-2 * model.panes.Timeout)
	}
	model.panes.Expire(time.Now())
	model.cleanupNested()
	if model.nested[worker.ID] != nil {
		t.Fatal("nested client survived pane expiry")
	}
}
