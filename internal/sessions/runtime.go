package sessions

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/interaction"
	"github.com/featheragent/featheragent/internal/skills"
	"github.com/featheragent/featheragent/internal/usage"
)

type Runtime struct {
	Agent          agent.Runtime
	Store          *Store
	Session        Metadata
	Usage          *usage.Tracker
	SideProvider   agent.Provider
	Skills         *skills.Manager
	Clarifications *interaction.Broker
	// Subagents is a *subagents.Manager when orchestration is configured. It is
	// intentionally an interface here to keep session persistence independent
	// of the orchestration package.
	Subagents   any
	persistence sync.Mutex
	historyMu   sync.RWMutex
}

func Resume(store *Store, id string, runtime agent.Runtime) (*Runtime, error) {
	session, err := store.Load(id)
	if err != nil {
		return nil, err
	}
	runtime.History = session.Messages
	// Session-scoped tools that own durable sidecar state are rebound here so
	// every resume path restores only this session's state.
	if runtime.Registry != nil {
		if binder, ok := runtime.Registry.Get("todo"); ok {
			if scoped, ok := binder.(interface {
				BindSession(workDir, owner string, persisted []byte) error
			}); ok {
				if err := scoped.BindSession(session.Metadata.WorkingDir, session.Metadata.ID, LatestTodo(session.Records)); err != nil {
					return nil, err
				}
			}
		}
	}
	return &Runtime{Agent: runtime, Store: store, Session: session.Metadata}, nil
}

func (r *Runtime) Run(ctx context.Context, input string) (<-chan agent.Event, <-chan agent.Result) {
	return r.RunWithSteering(ctx, input, nil)
}

// ResumeMailbox starts a persisted model round driven only by pending mailbox reports.
func (r *Runtime) ResumeMailbox(ctx context.Context) (<-chan agent.Event, <-chan agent.Result) {
	return r.runWithSteering(ctx, "", nil, true)
}

// Compact manually summarizes the current context into a new replacement
// context record. The original JSONL records are never removed.
func (r *Runtime) Compact(ctx context.Context) (agent.CompactionResult, error) {
	if r.Store == nil {
		return agent.CompactionResult{}, fmt.Errorf("session store is required")
	}
	if r.Agent.Compactor == nil {
		return agent.CompactionResult{}, fmt.Errorf("compaction is not configured")
	}
	session, err := r.Store.Load(r.Session.ID)
	if err != nil {
		return agent.CompactionResult{}, err
	}
	result, err := r.Agent.Compactor.Compact(ctx, agent.CompactionRequest{
		SystemPrompt:    r.Agent.SystemPrompt,
		Messages:        session.Messages,
		KeepRecent:      r.Agent.KeepRecent,
		MaxOutputTokens: r.Agent.MaxOutputTokens,
	})
	if err != nil {
		return agent.CompactionResult{}, err
	}
	// A provider may complete at the same instant cancellation is requested.
	// Cancellation wins before any replacement context is persisted.
	if err := ctx.Err(); err != nil {
		return agent.CompactionResult{}, err
	}
	if result.Removed > 0 {
		if err := r.appendRecord(Record{Type: "compaction", Content: result.Summary, Context: result.Context}); err != nil {
			return agent.CompactionResult{}, err
		}
		r.updateAgentHistory(result.Context)
		if r.Agent.InvalidateContext != nil {
			r.Agent.InvalidateContext()
		}
	}
	return result, nil
}

func (r *Runtime) RunWithSteering(ctx context.Context, input string, steering <-chan string) (<-chan agent.Event, <-chan agent.Result) {
	return r.runWithSteering(ctx, input, steering, false)
}

func (r *Runtime) runWithSteering(ctx context.Context, input string, steering <-chan string, mailboxOnly bool) (<-chan agent.Event, <-chan agent.Result) {
	out := make(chan agent.Event, 1)
	results := make(chan agent.Result, 1)
	go func() {
		defer close(out)
		defer close(results)
		if r.Store == nil {
			r.finish(out, results, "", fmt.Errorf("session store is required"))
			return
		}
		saved, err := r.Store.Load(r.Session.ID)
		if err != nil {
			r.finish(out, results, "", fmt.Errorf("load session history: %w", err))
			return
		}
		r.updateAgentHistory(saved.Messages)
		runtime := r.agentRuntimeSnapshot()
		runtime.History = cloneMessages(saved.Messages)
		if input != "" {
			if err := r.appendRecord(Record{Type: "user_message", Content: input}); err != nil {
				r.finish(out, results, "", fmt.Errorf("persist user message: %w", err))
				return
			}
			if r.metadataTitle() == "" {
				if title := PromptTitle(input); title != "" && r.Store.SetTitle(r.Session.ID, title) == nil {
					r.setTitle(title)
				}
			}
		}
		runCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		var events <-chan agent.Event
		var result <-chan agent.Result
		if mailboxOnly {
			events, result = runtime.ResumeMailbox(runCtx)
		} else {
			events, result = runtime.RunWithSteering(runCtx, input, steering)
		}
		var persistErr error
		var activeThought string
		var activeThoughtStarted time.Time
		flushReasoning := func(duration time.Duration) {
			if activeThought == "" {
				return
			}
			if duration <= 0 && !activeThoughtStarted.IsZero() {
				duration = time.Since(activeThoughtStarted).Round(100 * time.Millisecond)
			}
			if duration < 0 {
				duration = 0
			}
			if persistErr == nil {
				persistErr = r.appendRecord(Record{Type: "reasoning_block", Content: activeThought, Duration: duration})
			}
			activeThought = ""
			activeThoughtStarted = time.Time{}
		}
		for event := range events {
			switch event.Type {
			case agent.EventReasoningDelta, agent.EventReasoningSummary:
				if activeThought == "" {
					activeThoughtStarted = time.Now()
				}
				activeThought += event.Text
			case agent.EventReasoningDone, agent.EventReasoningBlockDone:
				flushReasoning(event.ReasoningDuration)
			default:
				// Persist accumulated reasoning before any subsequent assistant
				// text, tool call or terminal event so record order matches the
				// displayed chronology.
				flushReasoning(0)
			}
			if persistErr == nil {
				persistErr = r.persist(event)
				if persistErr != nil {
					cancel()
				}
			}
			select {
			case out <- event:
			case <-ctx.Done():
			}
		}
		// An interrupted stream may end without a terminal event or a reasoning
		// block marker; keep whatever reasoning was accumulated.
		flushReasoning(0)
		got := <-result
		if persistErr != nil {
			r.finish(out, results, got.Text, fmt.Errorf("persist session event: %w", persistErr))
			return
		}
		if got.Err != nil {
			results <- got
			return
		}
		if err := r.appendRecord(Record{Type: "turn_completed"}); err != nil {
			got.Err = fmt.Errorf("persist turn completion: %w", err)
		}
		results <- got
	}()
	return out, results
}

// AskSideQuestion runs a tool-free request over a copied conversation snapshot.
func (r *Runtime) metadataTitle() string {
	r.historyMu.RLock()
	defer r.historyMu.RUnlock()
	return r.Session.Title
}
func (r *Runtime) setTitle(title string) {
	r.historyMu.Lock()
	r.Session.Title = title
	r.historyMu.Unlock()
}
func (r *Runtime) MetadataSnapshot() Metadata {
	r.historyMu.RLock()
	defer r.historyMu.RUnlock()
	return r.Session
}
func (r *Runtime) AgentHistorySnapshot() []agent.Message {
	r.historyMu.RLock()
	defer r.historyMu.RUnlock()
	return cloneMessages(r.Agent.History)
}
func (r *Runtime) UpdateAgentHistory(messages []agent.Message) { r.updateAgentHistory(messages) }
func (r *Runtime) updateAgentHistory(messages []agent.Message) {
	r.historyMu.Lock()
	r.Agent.History = cloneMessages(messages)
	r.historyMu.Unlock()
}
func (r *Runtime) AgentRuntimeSnapshot() agent.Runtime {
	r.historyMu.RLock()
	defer r.historyMu.RUnlock()
	copy := r.Agent
	copy.History = cloneMessages(r.Agent.History)
	return copy
}
func (r *Runtime) agentRuntimeSnapshot() agent.Runtime {
	r.historyMu.RLock()
	defer r.historyMu.RUnlock()
	copy := r.Agent
	copy.History = cloneMessages(r.Agent.History)
	return copy
}

func (r *Runtime) AskSideQuestion(ctx context.Context, snapshot []agent.Message, question string) (<-chan agent.StreamEvent, <-chan error) {
	if snapshot == nil {
		snapshot = r.AgentHistorySnapshot()
	}
	messages := append([]agent.Message(nil), snapshot...)
	messages = append(messages, agent.Message{Role: "user", Content: question})
	provider := r.SideProvider
	if provider == nil {
		provider = r.Agent.SideProvider
	}
	if provider == nil {
		provider = r.Agent.Provider
	}
	return provider.Stream(ctx, agent.Request{Model: r.Agent.Model, Effort: r.Agent.Effort, Messages: messages, MaxOutputTokens: r.Agent.MaxOutputTokens})
}

func (r *Runtime) persist(event agent.Event) error {
	record := Record{}
	switch event.Type {
	case agent.EventTextDelta:
		record.Type, record.Content = "assistant_delta", event.Text
	case agent.EventReasoningDelta, agent.EventReasoningSummary:
		return nil
	case agent.EventReasoningBlockDone, agent.EventReasoningDone:
		return nil
	case agent.EventToolCalls:
		record.Type, record.Calls = "tool_calls", event.Calls
		record.Content = event.Text
	case agent.EventToolStarted:
		record.Type, record.Call, record.ToolName = "tool_started", event.Call, event.ToolName
	case agent.EventToolCompleted, agent.EventToolFailed:
		record.Type, record.Call, record.ToolName, record.Output = "tool_result", event.Call, event.ToolName, event.Output
		if event.Call != nil {
			record.ToolCallID = event.Call.ID
		}
		if event.Err != nil {
			record.Error = event.Err.Error()
			record.Output = "tool error: " + record.Error
		}
	case agent.EventSteerAdded:
		record.Type, record.Content = "steering_message", event.Text
	case agent.EventContextCompacted:
		record.Type, record.Content, record.Context = "compaction", event.Text, event.Messages
	case agent.EventTodoUpdated:
		record.Type, record.Content = "todo_updated", string(event.Data)
	case agent.EventAgentMessage:
		record.Type, record.Content = "agent_message", event.Text
	case agent.EventPermissionAsked, agent.EventPermissionDone, agent.EventUsage,
		agent.EventRetry, agent.EventRecovery, agent.EventBudgetPaused, agent.EventClarification:
		return nil
	case agent.EventContextSnapshot, agent.EventCompleted:
		return nil
	case agent.EventCancelled:
		record.Type = "turn_cancelled"
	case agent.EventFailed:
		record.Type, record.Error = "turn_failed", errorString(event.Err)
	default:
		return nil
	}
	return r.appendRecord(record)
}

func (r *Runtime) finish(out chan<- agent.Event, results chan<- agent.Result, text string, err error) {
	select {
	case out <- agent.Event{Type: agent.EventFailed, Err: err}:
	default:
	}
	results <- agent.Result{Text: text, Err: err}
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func (r *Runtime) appendRecord(record Record) error {
	r.persistence.Lock()
	defer r.persistence.Unlock()
	return r.Store.Append(r.Session.ID, record)
}
