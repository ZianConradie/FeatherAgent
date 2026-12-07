package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

type ToolCall struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type ToolSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

type Request struct {
	Model    string
	Effort   string
	Messages []Message
	Tools    []ToolSpec
}

type StreamEvent struct {
	TextDelta string
	ToolCall  *ToolCall
	Finish    bool
	Usage     *Usage
}

type Usage struct {
	InputTokens  int
	OutputTokens int
}

type Provider interface {
	Stream(context.Context, Request) (<-chan StreamEvent, <-chan error)
}

type Tool interface {
	Spec() ToolSpec
	Execute(context.Context, json.RawMessage) (string, error)
}

type EventType string

const (
	EventStarted         EventType = "agent.started"
	EventTextDelta       EventType = "agent.message.delta"
	EventToolCalls       EventType = "agent.tool_calls"
	EventToolStarted     EventType = "tool.started"
	EventToolOutput      EventType = "tool.output.delta"
	EventToolArtifact    EventType = "tool.artifact"
	EventToolCompleted   EventType = "tool.completed"
	EventToolFailed      EventType = "tool.failed"
	EventProcessComplete EventType = "process.completed"
	EventProcessFailed   EventType = "process.failed"
	EventCompleted       EventType = "agent.completed"
	EventCancelled       EventType = "agent.cancelled"
	EventFailed          EventType = "agent.failed"
	EventSteerAdded      EventType = "agent.steer_added"
	EventContextSnapshot EventType = "agent.context_snapshot"
	EventPermissionAsked EventType = "permission.requested"
	EventPermissionDone  EventType = "permission.resolved"
)

type Event struct {
	Type     EventType
	Text     string
	Call     *ToolCall
	Calls    []ToolCall
	ToolName string
	Output   string
	Stream   string
	Data     json.RawMessage
	Messages []Message
	Err      error
}

// PermissionRequest is the operation a tool is about to perform.
type PermissionRequest struct {
	ToolName  string
	Arguments json.RawMessage
}

// PermissionDecision is the runtime-authoritative answer for a request.
type PermissionDecision struct {
	Allowed bool
	Reason  string
}

// Authorizer checks permissions before a tool executes. Implementations may
// block on a human approval surface; a nil Authorizer leaves the tool
// unrestricted for controlled tests and the isolated demo runtime.
type Authorizer interface {
	Authorize(context.Context, PermissionRequest) (PermissionDecision, error)
}

type ToolEvent struct {
	Type   EventType
	Output string
	Stream string
	Data   json.RawMessage
}

type EventTool interface {
	ExecuteWithEvents(context.Context, json.RawMessage, func(ToolEvent) bool) (string, error)
}

type Result struct {
	Text string
	Err  error
}

type ControlType uint8

const (
	ControlSubmit ControlType = iota + 1
	ControlCancel
)

type Control struct {
	Type  ControlType
	Input string
}

type Runtime struct {
	Provider     Provider
	Registry     *Registry
	Authorizer   Authorizer
	Model        string
	Effort       string
	SystemPrompt string
	History      []Message
	Close        func() error
}

type Registry struct{ tools map[string]Tool }

func NewRegistry(tools ...Tool) (*Registry, error) {
	r := &Registry{tools: make(map[string]Tool, len(tools))}
	for _, tool := range tools {
		if tool == nil {
			return nil, errors.New("tool cannot be nil")
		}
		spec := tool.Spec()
		if spec.Name == "" || !json.Valid(spec.Parameters) {
			return nil, errors.New("tool requires a name and valid JSON schema")
		}
		if _, exists := r.tools[spec.Name]; exists {
			return nil, fmt.Errorf("duplicate tool %q", spec.Name)
		}
		r.tools[spec.Name] = tool
	}
	return r, nil
}

func (r *Registry) Get(name string) (Tool, bool) {
	t, ok := r.tools[name]
	return t, ok
}

func (r *Registry) Specs() []ToolSpec {
	out := make([]ToolSpec, 0, len(r.tools))
	for _, tool := range r.tools {
		out = append(out, tool.Spec())
	}
	return out
}
