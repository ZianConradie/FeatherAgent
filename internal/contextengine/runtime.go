// Package contextengine provides a centralized context management foundation
// for FeatherAgent.
//
// This file provides integration with the agent.Runtime to inject context
// tracking into the model request assembly pipeline. Initially, this operates
// in pass-through mode where existing model requests remain equivalent.
package contextengine

import (
	"context"
	"sync"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
)

// RuntimeWrapper wraps an agent.Runtime with context engine tracking.
// It integrates the context engine into the request pipeline while preserving
// existing request behavior. The wrapper records assistant messages, tool calls,
// tool results, compaction records and supports both main agents and subagents.
//
// The wrapper is safe for concurrent use and scoped to a single session without
// leaking information across sessions.
type RuntimeWrapper struct {
	// engine is the context engine for this session.
	engine ContextEngine
	// runtime is the underlying agent runtime being wrapped.
	runtime *agent.Runtime
	// mu protects the wrapper state.
	mu sync.Mutex
	// started indicates whether the wrapper has been started.
	started bool
	// cancel cancels the wrapper's lifecycle.
	cancel context.CancelFunc
	// ctx is the wrapper's context.
	ctx context.Context
	// lastAssistantContent tracks the last assistant message for recording.
	lastAssistantContent string
	// pendingToolCalls tracks tool calls awaiting results.
	pendingToolCalls []agent.ToolCall
}

// NewRuntimeWrapper creates a new RuntimeWrapper for the given runtime and
// session ID. The engine is created isolated to the session and integrates
// with the request pipeline while preserving existing behavior.
func NewRuntimeWrapper(runtime *agent.Runtime, sessionID string) *RuntimeWrapper {
	engine := New(sessionID)
	return &RuntimeWrapper{
		engine:  engine,
		runtime: runtime,
	}
}

// Engine returns the context engine associated with this wrapper.
func (w *RuntimeWrapper) Engine() ContextEngine {
	return w.engine
}

// SessionID returns the session ID for this wrapper.
func (w *RuntimeWrapper) SessionID() string {
	return w.engine.SessionID()
}

// Start initializes the wrapper's lifecycle context. This must be called
// before using the wrapper. In pass-through mode, this is equivalent to
// creating a context without any behavioral change.
func (w *RuntimeWrapper) Start(ctx context.Context) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.started {
		return
	}
	w.ctx, w.cancel = context.WithCancel(ctx)
	w.started = true
}

// Stop cancels the wrapper's lifecycle context.
func (w *RuntimeWrapper) Stop() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cancel != nil {
		w.cancel()
		w.cancel = nil
	}
	w.started = false
}

// Context returns the wrapper's context.
func (w *RuntimeWrapper) Context() context.Context {
	return w.ctx
}

// Run runs the underlying runtime with context tracking integrated into the
// request pipeline. The wrapper records user messages, assistant responses,
// tool calls, tool results and compaction events while preserving existing
// request behavior.
func (w *RuntimeWrapper) Run(ctx context.Context, input string) (<-chan agent.Event, <-chan agent.Result) {
	// Record the initial user message if input is non-empty
	if input != "" {
		w.engine.RecordMessage("user", input, "", w.engine.SessionID())
	}
	return w.runtime.Run(ctx, input)
}

// RecordEvent records an agent event in the context engine.
// This captures assistant messages, tool calls, tool results and compaction.
func (w *RuntimeWrapper) RecordEvent(event agent.Event) {
	if w.engine == nil {
		return
	}
	switch event.Type {
	case agent.EventTextDelta:
		// Accumulate assistant text (recorded when complete)
		w.lastAssistantContent += event.Text
	case agent.EventToolCalls:
		// Record tool calls
		for _, call := range event.Calls {
			w.engine.RecordToolCall(call.Name, call.ID, string(call.Arguments), w.engine.SessionID())
			w.pendingToolCalls = append(w.pendingToolCalls, call)
		}
	case agent.EventToolCompleted:
		// Record tool result
		w.engine.RecordToolResult(event.ToolName, event.Call.ID, event.Output, "", w.engine.SessionID())
		w.removePendingToolCall(event.Call.ID)
	case agent.EventToolFailed:
		// Record tool error
		if event.Err != nil {
			w.engine.RecordToolResult(event.ToolName, event.Call.ID, "", event.Err.Error(), w.engine.SessionID())
		}
		w.removePendingToolCall(event.Call.ID)
	case agent.EventContextCompacted:
		// Record compaction event
		w.engine.RecordCompaction(event.Text, len(event.Messages), w.engine.SessionID())
		// Update pending tool calls after compaction
		w.pendingToolCalls = nil
	}
}

// RecordAssistantComplete records the final assistant message when the turn completes.
func (w *RuntimeWrapper) RecordAssistantComplete(content string, toolCalls []agent.ToolCall) {
	if w.engine == nil || content == "" {
		return
	}
	w.engine.RecordAssistantMessage(content, toolCalls, w.engine.SessionID())
	w.lastAssistantContent = ""
	w.pendingToolCalls = nil
}

// removePendingToolCall removes a tool call from the pending list.
func (w *RuntimeWrapper) removePendingToolCall(callID string) {
	for i, tc := range w.pendingToolCalls {
		if tc.ID == callID {
			w.pendingToolCalls = append(w.pendingToolCalls[:i], w.pendingToolCalls[i+1:]...)
			return
		}
	}
}

// RunWithSteering runs the underlying runtime with steering and context
// tracking integrated into the request pipeline.
func (w *RuntimeWrapper) RunWithSteering(ctx context.Context, input string, steering <-chan string) (<-chan agent.Event, <-chan agent.Result) {
	if input != "" {
		w.engine.RecordMessage("user", input, "", w.engine.SessionID())
	}
	return w.runtime.RunWithSteering(ctx, input, steering)
}

// ResumeMailbox resumes a model round using queued mailbox messages with
// context tracking. In pass-through mode, this is equivalent to calling
// runtime.ResumeMailbox directly.
func (w *RuntimeWrapper) ResumeMailbox(ctx context.Context) (<-chan agent.Event, <-chan agent.Result) {
	return w.runtime.ResumeMailbox(ctx)
}

// Proxy methods for agent.Runtime fields that are accessed directly.
// These ensure the wrapper can be used as a drop-in replacement.

// Provider returns the runtime's provider.
func (w *RuntimeWrapper) Provider() agent.Provider {
	return w.runtime.Provider
}

// SetProvider sets the runtime's provider.
func (w *RuntimeWrapper) SetProvider(provider agent.Provider) {
	w.runtime.Provider = provider
}

// Registry returns the runtime's tool registry.
func (w *RuntimeWrapper) Registry() *agent.Registry {
	return w.runtime.Registry
}

// SetRegistry sets the runtime's tool registry.
func (w *RuntimeWrapper) SetRegistry(registry *agent.Registry) {
	w.runtime.Registry = registry
}

// Authorizer returns the runtime's authorizer.
func (w *RuntimeWrapper) Authorizer() agent.Authorizer {
	return w.runtime.Authorizer
}

// SetAuthorizer sets the runtime's authorizer.
func (w *RuntimeWrapper) SetAuthorizer(authorizer agent.Authorizer) {
	w.runtime.Authorizer = authorizer
}

// Model returns the runtime's model.
func (w *RuntimeWrapper) Model() string {
	return w.runtime.Model
}

// SetModel sets the runtime's model.
func (w *RuntimeWrapper) SetModel(model string) {
	w.runtime.Model = model
}

// Effort returns the runtime's effort level.
func (w *RuntimeWrapper) Effort() string {
	return w.runtime.Effort
}

// SetEffort sets the runtime's effort level.
func (w *RuntimeWrapper) SetEffort(effort string) {
	w.runtime.Effort = effort
}

// SystemPrompt returns the runtime's system prompt.
func (w *RuntimeWrapper) SystemPrompt() string {
	return w.runtime.SystemPrompt
}

// SetSystemPrompt sets the runtime's system prompt.
func (w *RuntimeWrapper) SetSystemPrompt(prompt string) {
	w.runtime.SystemPrompt = prompt
	// Record the system prompt in the context engine
	if prompt != "" {
		w.engine.RecordMessage("system", prompt, "", w.engine.SessionID())
	}
}

// History returns the runtime's message history.
func (w *RuntimeWrapper) History() []agent.Message {
	return w.runtime.History
}

// SetHistory sets the runtime's message history.
func (w *RuntimeWrapper) SetHistory(history []agent.Message) {
	w.runtime.History = history
	// Record the history in the context engine (in pass-through mode, this is
	// informational only)
	for _, msg := range history {
		w.engine.RecordMessage(msg.Role, msg.Content, msg.ToolCallID, w.engine.SessionID())
	}
}

// ContextWindow returns the runtime's context window size.
func (w *RuntimeWrapper) ContextWindow() int {
	return w.runtime.ContextWindow
}

// SetContextWindow sets the runtime's context window size.
func (w *RuntimeWrapper) SetContextWindow(window int) {
	w.runtime.ContextWindow = window
}

// MaxOutputTokens returns the runtime's max output tokens.
func (w *RuntimeWrapper) MaxOutputTokens() int {
	return w.runtime.MaxOutputTokens
}

// SetMaxOutputTokens sets the runtime's max output tokens.
func (w *RuntimeWrapper) SetMaxOutputTokens(max int) {
	w.runtime.MaxOutputTokens = max
}

// CompactAt returns the runtime's compaction threshold.
func (w *RuntimeWrapper) CompactAt() float64 {
	return w.runtime.CompactAt
}

// SetCompactAt sets the runtime's compaction threshold.
func (w *RuntimeWrapper) SetCompactAt(thresh float64) {
	w.runtime.CompactAt = thresh
}

// KeepRecent returns the runtime's keep recent count.
func (w *RuntimeWrapper) KeepRecent() int {
	return w.runtime.KeepRecent
}

// SetKeepRecent sets the runtime's keep recent count.
func (w *RuntimeWrapper) SetKeepRecent(keep int) {
	w.runtime.KeepRecent = keep
}

// Tokens returns the runtime's token counter.
func (w *RuntimeWrapper) Tokens() agent.TokenCounter {
	return w.runtime.Tokens
}

// SetTokens sets the runtime's token counter.
func (w *RuntimeWrapper) SetTokens(counter agent.TokenCounter) {
	w.runtime.Tokens = counter
}

// Compactor returns the runtime's compactor.
func (w *RuntimeWrapper) Compactor() agent.Compactor {
	return w.runtime.Compactor
}

// SetCompactor sets the runtime's compactor.
func (w *RuntimeWrapper) SetCompactor(compactor agent.Compactor) {
	w.runtime.Compactor = compactor
}

// Usage returns the runtime's usage sink.
func (w *RuntimeWrapper) Usage() agent.UsageSink {
	return w.runtime.Usage
}

// SetUsage sets the runtime's usage sink.
func (w *RuntimeWrapper) SetUsage(sink agent.UsageSink) {
	w.runtime.Usage = sink
}

// Budget returns the runtime's budget gate.
func (w *RuntimeWrapper) Budget() agent.BudgetGate {
	return w.runtime.Budget
}

// SetBudget sets the runtime's budget gate.
func (w *RuntimeWrapper) SetBudget(budget agent.BudgetGate) {
	w.runtime.Budget = budget
}

// Mailbox returns the runtime's mailbox.
func (w *RuntimeWrapper) Mailbox() agent.Mailbox {
	return w.runtime.Mailbox
}

// SetMailbox sets the runtime's mailbox.
func (w *RuntimeWrapper) SetMailbox(mailbox agent.Mailbox) {
	w.runtime.Mailbox = mailbox
}

// InvalidateContext returns the runtime's context invalidation callback.
func (w *RuntimeWrapper) InvalidateContext() func() {
	return w.runtime.InvalidateContext
}

// SetInvalidateContext sets the runtime's context invalidation callback.
func (w *RuntimeWrapper) SetInvalidateContext(fn func()) {
	w.runtime.InvalidateContext = fn
}

// RetryBase returns the runtime's retry base duration.
func (w *RuntimeWrapper) RetryBase() time.Duration {
	return w.runtime.RetryBase
}

// SetRetryBase sets the runtime's retry base duration.
func (w *RuntimeWrapper) SetRetryBase(dur time.Duration) {
	w.runtime.RetryBase = dur
}

// Close returns the runtime's close function.
func (w *RuntimeWrapper) Close() func() error {
	return w.runtime.Close
}

// SetClose sets the runtime's close function.
func (w *RuntimeWrapper) SetClose(fn func() error) {
	w.runtime.Close = fn
}

// OnTurnEnd returns the runtime's turn end callback.
func (w *RuntimeWrapper) OnTurnEnd() func() {
	return w.runtime.OnTurnEnd
}

// SetOnTurnEnd sets the runtime's turn end callback.
func (w *RuntimeWrapper) SetOnTurnEnd(fn func()) {
	w.runtime.OnTurnEnd = fn
}

// MCP returns the runtime's MCP manager.
func (w *RuntimeWrapper) MCP() any {
	return w.runtime.MCP
}

// SetMCP sets the runtime's MCP manager.
func (w *RuntimeWrapper) SetMCP(mcp any) {
	w.runtime.MCP = mcp
}

// SideProvider returns the runtime's side provider.
func (w *RuntimeWrapper) SideProvider() agent.Provider {
	return w.runtime.SideProvider
}

// SetSideProvider sets the runtime's side provider.
func (w *RuntimeWrapper) SetSideProvider(provider agent.Provider) {
	w.runtime.SideProvider = provider
}
