package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"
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
	Model           string
	Effort          string
	Messages        []Message
	Tools           []ToolSpec
	MaxOutputTokens int
}

type StreamEvent struct {
	TextDelta string
	ToolCall  *ToolCall
	Finish    bool
	Usage     *Usage
}

type Usage struct {
	InputTokens     int
	OutputTokens    int
	CachedTokens    int
	ReasoningTokens int
	CachedKnown     bool
	ReasoningKnown  bool
	Reported        bool
}

// TotalTokens never adds cached or reasoning tokens: providers already include
// them in prompt and completion totals.
func (u Usage) TotalTokens() int { return u.InputTokens + u.OutputTokens }

type Provider interface {
	Stream(context.Context, Request) (<-chan StreamEvent, <-chan error)
}

type Tool interface {
	Spec() ToolSpec
	Execute(context.Context, json.RawMessage) (string, error)
}

type EventType string

const (
	EventStarted          EventType = "agent.started"
	EventTextDelta        EventType = "agent.message.delta"
	EventToolCalls        EventType = "agent.tool_calls"
	EventToolStarted      EventType = "tool.started"
	EventToolOutput       EventType = "tool.output.delta"
	EventToolArtifact     EventType = "tool.artifact"
	EventToolCompleted    EventType = "tool.completed"
	EventToolFailed       EventType = "tool.failed"
	EventProcessComplete  EventType = "process.completed"
	EventProcessFailed    EventType = "process.failed"
	EventCompleted        EventType = "agent.completed"
	EventCancelled        EventType = "agent.cancelled"
	EventFailed           EventType = "agent.failed"
	EventSteerAdded       EventType = "agent.steer_added"
	EventContextSnapshot  EventType = "agent.context_snapshot"
	EventContextCompacted EventType = "context.compacted"
	EventUsage            EventType = "usage.updated"
	EventRetry            EventType = "agent.retry"
	EventRecovery         EventType = "agent.recovery"
	EventBudgetPaused     EventType = "budget.paused"
	EventTodoUpdated      EventType = "todo.updated"
	EventClarification    EventType = "clarification.requested"
	EventAgentMessage     EventType = "agent.message"
	EventPermissionAsked  EventType = "permission.requested"
	EventPermissionDone   EventType = "permission.resolved"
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
	Usage    *Usage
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

// Mailbox supplies messages from other agents at a safe model-round boundary.
// Implementations must return each queued message once.
type Mailbox interface {
	DrainMessages() []Message
}

// TokenCounter estimates request size for context management and fallback
// usage. Counts from this interface are always estimates.
type TokenCounter interface {
	CountRequest(system string, messages []Message, tools []ToolSpec) int
}

// RTKSavings records token-count-based compression savings for one command.
type RTKSavings struct {
	SavedTokens      int
	OriginalTokens   int
	CompressedTokens int
}

// UsageSink receives tool-level accounting that providers cannot report.
type UsageSink interface {
	RecordRTK(RTKSavings)
}

// CompactionRequest asks a compactor to summarize older context while keeping
// recent messages and valid tool pairings intact.
type CompactionRequest struct {
	SystemPrompt    string
	Messages        []Message
	Tools           []ToolSpec
	KeepRecent      int
	MaxOutputTokens int
}

// CompactionResult is a complete replacement context, not a mutation of the
// original history.
type CompactionResult struct {
	Summary string
	Context []Message
	Removed int
}

// Compactor produces a bounded replacement context. Callers must discard the
// original only after a successful non-empty result.
type Compactor interface {
	Compact(context.Context, CompactionRequest) (CompactionResult, error)
}

// BudgetInfo is presented when a configured session budget is exceeded.
type BudgetInfo struct {
	TotalTokens int64
	CostUSD     float64
	CostKnown   bool
	MaxTokens   int64
	MaxCostUSD  float64
}

// BudgetGate pauses and asks the user before a turn continues beyond budget.
type BudgetGate interface {
	BeginTurn()
	Check(context.Context) error
}

// RetryableError lets providers communicate transient failures and optional
// retry guidance. Runtime retries honor RetryAfter when it is set.
type RetryableError struct {
	Err        error
	RetryAfter time.Duration
}

func (e *RetryableError) Error() string { return e.Err.Error() }
func (e *RetryableError) Unwrap() error { return e.Err }

type Runtime struct {
	Provider          Provider
	SideProvider      Provider
	Registry          *Registry
	Authorizer        Authorizer
	Model             string
	Effort            string
	SystemPrompt      string
	History           []Message
	ContextWindow     int
	MaxOutputTokens   int
	CompactAt         float64
	KeepRecent        int
	Tokens            TokenCounter
	Compactor         Compactor
	Usage             UsageSink
	Budget            BudgetGate
	Mailbox           Mailbox
	InvalidateContext func()
	RetryBase         time.Duration
	Close             func() error
}

type Registry struct{ tools map[string]Tool }

func NewRegistry(tools ...Tool) (*Registry, error) {
	r := &Registry{tools: make(map[string]Tool, len(tools))}
	for _, tool := range tools {
		if err := r.Register(tool); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// Register adds one tool, rejecting duplicates and malformed specs.
func (r *Registry) Register(tool Tool) error {
	if tool == nil {
		return errors.New("tool cannot be nil")
	}
	spec := tool.Spec()
	if spec.Name == "" || !json.Valid(spec.Parameters) {
		return errors.New("tool requires a name and valid JSON schema")
	}
	if r.tools == nil {
		r.tools = make(map[string]Tool)
	}
	if _, exists := r.tools[spec.Name]; exists {
		return fmt.Errorf("duplicate tool %q", spec.Name)
	}
	r.tools[spec.Name] = tool
	return nil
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
	// Map iteration is random; stable schema order preserves cacheable prompt
	// prefixes across model rounds and turns.
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
