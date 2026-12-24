package subagents

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
)

type task10HoldProvider struct {
	started chan struct{}
}

func (p task10HoldProvider) Stream(ctx context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out := make(chan agent.StreamEvent)
	errs := make(chan error, 1)
	go func() {
		defer close(out)
		defer close(errs)
		close(p.started)
		<-ctx.Done()
		errs <- ctx.Err()
	}()
	return out, errs
}

// TestDelegateToolStartsWorkerEmitsArtifactAndCancels covers the parent-facing
// delegate/message tools across the full worker lifecycle.
func TestDelegateToolStartsWorkerEmitsArtifactAndCancels(t *testing.T) {
	providerStarted := make(chan struct{})
	manager := newTestManager(t, func(Profile, string) (WorkerDeps, error) {
		return WorkerDeps{Runtime: agent.Runtime{Provider: task10HoldProvider{started: providerStarted}}}, nil
	}, map[string]Profile{"worker": {Description: "worker"}}, 1)

	tool := &DelegateTool{Manager: manager}
	var artifact agent.ToolEvent
	output, err := tool.ExecuteWithEvents(context.Background(), json.RawMessage(`{"agent":"worker","task":"inspect code"}`), func(event agent.ToolEvent) bool {
		artifact = event
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output, "status: running") || !strings.Contains(output, "agent_id:") {
		t.Fatalf("delegate output = %q", output)
	}
	if len(artifact.Data) == 0 {
		t.Fatal("delegate did not emit an artifact")
	}
	var payload struct {
		Kind    string `json:"kind"`
		AgentID string `json:"agent_id"`
		Profile string `json:"profile"`
		Task    string `json:"task"`
	}
	if err := json.Unmarshal(artifact.Data, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Kind != "subagent" || payload.AgentID == "" || payload.Profile != "worker" || payload.Task != "inspect code" {
		t.Fatalf("artifact payload = %+v", payload)
	}
	worker, ok := manager.Worker(payload.AgentID)
	if !ok || manager.Active() != 1 {
		t.Fatalf("worker lookup = %v active=%d", ok, manager.Active())
	}
	select {
	case <-providerStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("worker provider did not start")
	}

	message := &MessageTool{Manager: manager, Parent: true, Sender: "parent"}
	if response, err := message.Execute(context.Background(), json.RawMessage(`{"recipient":"`+payload.AgentID+`","message":"focus on tests"}`)); err != nil || !strings.Contains(response, "queued") {
		t.Fatalf("message response = %q, %v", response, err)
	}
	drained := worker.DrainMessages()
	if len(drained) != 1 || !strings.Contains(drained[0].Content, "focus on tests") {
		t.Fatalf("worker messages = %+v", drained)
	}

	worker.Cancel()
	select {
	case <-worker.DoneChan():
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled worker did not stop")
	}
	if manager.Active() != 0 {
		t.Fatalf("active workers after cancellation = %d", manager.Active())
	}
	if worker.Status() != StatusCancelled {
		t.Fatalf("worker status = %s", worker.Status())
	}
}
