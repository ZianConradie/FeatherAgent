package gateway

import (
	"encoding/json"
	"fmt"
	"sync/atomic"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/goal"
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
	Goal         *GoalUpdate         `json:"goal,omitempty"`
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

// GoalView is the client-facing snapshot of persistent goal mode state.
type GoalView struct {
	ID                 string             `json:"id"`
	Objective          string             `json:"objective"`
	EffectiveObjective string             `json:"effective_objective"`
	Amendments         []goal.Amendment   `json:"amendments,omitempty"`
	Status             goal.Status        `json:"status"`
	JudgeModel         string             `json:"judge_model,omitempty"`
	Rounds             int                `json:"rounds"`
	MaxRounds          int                `json:"max_rounds"`
	StartedAt          time.Time          `json:"started_at"`
	UpdatedAt          time.Time          `json:"updated_at"`
	CompletedAt        *time.Time         `json:"completed_at,omitempty"`
	ElapsedSeconds     int64              `json:"elapsed_seconds"`
	LastReport         string             `json:"last_report,omitempty"`
	Feedback           string             `json:"feedback,omitempty"`
	Judging            []goal.JudgeRecord `json:"judging,omitempty"`
	JudgingCostUSD     float64            `json:"judging_cost_usd"`
	JudgingCostKnown   bool               `json:"judging_cost_known"`
	JudgingTokens      int64              `json:"judging_tokens"`
	JudgingCalls       int64              `json:"judging_calls"`
	PausedReason       string             `json:"paused_reason,omitempty"`
	Notice             string             `json:"notice,omitempty"`
}

// GoalUpdate is an incremental goal status or judge verdict event.
type GoalUpdate struct {
	Action  string        `json:"action"`
	Goal    GoalView      `json:"goal"`
	Round   int           `json:"round,omitempty"`
	Report  string        `json:"report,omitempty"`
	Verdict *goal.Verdict `json:"verdict,omitempty"`
	Error   string        `json:"error,omitempty"`
	Notice  string        `json:"notice,omitempty"`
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
	Arguments string                 `json:"arguments,omitempty"`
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
	ActiveTurnID     string            `json:"active_turn_id,omitempty"`
	ExecutionState   ExecutionState    `json:"execution_state"`
	ActiveStreamText string            `json:"active_stream_text,omitempty"`
	MCP              []mcp.Status      `json:"mcp,omitempty"`
	ContextUsage     ContextUsage      `json:"context_usage"`
	Subagents        []SubagentView    `json:"subagents,omitempty"`
	Configuration    *ConfigView       `json:"configuration,omitempty"`
	Interactions     []Interaction     `json:"interactions,omitempty"`
	Session          sessions.Metadata `json:"session"`
	Messages         []agent.Message   `json:"messages"`
	Sequence         uint64            `json:"sequence"`
	Queue            QueueState        `json:"queue"`
	SideQuestions    []SideQuestion    `json:"side_questions,omitempty"`
	Goal             *GoalView         `json:"goal,omitempty"`
	Todo             *tools.TodoState  `json:"todo,omitempty"`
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

const replayByteBudget = 16 << 20

type replayEntry struct {
	event Event
	size  int
}

type eventRing struct {
	items []replayEntry
	bytes int
}

func (r *eventRing) add(e Event, capacity int) {
	if capacity <= 0 {
		*r = eventRing{}
		return
	}

	data, err := json.Marshal(e)
	size := len(data) + 512
	if err != nil || size > replayByteBudget {
		*r = eventRing{}
		return
	}

	for len(r.items) > 0 &&
		(len(r.items) >= capacity || r.bytes+size > replayByteBudget) {
		r.bytes -= r.items[0].size
		r.items[0] = replayEntry{}
		r.items = r.items[1:]
	}

	r.items = append(r.items, replayEntry{event: e, size: size})
	r.bytes += size
}

func (r *eventRing) missed(after, latest uint64) bool {
	if after >= latest {
		return false
	}
	return len(r.items) == 0 ||
		after < r.items[0].event.Sequence-1
}

func (r *eventRing) all() []Event {
	out := make([]Event, 0, len(r.items))
	for _, item := range r.items {
		out = append(out, item.event)
	}
	return out
}
