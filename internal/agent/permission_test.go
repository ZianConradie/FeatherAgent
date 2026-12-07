package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

type denyingAuthorizer struct {
	asked int
}

func (a *denyingAuthorizer) Authorize(context.Context, PermissionRequest) (PermissionDecision, error) {
	a.asked++
	return PermissionDecision{Allowed: false, Reason: "blocked by test"}, nil
}

type recordingTool struct {
	name     string
	executed bool
}

func (t *recordingTool) Spec() ToolSpec {
	return ToolSpec{Name: t.name, Parameters: json.RawMessage(`{"type":"object"}`)}
}

func (t *recordingTool) Execute(context.Context, json.RawMessage) (string, error) {
	t.executed = true
	return "should not run", nil
}

func TestRuntimeDeniedToolIsNotExecuted(t *testing.T) {
	call := &ToolCall{ID: "denied-1", Name: "write_file", Arguments: json.RawMessage(`{"path":"a","content":"b"}`)}
	provider := &scriptedProvider{steps: [][]StreamEvent{
		{{ToolCall: call}, {Finish: true}},
		{{TextDelta: "recovered"}, {Finish: true}},
	}}
	tool := &recordingTool{name: "write_file"}
	registry, err := NewRegistry(tool)
	if err != nil {
		t.Fatal(err)
	}
	authorizer := &denyingAuthorizer{}
	r := Runtime{Provider: provider, Registry: registry, Authorizer: authorizer}

	events, result := r.Run(context.Background(), "write it")
	asked, resolved := false, false
	for event := range events {
		switch event.Type {
		case EventPermissionAsked:
			asked = true
		case EventPermissionDone:
			resolved = true
			if !strings.Contains(string(event.Data), `"allowed":false`) {
				t.Fatalf("permission event data = %s", event.Data)
			}
		}
	}
	got := <-result
	if got.Err != nil || got.Text != "recovered" {
		t.Fatalf("result = %+v", got)
	}
	if tool.executed {
		t.Fatal("denied tool was executed")
	}
	if authorizer.asked != 1 || !asked || !resolved {
		t.Fatalf("permission events: asked=%v resolved=%v authorizer=%d", asked, resolved, authorizer.asked)
	}
	provider.mu.Lock()
	defer provider.mu.Unlock()
	messages := provider.requests[1].Messages
	found := false
	for _, message := range messages {
		if message.ToolCallID == "denied-1" {
			found = true
			if !strings.Contains(message.Content, "permission denied") {
				t.Fatalf("tool result = %q", message.Content)
			}
		}
	}
	if !found {
		t.Fatalf("denied tool result missing from recovery request: %+v", messages)
	}
}
