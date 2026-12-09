package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
)

func TestTodoReplaceMergePersistAndRecover(t *testing.T) {
	root := t.TempDir()
	tool, err := NewTodoTool(root)
	if err != nil {
		t.Fatal(err)
	}
	var states []TodoState
	emit := func(event agent.ToolEvent) bool {
		if event.Type != agent.EventTodoUpdated {
			t.Fatalf("unexpected event %s", event.Type)
		}
		var state TodoState
		if err := json.Unmarshal(event.Data, &state); err != nil {
			t.Fatal(err)
		}
		states = append(states, state)
		return true
	}
	output, err := tool.ExecuteWithEvents(context.Background(), json.RawMessage(`{"todos":[{"id":"a","content":"First task","status":"pending"},{"id":"b","content":"Second task","status":"in_progress"}]}`), emit)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output, "completed: 0/2") || !strings.Contains(output, "[pending] a First task") {
		t.Fatalf("replace output = %q", output)
	}
	if len(states) != 1 || states[0].Revision != 1 || len(states[0].Items) != 2 {
		t.Fatalf("replace event = %+v", states)
	}
	if _, err := tool.ExecuteWithEvents(context.Background(), json.RawMessage(`{"merge":true,"todos":[{"id":"a","status":"completed"},{"id":"b","content":"Updated","status":"completed"},{"id":"c","content":"Third","status":"pending"}]}`), emit); err != nil {
		t.Fatal(err)
	}
	if got := states[len(states)-1]; got.Revision != 2 || len(got.Items) != 3 || got.Items[0].Status != TodoCompleted || got.Items[1].Content != "Updated" || got.Items[2].ID != "c" {
		t.Fatalf("merged state = %+v", got)
	}

	path := filepath.Join(root, ".featheragent", "todos.json")
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	reloaded, err := NewTodoTool(root)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := reloaded.Snapshot()
	if snapshot.Revision != 2 || len(snapshot.Items) != 3 {
		t.Fatalf("recovered state = %+v", snapshot)
	}
	readOutput, err := reloaded.Execute(context.Background(), json.RawMessage(`{}`))
	if err != nil || !strings.Contains(readOutput, "revision: 2") {
		t.Fatalf("read output = %q, %v", readOutput, err)
	}
}

func TestTodoSessionsInSameDirectoryAreIsolatedAndRestored(t *testing.T) {
	root := t.TempDir()
	one, err := NewTodoToolFor(root, "session-one")
	if err != nil {
		t.Fatal(err)
	}
	two, err := NewTodoToolFor(root, "session-two")
	if err != nil {
		t.Fatal(err)
	}
	if one.Path == two.Path {
		t.Fatalf("session todo paths are shared: %s", one.Path)
	}
	if one.Path == filepath.Join(root, ".featheragent", "todos.json") {
		t.Fatalf("session todo fell back to the shared legacy file: %s", one.Path)
	}
	if _, err := one.Execute(context.Background(), json.RawMessage(`{"todos":[{"id":"a","content":"only one","status":"in_progress"}]}`)); err != nil {
		t.Fatal(err)
	}
	if got := two.Snapshot(); len(got.Items) != 0 {
		t.Fatalf("second session saw first session's todo: %+v", got)
	}
	reloaded, err := NewTodoToolFor(root, "session-one")
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Snapshot(); len(got.Items) != 1 || got.Items[0].Content != "only one" {
		t.Fatalf("session todo was not restored: %+v", got)
	}
	if got, err := two.Execute(context.Background(), json.RawMessage(`{}`)); err != nil || !strings.Contains(got, "completed: 0/0") {
		t.Fatalf("second session todo changed: %q, %v", got, err)
	}
}

func TestTodoBindSessionRecoversSessionRecordFallback(t *testing.T) {
	root := t.TempDir()
	persisted, err := json.Marshal(TodoState{Revision: 4, Items: []TodoItem{
		{ID: "old", Content: "recovered task", Status: TodoPending},
	}})
	if err != nil {
		t.Fatal(err)
	}
	tool, err := NewTodoToolFor(root, "legacy-session")
	if err != nil {
		t.Fatal(err)
	}
	if err := tool.BindSession(root, "legacy-session", persisted); err != nil {
		t.Fatal(err)
	}
	if got := tool.Snapshot(); got.Revision != 4 || len(got.Items) != 1 || got.Items[0].Content != "recovered task" {
		t.Fatalf("record fallback state = %+v", got)
	}
	reloaded, err := NewTodoToolFor(root, "legacy-session")
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Snapshot(); got.Revision != 4 || len(got.Items) != 1 {
		t.Fatalf("record fallback was not persisted: %+v", got)
	}
	// An older record must never overwrite the owner file.
	older, err := json.Marshal(TodoState{Revision: 2, Items: []TodoItem{{ID: "stale", Content: "stale", Status: TodoPending}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := reloaded.BindSession(root, "legacy-session", older); err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Snapshot(); got.Revision != 4 || got.Items[0].Content != "recovered task" {
		t.Fatalf("older record overwrote owner state: %+v", got)
	}
}

func TestTodoValidationAndMalformedRecovery(t *testing.T) {
	root := t.TempDir()
	tool, err := NewTodoTool(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		`{"todos":[{"id":"bad id","content":"x","status":"pending"}]}`,
		`{"todos":[{"id":"a","content":"","status":"pending"}]}`,
		`{"todos":[{"id":"a","content":"x","status":"unknown"}]}`,
		`{"todos":[{"id":"a","content":"x","status":"pending"},{"id":"a","content":"y","status":"pending"}]}`,
		`{"merge":true,"todos":[{"id":"missing","content":"","status":"pending"}]}`,
	} {
		if _, err := tool.Execute(context.Background(), json.RawMessage(raw)); err == nil {
			t.Fatalf("invalid todo state accepted: %s", raw)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := tool.Execute(ctx, json.RawMessage(`{}`)); err == nil {
		t.Fatal("cancelled todo read succeeded")
	}

	path := filepath.Join(root, ".featheragent", "todos.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewTodoTool(root); err == nil {
		t.Fatal("malformed todo state was silently ignored")
	}
}
