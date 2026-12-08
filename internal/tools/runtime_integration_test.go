package tools

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/skills"
)

type todoScriptProvider struct{}

func (todoScriptProvider) Stream(_ context.Context, request agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	events := make(chan agent.StreamEvent, 2)
	errs := make(chan error)
	if last := request.Messages[len(request.Messages)-1]; last.Role == "tool" {
		events <- agent.StreamEvent{TextDelta: "done"}
		events <- agent.StreamEvent{Finish: true}
	} else {
		call := agent.ToolCall{ID: "todo-1", Name: "todo", Arguments: json.RawMessage(`{"todos":[{"id":"a","content":"integration task","status":"in_progress"}]}`)}
		events <- agent.StreamEvent{ToolCall: &call}
		events <- agent.StreamEvent{Finish: true}
	}
	close(events)
	close(errs)
	return events, errs
}

func TestRegisteredToolsRunInsideTheAgentLoop(t *testing.T) {
	root := t.TempDir()
	fs, err := NewFileSystem(root)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := skills.NewManager(root)
	if err != nil {
		t.Fatal(err)
	}
	registry, err := agent.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if err := RegisterMilestone7(registry, Milestone7Tools{FS: fs, WorkDir: root, Skills: manager}); err != nil {
		t.Fatal(err)
	}
	runtime := agent.Runtime{Provider: todoScriptProvider{}, Registry: registry}
	events, results := runtime.Run(context.Background(), "track this task")
	var started, completed, todoUpdated bool
	for event := range events {
		switch event.Type {
		case agent.EventToolStarted:
			started = event.ToolName == "todo" && event.Call != nil && event.Call.ID == "todo-1"
		case agent.EventTodoUpdated:
			var state TodoState
			if err := json.Unmarshal(event.Data, &state); err != nil {
				t.Fatal(err)
			}
			todoUpdated = state.Revision == 1 && len(state.Items) == 1 && state.Items[0].Status == TodoInProgress
		case agent.EventToolCompleted:
			completed = event.ToolName == "todo" && event.Output != ""
		}
	}
	if result := <-results; result.Err != nil {
		t.Fatal(result.Err)
	}
	if !started || !todoUpdated || !completed {
		t.Fatalf("started=%v todoUpdated=%v completed=%v", started, todoUpdated, completed)
	}
	reloaded, err := NewTodoTool(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Snapshot(); got.Revision != 1 || len(got.Items) != 1 {
		t.Fatalf("todo state after runtime = %+v", got)
	}
}
