package subagents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/featheragent/featheragent/internal/agent"
)

// DelegateTool is registered only on the parent registry. Worker registries
// deliberately omit it, preventing recursive delegation.
type DelegateTool struct{ Manager *Manager }

func (t *DelegateTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{Name: "delegate", Description: "Start an asynchronous subagent by profile and task; returns an agent id and reports completion automatically.", Parameters: json.RawMessage(`{"type":"object","properties":{"agent":{"type":"string","description":"subagent profile name"},"task":{"type":"string"},"context":{"type":"string"}},"required":["agent","task"]}`)}
}

func (t *DelegateTool) Execute(ctx context.Context, raw json.RawMessage) (string, error) {
	return t.ExecuteWithEvents(ctx, raw, nil)
}

func (t *DelegateTool) ExecuteWithEvents(ctx context.Context, raw json.RawMessage, emit func(agent.ToolEvent) bool) (string, error) {
	if t == nil || t.Manager == nil {
		return "", errors.New("subagent manager is unavailable")
	}
	var input struct {
		Agent   string `json:"agent"`
		Task    string `json:"task"`
		Context string `json:"context"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if input.Context == "" {
		assignments := t.Manager.ActiveAssignments()
		if len(assignments) > 0 {
			input.Context = "Other active assignments (coordinate ownership; do not duplicate unless independent review is intended):\n" + strings.Join(assignments, "\n")
		}
	}
	worker, err := t.Manager.Delegate(input.Agent, input.Task, input.Context)
	if err != nil {
		return "", err
	}
	if emit != nil {
		payload, _ := json.Marshal(map[string]any{
			"kind": "subagent", "agent_id": worker.ID, "profile": worker.Profile, "task": worker.Task,
		})
		if !emit(agent.ToolEvent{Type: agent.EventToolArtifact, Data: payload}) {
			worker.Cancel()
			return "", ctx.Err()
		}
	}
	return fmt.Sprintf("agent_id: %s\nprofile: %s\nstatus: running\nmessage: use message_agent to send guidance; the completion report arrives automatically", worker.ID, worker.Profile), nil
}

// MessageTool is registered once per agent. Parent instances can address any
// active child; child instances can address only "parent".
type MessageTool struct {
	Manager *Manager
	Sender  string
	Parent  bool
}

func (t *MessageTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{Name: "message_agent", Description: "Queue a message for the parent or an active child; delivered at its next model round.", Parameters: json.RawMessage(`{"type":"object","properties":{"recipient":{"type":"string"},"message":{"type":"string"}},"required":["recipient","message"]}`)}
}

func (t *MessageTool) Execute(_ context.Context, raw json.RawMessage) (string, error) {
	if t == nil || t.Manager == nil {
		return "", errors.New("subagent manager is unavailable")
	}
	var input struct {
		Recipient string `json:"recipient"`
		Message   string `json:"message"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return "", err
	}
	recipient := strings.TrimSpace(input.Recipient)
	if strings.EqualFold(recipient, "parent") {
		recipient = "parent"
	}
	if !t.Parent && recipient != "parent" {
		return "", errors.New("subagents may only message parent")
	}
	if t.Parent && strings.EqualFold(recipient, "parent") {
		return "", errors.New("parent must address an active subagent id")
	}
	if err := t.Manager.Send(t.Sender, recipient, input.Message); err != nil {
		return "", err
	}
	return "message queued for " + recipient, nil
}
