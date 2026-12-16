package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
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
	Activity         string
	ToolName         string
	ByteCount        int64
	TextDelta        string
	ReasoningDelta   string
	ReasoningSummary string
	ToolCall         *ToolCall
	Finish           bool
	Usage            *Usage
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

// RequestAssembler builds the provider request for one model round. It must
// preserve every existing request field and provider setting; the Context
// Engine uses it only to add session-scoped request context such as the recall
// tool schema. A nil assembler means the request is sent unchanged.
type RequestAssembler interface {
	AssembleRequest(context.Context, Request) (Request, error)
}

type Tool interface {
	Spec() ToolSpec
	Execute(context.Context, json.RawMessage) (string, error)
}

type EventType string

const (
	EventStarted              EventType = "agent.started"
	EventProviderActivity     EventType = "agent.provider_activity"
	EventTextDelta            EventType = "agent.message.delta"
	EventReasoningDelta       EventType = "agent.reasoning.delta"
	EventReasoningSummary     EventType = "agent.reasoning.summary"
	EventReasoningDone        EventType = "agent.reasoning.done"
	EventReasoningBlockDone   EventType = "agent.reasoning.block_done"
	EventToolCalls            EventType = "agent.tool_calls"
	EventToolStarted          EventType = "tool.started"
	EventToolOutput           EventType = "tool.output.delta"
	EventProcessExitOutput    EventType = "process.exit_output"
	EventToolArtifact         EventType = "tool.artifact"
	EventToolCompleted        EventType = "tool.completed"
	EventToolFailed           EventType = "tool.failed"
	EventProcessComplete      EventType = "process.completed"
	EventProcessFailed        EventType = "process.failed"
	EventCompleted            EventType = "agent.completed"
	EventCancelled            EventType = "agent.cancelled"
	EventFailed               EventType = "agent.failed"
	EventSteerAdded           EventType = "agent.steer_added"
	EventContextSnapshot      EventType = "agent.context_snapshot"
	EventContextCompacted     EventType = "context.compacted"
	EventUsage                EventType = "usage.updated"
	EventRetry                EventType = "agent.retry"
	EventResponseReset        EventType = "agent.response_reset"
	EventRecovery             EventType = "agent.recovery"
	EventBudgetPaused         EventType = "budget.paused"
	EventTodoUpdated          EventType = "todo.updated"
	EventClarification        EventType = "clarification.requested"
	EventInteractionRequested EventType = "interaction.requested"
	EventInteractionResolved  EventType = "interaction.resolved"
	EventConfigChanged        EventType = "config.changed"
	EventSubagent             EventType = "subagent.event"
	EventAgentMessage         EventType = "agent.message"
	EventPermissionAsked      EventType = "permission.requested"
	EventPermissionDone       EventType = "permission.resolved"
)

type ContextUsage struct {
	UsedTokens   int `json:"used_tokens"`
	WindowTokens int `json:"window_tokens"`
}

type Event struct {
	ContextUsage *ContextUsage `json:",omitempty"`
	Type         EventType
	// ModelOutput is the optimized representation appended to model context
	// for this tool result. Output remains the unchanged human-facing result.
	ModelOutput string `json:"-"`
	// ArchiveOutput is the original captured output preserved in the session
	// archive before any model-facing reduction. It is never sent to clients.
	ArchiveOutput string `json:"-"`
	// ArchiveMetadata carries structured archive metadata from the result
	// pipeline. It is never sent to clients.
	ArchiveMetadata json.RawMessage `json:"-"`
	// ArchiveRecordID is set when the result pipeline already archived the
	// original result; session persistence must not archive it a second time.
	ArchiveRecordID   string `json:"-"`
	Text              string
	Duration          time.Duration
	ReasoningDuration time.Duration
	Call              *ToolCall
	Calls             []ToolCall
	ToolName          string
	Activity          string
	ByteCount         int64
	Output            string
	Stream            string
	Data              json.RawMessage
	Messages          []Message
	Usage             *Usage
	UsageRecord       *UsageRecord
	Err               error
}

type UsageRecord struct {
	Category        string   `json:"category"`
	Model           string   `json:"model,omitempty"`
	InputTokens     int      `json:"input_tokens"`
	OutputTokens    int      `json:"output_tokens"`
	CachedTokens    int      `json:"cached_tokens"`
	ReasoningTokens int      `json:"reasoning_tokens"`
	CostUSD         *float64 `json:"cost_usd,omitempty"`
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
	Type     EventType
	Output   string
	Stream   string
	Data     json.RawMessage
	ExitCode *int
	// OriginalOutput optionally carries the unreduced captured content a tool
	// wants preserved in the archive without transmitting it to UI clients.
	OriginalOutput string `json:"-"`
}

// ToolResultRequest describes one completed tool result entering the
// model-facing result pipeline. RawOutput is the tool's unchanged result;
// Failed results also carry Err.
type ToolResultRequest struct {
	CallID         string
	ToolName       string
	Arguments      json.RawMessage
	RawOutput      string
	Error          string
	Failed         bool
	Cancelled      bool
	ContextWindow  int
	TokensUsed     int
	ArtifactData   json.RawMessage
	ProcessData    json.RawMessage
	OriginalOutput string
}

// ToolResultResult is the deterministic model-facing representation produced
// by a result pipeline plus the original content to preserve in the archive.
type ToolResultResult struct {
	ModelOutput     string
	ArchiveOutput   string
	ArchiveMetadata json.RawMessage
	ArchiveRecordID string
}

// ToolResultProcessor transforms newly generated tool results before they are
// appended to model context. The Context Engine implements this interface; a
// runtime without one preserves the tool's raw result unchanged.
type ToolResultProcessor interface {
	ProcessToolResult(context.Context, ToolResultRequest) (ToolResultResult, error)
}

type EventTool interface {
	ExecuteWithEvents(context.Context, json.RawMessage, func(ToolEvent) bool) (string, error)
}

// StatefulTool is implemented by tools whose identical arguments can observe
// changing external state, such as the contents of a file about to be read.
// Repeated-call protection keys such calls on their identity instead of their
// arguments alone, so a legitimate reread after the state changed is never
// mistaken for a loop while repeated calls over unchanged state still are.
type StatefulTool interface {
	CallIdentity(json.RawMessage) string
}

// ProgressTool identifies bounded state changes caused by a successful call.
// Runtime uses these keys only to distinguish later calls that reference them.
type ProgressTool interface {
	ProgressKeys(json.RawMessage) []string
}

// ProgressObserver identifies state relevant to a call without reading it.
type ProgressObserver interface {
	ObserveProgressKeys(json.RawMessage) []string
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
	// OnTurnEnd removes tools registered dynamically during the turn.
	OnTurnEnd func()
	// MCP holds an optional integration manager for interface overlays.
	MCP any
	// Archive holds the session archive for recall tool persistence.
	Archive interface {
		IsDisabled() bool
		SetDisabled(bool)
		Load() error
	}
	// Assembler, when set, assembles every provider request. Production
	// runtimes inject the session Context Engine here.
	Assembler RequestAssembler
}

type dynamicEntry struct {
	tool    Tool
	cleanup func() error
	cleaned bool
}

type Registry struct {
	mu      sync.RWMutex
	tools   map[string]Tool
	dynamic map[string]dynamicEntry
}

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
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.tools == nil {
		r.tools = make(map[string]Tool)
	}
	if _, exists := r.tools[spec.Name]; exists {
		return fmt.Errorf("duplicate tool %q", spec.Name)
	}
	r.tools[spec.Name] = tool
	return nil
}

// RegisterDynamic adds a group of tools and one cleanup callback. All specs
// are validated before any tool is registered, so a collision leaves the
// registry unchanged.
func (r *Registry) RegisterDynamic(tools []Tool, cleanup func() error) error {
	if len(tools) == 0 {
		return errors.New("dynamic tool group is empty")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.tools == nil {
		r.tools = make(map[string]Tool)
	}
	if r.dynamic == nil {
		r.dynamic = make(map[string]dynamicEntry)
	}
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		if tool == nil {
			return errors.New("tool cannot be nil")
		}
		spec := tool.Spec()
		if spec.Name == "" || !json.Valid(spec.Parameters) {
			return errors.New("tool requires a name and valid JSON schema")
		}
		if _, exists := r.tools[spec.Name]; exists {
			return fmt.Errorf("duplicate tool %q", spec.Name)
		}
		if _, exists := r.dynamic[spec.Name]; exists {
			return fmt.Errorf("duplicate tool %q", spec.Name)
		}
		for _, existing := range names {
			if existing == spec.Name {
				return fmt.Errorf("duplicate tool %q", spec.Name)
			}
		}
		names = append(names, spec.Name)
	}
	if cleanup == nil {
		cleanup = func() error { return nil }
	}
	for _, tool := range tools {
		spec := tool.Spec()
		r.tools[spec.Name] = tool
		r.dynamic[spec.Name] = dynamicEntry{tool: tool, cleanup: cleanup}
	}
	return nil
}

func (r *Registry) Get(name string) (Tool, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tools[name]
	return t, ok
}

func (r *Registry) Specs() []ToolSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]ToolSpec, 0, len(r.tools))
	for _, tool := range r.tools {
		out = append(out, tool.Spec())
	}
	// Map iteration is random; stable schema order preserves cacheable prompt
	// prefixes across model rounds and turns.
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (r *Registry) HasDynamic(name string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.dynamic[name]
	return ok
}

// ClearDynamic removes all dynamically registered tools and runs each group
// cleanup once.
func (r *Registry) ClearDynamic() {
	r.mu.Lock()
	names := make([]string, 0, len(r.dynamic))
	for name := range r.dynamic {
		names = append(names, name)
	}
	r.mu.Unlock()
	for _, name := range names {
		r.removeDynamic(name)
	}
}

// UnregisterDynamic removes specific dynamically registered tools.
func (r *Registry) UnregisterDynamic(names ...string) error {
	for _, name := range names {
		r.removeDynamic(name)
	}
	return nil
}

func (r *Registry) removeDynamic(name string) {
	r.mu.Lock()
	e, ok := r.dynamic[name]
	if !ok {
		r.mu.Unlock()
		return
	}
	delete(r.tools, name)
	delete(r.dynamic, name)
	r.mu.Unlock()
	if e.cleaned || e.cleanup == nil {
		return
	}
	e.cleaned = true
	_ = e.cleanup()
}
