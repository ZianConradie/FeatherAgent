package gateway

import (
	"fmt"
	"sync/atomic"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/interaction"
	"github.com/featheragent/featheragent/internal/mcp"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/tools"
	"github.com/featheragent/featheragent/internal/usage"
	"time"
)

// Event is a client-neutral update. Sequence is monotonic for one live gateway session.
type Event struct {
	SessionID    string              `json:"session_id"`
	TurnID       string              `json:"turn_id,omitempty"`
	Sequence     uint64              `json:"sequence"`
	Event        agent.Event         `json:"event,omitempty"`
	Queue        *QueueUpdate        `json:"queue,omitempty"`
	SideQuestion *SideQuestionUpdate `json:"side_question,omitempty"`
}

type QueuedMessage struct {
	ID    string `json:"id"`
	Text  string `json:"text"`
	Order uint64 `json:"accepted_order"`
}
type QueueState struct {
	Messages []QueuedMessage `json:"messages"`
	Paused   bool            `json:"paused"`
}
type SideQuestionUpdate struct {
	Action   string       `json:"action"`
	Question SideQuestion `json:"question"`
}
type QueueUpdate struct {
	Action    string     `json:"action"`
	State     QueueState `json:"state"`
	MessageID string     `json:"message_id,omitempty"`
	TurnID    string     `json:"turn_id,omitempty"`
}

// Snapshot is a consistent session view paired with the sequence that follows it.
type InteractionKind string

const (
	InteractionApproval      InteractionKind = "approval"
	InteractionClarification InteractionKind = "clarification"
)

type Interaction struct {
	ID        string                 `json:"id"`
	SessionID string                 `json:"session_id"`
	TurnID    string                 `json:"turn_id"`
	AgentID   string                 `json:"agent_id,omitempty"`
	Kind      InteractionKind        `json:"kind"`
	ToolName  string                 `json:"tool_name,omitempty"`
	Reason    string                 `json:"reason,omitempty"`
	Questions []interaction.Question `json:"questions,omitempty"`
	CreatedAt time.Time              `json:"created_at"`
}
type SubagentStatus string
type SubagentView struct {
	ID        string         `json:"id"`
	SessionID string         `json:"session_id"`
	Profile   string         `json:"profile"`
	Task      string         `json:"task"`
	Status    SubagentStatus `json:"status"`
	History   []agent.Event  `json:"history,omitempty"`
	Reasoning []agent.Event  `json:"reasoning,omitempty"`
	Result    string         `json:"result,omitempty"`
	Usage     *usage.Totals  `json:"usage,omitempty"`
}
type ContextUsage = agent.ContextUsage
type ExecutionState string

const (
	ExecutionIdle       ExecutionState = "idle"
	ExecutionRunning    ExecutionState = "running"
	ExecutionCancelling ExecutionState = "cancelling"
)

type Snapshot struct {
	ActiveTurnID   string            `json:"active_turn_id,omitempty"`
	ExecutionState ExecutionState    `json:"execution_state"`
	MCP            []mcp.Status      `json:"mcp,omitempty"`
	ContextUsage   ContextUsage      `json:"context_usage"`
	Subagents      []SubagentView    `json:"subagents,omitempty"`
	Configuration  *ConfigView       `json:"configuration,omitempty"`
	Interactions   []Interaction     `json:"interactions,omitempty"`
	Session        sessions.Metadata `json:"session"`
	Messages       []agent.Message   `json:"messages"`
	Sequence       uint64            `json:"sequence"`
	Queue          QueueState        `json:"queue"`
	SideQuestions  []SideQuestion    `json:"side_questions,omitempty"`
	Todo           *tools.TodoState  `json:"todo,omitempty"`
}

type SideQuestion struct {
	ID        string `json:"id"`
	Question  string `json:"question"`
	Answer    string `json:"answer,omitempty"`
	Error     string `json:"error,omitempty"`
	Completed bool   `json:"completed"`
}

type Subscription struct {
	Snapshot         Snapshot
	Replay           []Event
	Events           <-chan Event
	RecoveryRequired bool
	cancel           func()
	done             chan struct{}
}

func (s *Subscription) Done() <-chan struct{} {
	if s == nil {
		return nil
	}
	return s.done
}

func (s *Subscription) Close() {
	if s != nil && s.cancel != nil {
		s.cancel()
	}
	if s != nil && s.done != nil {
		<-s.done
	}
}

var turnCounter atomic.Uint64

func newTurnID() string { return fmt.Sprintf("t-%d", turnCounter.Add(1)) }

type eventRing struct {
	items []Event
	next  int
	full  bool
}

func (r *eventRing) add(e Event, capacity int) {
	if capacity <= 0 {
		return
	}
	if len(r.items) < capacity {
		r.items = append(r.items, e)
		return
	}
	r.items[r.next] = e
	r.next = (r.next + 1) % capacity
	r.full = true
}
func (r *eventRing) all() []Event {
	if !r.full {
		return append([]Event(nil), r.items...)
	}
	out := make([]Event, 0, len(r.items))
	out = append(out, r.items[r.next:]...)
	out = append(out, r.items[:r.next]...)
	return out
}
