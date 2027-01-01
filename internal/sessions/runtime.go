package sessions

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/archive"
	"github.com/featheragent/featheragent/internal/contextengine"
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
	Subagents any
	// ContextEngine provides centralized context tracking for this session.
	// When non-nil, it records context metadata and integrates with the request
	// pipeline while preserving existing behavior.
	ContextEngine contextengine.ContextEngine
	// Archive provides persistent session archive storage.
	Archive *archive.ArchiveSession
	// RedactEvent and RedactRecord, when non-nil, sanitize event-derived
	// persisted state (session event log, archive, and context records)
	// without mutating live runtime events or broker approvals.
	RedactEvent  func(agent.Event) agent.Event
	RedactRecord func(Record) Record
	persistence  sync.Mutex
	historyMu    sync.RWMutex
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
	// Reuse the request assembler injected at construction time so the same
	// session-scoped Context Engine records and assembles every request.
	ctxEngine, _ := runtime.Assembler.(contextengine.ContextEngine)
	if ctxEngine == nil {
		ctxEngine = contextengine.New(session.Metadata.ID)
		runtime.Assembler = ctxEngine
	}
	// Record system prompt if present
	if runtime.SystemPrompt != "" {
		ctxEngine.RecordMessage("system", runtime.SystemPrompt, "", session.Metadata.ID)
	}
	// Record existing history in context engine
	for _, msg := range session.Messages {
		ctxEngine.RecordMessage(msg.Role, msg.Content, msg.ToolCallID, session.Metadata.ID)
	}
	// Load or create session archive. The runtime construction path and every
	// resume path must share the single authoritative instance for this
	// session; a mismatched instance is replaced by the shared one.
	archiveSession, _ := runtime.Archive.(*archive.ArchiveSession)
	if archiveSession == nil || archiveSession.SessionID != session.Metadata.ID {
		archiveSession = archive.OpenSession(filepath.Join(store.Root, "..", "archives"), session.Metadata.ID)
		runtime.Archive = archiveSession
	} else {
		archiveSession.EnsureLoaded()
	}
	contextengine.ConfigurePipeline(ctxEngine, contextengine.PipelineConfig{Archive: archiveSession})
	return &Runtime{
		Agent:         runtime,
		Store:         store,
		Session:       session.Metadata,
		ContextEngine: ctxEngine,
		Archive:       archiveSession,
	}, nil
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
	currentTokens := 0
	if r.Agent.Tokens != nil {
		currentTokens = r.Agent.Tokens.CountRequest(r.Agent.SystemPrompt, session.Messages, nil)
	}
	result, err := r.Agent.Compactor.Compact(ctx, agent.CompactionRequest{
		SystemPrompt:    r.Agent.SystemPrompt,
		Messages:        session.Messages,
		KeepRecent:      r.Agent.KeepRecent,
		MaxOutputTokens: r.Agent.MaxOutputTokens,
		Reason:          "manual",
		ContextWindow:   r.Agent.ContextWindow,
		CurrentTokens:   currentTokens,
		TargetTokens:    compactionTargetTokens(r.Agent.ContextWindow, r.Agent.CompactAt),
		Preserve:        agent.DefaultPreservationRules(),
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
		// Original records must remain available through archive + recall before
		// model-facing context is replaced.
		if r.Archive != nil {
			if err := r.Archive.PreserveCompactionOriginals(ctx, session.Messages); err != nil {
				return agent.CompactionResult{}, fmt.Errorf("preserve original records: %w", err)
			}
		}
		if err := r.appendRecord(Record{Type: "compaction", Content: result.Summary, Context: result.Context}); err != nil {
			return agent.CompactionResult{}, err
		}
		if r.Archive != nil {
			if _, err := r.Archive.AddCompaction(result.Summary, result.Removed, ""); err != nil {
				return agent.CompactionResult{}, fmt.Errorf("archive compaction: %w", err)
			}
		}
		if r.ContextEngine != nil {
			r.ContextEngine.RecordCompaction(result.Summary, result.Removed, r.Session.ID)
		}
		r.updateAgentHistory(result.Context)
		if r.Agent.InvalidateContext != nil {
			r.Agent.InvalidateContext()
		}
		contextengine.InvalidateActiveContext(r.ContextEngine)
	}
	return result, nil
}

func compactionTargetTokens(window int, compactAt float64) int {
	if window <= 0 {
		return 0
	}
	if compactAt <= 0 || compactAt > 1 {
		compactAt = 0.8
	}
	target := int(float64(window) * compactAt * 0.65)
	if target < 1 {
		target = 1
	}
	return target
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
			if r.Archive != nil {
				if _, err := r.Archive.AddUserMessage(input, ""); err != nil {
					r.finish(out, results, "", fmt.Errorf("archive user message: %w", err))
					return
				}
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
		// Record initial user message in context engine (pass-through mode)
		if r.ContextEngine != nil && input != "" {
			r.ContextEngine.RecordMessage("user", input, "", r.Session.ID)
		}

		if mailboxOnly {
			events, result = runtime.ResumeMailbox(runCtx)
		} else {
			events, result = runtime.RunWithSteering(runCtx, input, steering)
		}
		var persistErr error
		var activeThought string
		var activeThoughtStarted time.Time
		var assistantMessage strings.Builder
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
		flushAssistantMessage := func() {
			if assistantMessage.Len() == 0 {
				return
			}
			if persistErr == nil && r.Archive != nil {
				text := assistantMessage.String()
				if _, err := r.Archive.AddAssistantMessage(text, nil, ""); err != nil {
					persistErr = fmt.Errorf("archive assistant message: %w", err)
				}
			}
			assistantMessage.Reset()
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
			case agent.EventTextDelta:
				assistantMessage.WriteString(event.Text)
				// Don't persist individual deltas - accumulate them
			default:
				// Persist accumulated reasoning before any subsequent assistant
				// text, tool call or terminal event so record order matches the
				// displayed chronology.
				flushReasoning(0)
				// Flush accumulated assistant message before tool calls or completion
				flushAssistantMessage()
			}
			if persistErr == nil {
				persistErr = r.persist(event)
				if persistErr != nil {
					cancel()
				}
			}
			// Cancellation is lifecycle-critical: a cancelled/failed terminal
			// event must reach consumers even after the turn context is done,
			// otherwise clients see the turn stay active with no terminal state.
			if event.Type == agent.EventCompleted || event.Type == agent.EventCancelled || event.Type == agent.EventFailed {
				out <- event
			} else {
				select {
				case out <- event:
				case <-ctx.Done():
				}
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
	if r.RedactEvent != nil {
		event = r.RedactEvent(event)
	}
	record := Record{}
	switch event.Type {
	case agent.EventTextDelta:
		// Aggregate deltas - don't persist individual deltas
		// Final assistant message is recorded on EventCompleted or next assistant event
		record.Type, record.Content = "assistant_delta", event.Text
	case agent.EventResponseReset:
		// Mark provisional pre-retry streamed text so history restoration does
		// not resurrect it after a snapshot refresh.
		record.Type = "response_reset"
	case agent.EventReasoningDelta, agent.EventReasoningSummary:
		return nil
	case agent.EventReasoningBlockDone, agent.EventReasoningDone:
		return nil
	case agent.EventToolCalls:
		record.Type, record.Calls = "tool_calls", event.Calls
		record.Content = event.Text
		// Record tool calls to context engine
		if r.ContextEngine != nil {
			for _, call := range event.Calls {
				r.ContextEngine.RecordToolCall(call.Name, call.ID, string(call.Arguments), r.Session.ID)
			}
		}
	case agent.EventToolStarted:
		record.Type, record.Call, record.ToolName = "tool_started", event.Call, event.ToolName
	case agent.EventToolCompleted, agent.EventToolFailed:
		record.Type, record.Call, record.ToolName, record.Output = "tool_result", event.Call, event.ToolName, event.Output
		record.ModelOutput = event.ModelOutput
		if event.Call != nil {
			record.ToolCallID = event.Call.ID
		}
		if event.Err != nil {
			record.Error = event.Err.Error()
			record.Output = "tool error: " + record.Error
		}
		// Record tool result to context engine and archive
		if r.ContextEngine != nil && event.Call != nil {
			active := event.Output
			if event.ModelOutput != "" {
				active = event.ModelOutput
			}
			r.ContextEngine.RecordToolResult(event.ToolName, event.Call.ID, active, errorString(event.Err), r.Session.ID)
		}
		if r.Archive != nil && event.Call != nil && event.ArchiveRecordID == "" {
			archiveOutput := event.Output
			if event.ArchiveOutput != "" {
				archiveOutput = event.ArchiveOutput
			} else if event.Err != nil {
				archiveOutput = "tool error: " + event.Err.Error()
			}
			if err := archiveToolResult(r.Archive, event.ToolName, event.Call, archiveOutput, record.ID); err != nil {
				return fmt.Errorf("archive tool result: %w", err)
			}
		}
	case agent.EventSteerAdded:
		record.Type, record.Content = "steering_message", event.Text
	case agent.EventContextCompacted:
		record.Type, record.Content, record.Context = "compaction", event.Text, event.Messages
		// Record compaction to context engine and archive
		if r.ContextEngine != nil {
			r.ContextEngine.RecordCompaction(event.Text, len(event.Messages), r.Session.ID)
		}
		if r.Archive != nil {
			if _, err := r.Archive.AddCompaction(event.Text, len(event.Messages), record.ID); err != nil {
				return fmt.Errorf("archive compaction: %w", err)
			}
		}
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

// archiveToolResult stores a completed tool result under the most specific
// archive record type available. File reads and terminal commands keep their
// structured identity so recall can find them by path or command; every other
// tool result is stored generically.
func archiveToolResult(session *archive.ArchiveSession, toolName string, call *agent.ToolCall, output, originalID string) error {
	switch toolName {
	case "read_file":
		var input struct {
			Path   string `json:"path"`
			Offset int    `json:"offset"`
			Limit  int    `json:"limit"`
		}
		if err := json.Unmarshal(call.Arguments, &input); err == nil && input.Path != "" {
			rng := ""
			if input.Offset != 0 || input.Limit != 0 {
				rng = fmt.Sprintf("%d:%d", input.Offset, input.Limit)
			}
			_, err := session.AddFileRead(input.Path, rng, output, originalID)
			return err
		}
	case "terminal":
		var input struct {
			Command string `json:"command"`
		}
		if err := json.Unmarshal(call.Arguments, &input); err == nil && input.Command != "" {
			_, err := session.AddCommandExecution(input.Command, 0, output, originalID)
			return err
		}
	}
	_, err := session.AddToolResult(toolName, output, originalID)
	return err
}

func (r *Runtime) appendRecord(record Record) error {
	if r.RedactRecord != nil {
		record = r.RedactRecord(record)
	}
	r.persistence.Lock()
	defer r.persistence.Unlock()
	return r.Store.Append(r.Session.ID, record)
}

// ArchiveStore returns the archive store for this runtime.
func (r *Runtime) ArchiveStore() *archive.ArchiveStore {
	if r.Store == nil {
		return nil
	}
	return archive.OpenArchiveStore(filepath.Join(r.Store.Root, "..", "archives"))
}

// RecordUserMessage records a user message in both the context engine and archive.
func (r *Runtime) RecordUserMessage(content string) {
	if r.ContextEngine != nil {
		r.ContextEngine.RecordMessage("user", content, "", r.Session.ID)
	}
	if r.Archive != nil {
		r.Archive.AddUserMessage(content, "")
	}
}

// RecordAssistantMessage records an assistant message in both the context engine and archive.
func (r *Runtime) RecordAssistantMessage(content string, toolCalls []agent.ToolCall) {
	if r.ContextEngine != nil {
		r.ContextEngine.RecordAssistantMessage(content, toolCalls, r.Session.ID)
	}
	if r.Archive != nil {
		r.Archive.AddAssistantMessage(content, toolCalls, "")
	}
}

// SaveArchive persists the archive to disk.
func (r *Runtime) SaveArchive() error {
	if r.Archive == nil {
		return nil
	}
	return r.Archive.Save()
}

// ArchiveIntegrityCheck verifies the archive integrity.
func (r *Runtime) ArchiveIntegrityCheck() (valid, total int, err error) {
	if r.Archive == nil {
		return 0, 0, nil
	}
	return r.Archive.IntegrityCheck()
}
