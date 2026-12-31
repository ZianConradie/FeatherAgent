package gateway

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/goal"
	"github.com/featheragent/featheragent/internal/sessions"
)

var goalCounter atomic.Uint64

type goalRun struct {
	state            goal.State
	gen              uint64
	judging          bool
	judgeCancel      context.CancelFunc
	baseSystemPrompt string
	basePromptSet    bool
	judgeUsage       judgeUsageTotals
}

// judgeUsageTotals is the cumulative session judge usage applied to a goal.
// Deltas are computed from this cumulative baseline under entry.mu so an
// overlapping stale judge cannot count the same provider calls twice.
type judgeUsageTotals struct {
	calls        int64
	tokens       int64
	input        int64
	output       int64
	cached       int64
	cost         float64
	unknownCalls int64
}

func (g *Gateway) judgeUsageSnapshot(e *entry) judgeUsageTotals {
	if e.session.Usage == nil {
		return judgeUsageTotals{}
	}
	t := e.session.Usage.Snapshot(time.Now().UTC()).Session
	return judgeUsageTotals{
		calls:        t.JudgeCalls,
		tokens:       t.JudgeTokens,
		input:        t.JudgeInputTokens,
		output:       t.JudgeOutputTokens,
		cached:       t.JudgeCachedTokens,
		cost:         t.JudgeCostUSD,
		unknownCalls: t.JudgeCostUnknownCalls,
	}
}

func (u judgeUsageTotals) delta(prev judgeUsageTotals) (judgeUsageTotals, bool) {
	if u.calls < prev.calls {
		return judgeUsageTotals{}, false
	}
	d := judgeUsageTotals{
		calls:        u.calls - prev.calls,
		tokens:       u.tokens - prev.tokens,
		input:        u.input - prev.input,
		output:       u.output - prev.output,
		cached:       u.cached - prev.cached,
		cost:         u.cost - prev.cost,
		unknownCalls: u.unknownCalls - prev.unknownCalls,
	}
	if d.calls < 0 {
		d.calls = 0
	}
	if d.calls == 0 {
		return judgeUsageTotals{}, false
	}
	return d, true
}

type judgeParams struct {
	id        string
	gen       uint64
	round     int
	objective string
	report    string
	model     string
	effort    string
	maxOutput int
	maxRounds int
	retryBase time.Duration
	timeout   time.Duration
	provider  agent.Provider
}

func cloneTimePointer(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	copy := *t
	return &copy
}

func goalView(state goal.State, now time.Time) GoalView {
	state.Recompute()
	elapsedEnd := now
	if state.CompletedAt != nil {
		elapsedEnd = *state.CompletedAt
	}
	elapsed := int64(elapsedEnd.Sub(state.StartedAt) / time.Second)
	if elapsed < 0 {
		elapsed = 0
	}
	judging := make([]goal.JudgeRecord, len(state.Judging))
	for i, record := range state.Judging {
		judging[i] = record
		if record.Verdict != nil {
			v := *record.Verdict
			judging[i].Verdict = &v
		}
	}
	return GoalView{
		ID:                 state.ID,
		Objective:          state.Objective,
		EffectiveObjective: state.Effective,
		Amendments:         append([]goal.Amendment(nil), state.Amendments...),
		Status:             state.Status,
		JudgeModel:         state.JudgeModel,
		Rounds:             state.Rounds,
		MaxRounds:          state.MaxRounds,
		StartedAt:          state.StartedAt,
		UpdatedAt:          state.UpdatedAt,
		CompletedAt:        cloneTimePointer(state.CompletedAt),
		ElapsedSeconds:     elapsed,
		LastReport:         state.LastReport,
		Feedback:           state.LastFeedback,
		Judging:            judging,
		JudgingCostUSD:     state.JudgingCostUSD,
		JudgingCostKnown:   state.JudgingCostKnown,
		JudgingTokens:      state.JudgingTokens,
		JudgingCalls:       state.JudgingCalls,
		PausedReason:       state.PausedReason,
		Notice:             state.Notice,
	}
}

func loadGoalState(store *sessions.Store, sessionID string) (goal.State, bool, error) {
	if store == nil {
		return goal.State{}, false, nil
	}
	session, err := store.Load(sessionID)
	if err != nil {
		return goal.State{}, false, err
	}
	for i := len(session.Records) - 1; i >= 0; i-- {
		r := session.Records[i]
		if r.Type != "goal_state" {
			continue
		}
		if strings.TrimSpace(r.Content) == "" {
			return goal.State{}, false, errors.New("goal state record is empty")
		}
		var state goal.State
		if err := json.Unmarshal([]byte(r.Content), &state); err != nil {
			return goal.State{}, false, fmt.Errorf("decode goal state: %w", err)
		}
		if state.ID == "" {
			return goal.State{}, false, errors.New("goal state record is missing goal identity")
		}
		state.Recompute()
		return state, true, nil
	}
	return goal.State{}, false, nil
}

func goalBlocksQueue(e *entry) bool {
	return e.goal != nil && e.goal.state.BlocksQueue()
}

func (g *Gateway) persistGoalStateLocked(e *entry) error {
	if e.goal == nil || e.session.Store == nil {
		return nil
	}
	data, err := json.Marshal(e.goal.state)
	if err != nil {
		return fmt.Errorf("encode goal state: %w", err)
	}
	record := redactSessionRecord(sessions.Record{Type: "goal_state", Content: string(data), At: time.Now().UTC()}, e.redact)
	if err := e.session.Store.Append(e.session.Session.ID, record); err != nil {
		return fmt.Errorf("persist goal state: %w", err)
	}
	return nil
}

func (g *Gateway) persistGoalVerdictLocked(e *entry, round int, report string, verdict *goal.Verdict, accepted bool, judgeErr string) error {
	if e.session.Store == nil {
		return nil
	}
	goalID := ""
	if e.goal != nil {
		goalID = e.goal.state.ID
	}
	payload := struct {
		GoalID   string        `json:"goal_id,omitempty"`
		Round    int           `json:"round"`
		Report   string        `json:"report,omitempty"`
		Verdict  *goal.Verdict `json:"verdict,omitempty"`
		Accepted bool          `json:"accepted,omitempty"`
		Error    string        `json:"error,omitempty"`
	}{GoalID: goalID, Round: round, Report: report, Verdict: verdict, Accepted: accepted, Error: judgeErr}
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode goal verdict: %w", err)
	}
	record := redactSessionRecord(sessions.Record{Type: "goal_verdict", Content: string(data), At: time.Now().UTC()}, e.redact)
	if err := e.session.Store.Append(e.session.Session.ID, record); err != nil {
		return fmt.Errorf("persist goal verdict: %w", err)
	}
	return nil
}

func (g *Gateway) publishGoalLocked(e *entry, action string, update GoalUpdate) {
	if e.goal == nil {
		return
	}
	now := time.Now().UTC()
	view := goalView(e.goal.state, now)
	update.Action = action
	update.Goal = view
	update.Goal = redactGoalView(update.Goal, e.redact)
	update.Report = redactText(update.Report, e.redact)
	update.Error = redactText(update.Error, e.redact)
	update.Notice = redactText(update.Notice, e.redact)
	if update.Verdict != nil {
		v := *update.Verdict
		v.Feedback = redactText(v.Feedback, e.redact)
		update.Verdict = &v
	}
	e.sequence++
	ev := Event{SessionID: e.session.Session.ID, Sequence: e.sequence, Goal: &update}
	e.replay.add(ev, g.replayLimit)
	for _, sub := range e.subscribers {
		if sub.closed {
			continue
		}
		select {
		case sub.ch <- ev:
		default:
			sub.closed = true
			delete(e.subscribers, sub.id)
			close(sub.ch)
			close(sub.done)
		}
	}
}

func (g *Gateway) updateGoalPromptLocked(e *entry) {
	if e.goal == nil {
		return
	}
	if !e.goal.basePromptSet {
		e.goal.baseSystemPrompt = e.session.Agent.SystemPrompt
		e.goal.basePromptSet = true
	}
	e.session.Agent.SystemPrompt = strings.TrimRight(e.goal.baseSystemPrompt, "\n") + "\n\n" + goal.ObjectiveGuidance(e.goal.state)
}

func (g *Gateway) restoreGoalPromptLocked(e *entry) {
	if e.goal == nil || !e.goal.basePromptSet {
		return
	}
	e.session.Agent.SystemPrompt = e.goal.baseSystemPrompt
}

func (g *Gateway) resumeQueueAfterGoalLocked(e *entry) {
	if e.active == nil && !e.queuePaused {
		g.scheduleQueueLocked(e)
	}
}

func (g *Gateway) pauseGoalLocked(e *entry, reason, notice string) {
	if e.goal == nil {
		return
	}
	e.goal.state.Status = goal.StatusPaused
	e.goal.state.PausedReason = reason
	e.goal.state.Notice = notice
	e.goal.state.CompletedAt = nil
	e.goal.state.UpdatedAt = time.Now().UTC()
	if e.goal.judgeCancel != nil {
		e.goal.judgeCancel()
		e.goal.judgeCancel = nil
	}
	e.goal.judging = false
	e.goal.gen++
	g.restoreGoalPromptLocked(e)
	if err := g.persistGoalStateLocked(e); err != nil {
		e.goal.state.Notice = strings.TrimSpace(notice + " Persistence failed: " + err.Error())
		notice = e.goal.state.Notice
	}
	g.publishGoalLocked(e, "paused", GoalUpdate{Error: reason, Notice: notice})
	g.resumeQueueAfterGoalLocked(e)
}

func newGoalID() string {
	var random [16]byte
	if _, err := rand.Read(random[:]); err == nil {
		return "goal-" + hex.EncodeToString(random[:])
	}
	return fmt.Sprintf("goal-%d-%d", time.Now().UTC().UnixNano(), goalCounter.Add(1))
}

func (g *Gateway) goalPersistFailureLocked(e *entry, round int, report string, err error) {
	if e.goal == nil {
		return
	}
	reason := "goal persistence failed: " + err.Error()
	notice := "Goal paused because goal state could not be persisted. State and last report were preserved."
	e.goal.state.Status = goal.StatusPaused
	e.goal.state.PausedReason = reason
	e.goal.state.Notice = notice
	e.goal.state.CompletedAt = nil
	e.goal.state.UpdatedAt = time.Now().UTC()
	e.goal.gen++
	g.restoreGoalPromptLocked(e)
	g.publishGoalLocked(e, "paused", GoalUpdate{Round: round, Report: report, Error: reason, Notice: notice})
	g.resumeQueueAfterGoalLocked(e)
}

func (g *Gateway) startGoalTurnLocked(e *entry, input string) error {
	if e.compacting {
		return ErrBusy
	}
	g.updateGoalPromptLocked(e)
	_, _, err := g.startTurnLocked(e, input, nil, nil, true)
	return err
}

func (g *Gateway) startGoalContinuationLocked(e *entry, round int, feedback string) error {
	if e.goal == nil {
		return errors.New("goal state unavailable")
	}
	guidance := goal.FeedbackGuidance(round, feedback, e.goal.state.Effective)
	select {
	case e.steering <- guidance:
	default:
		return errors.New("goal guidance queue is full")
	}
	if err := g.startGoalTurnLocked(e, ""); err != nil {
		// Drop the preloaded guidance if the turn was not admitted.
		select {
		case <-e.steering:
		default:
		}
		return err
	}
	return nil
}

// StartGoal starts `/goal <objective>` for a session. The main agent runs the
// objective through the normal runtime; completion is intercepted by the judge.
func (g *Gateway) StartGoal(ctx context.Context, id, objective string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	objective = strings.TrimSpace(objective)
	if objective == "" {
		return errors.New("goal objective must not be empty")
	}
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return ErrClosed
	}
	e := g.sessions[id]
	if e == nil {
		g.mu.Unlock()
		return ErrNotFound
	}
	e.mu.Lock()
	g.mu.Unlock()
	defer e.mu.Unlock()
	if e.closing || e.closed {
		return ErrClosed
	}
	if e.compacting {
		return ErrBusy
	}
	if e.permissionsRestartRequired {
		return ErrPermissionRestartRequired
	}
	if e.goal != nil && (e.goal.state.Status == goal.StatusActive || e.goal.state.Status == goal.StatusJudging) {
		return errors.New("goal mode is already active")
	}
	if e.active != nil || len(e.queue.Snapshot()) > 0 {
		return ErrBusy
	}
	now := time.Now().UTC()
	judgeModel := e.session.Agent.JudgeModel
	if strings.TrimSpace(judgeModel) == "" {
		judgeModel = e.session.Agent.Model
	}
	maxRounds := e.session.Agent.GoalMaxRounds
	if maxRounds < 0 {
		maxRounds = 0
	}
	goalID := newGoalID()
	state := goal.New(goalID, objective, judgeModel, maxRounds, now)
	baseJudgeUsage := g.judgeUsageSnapshot(e)
	e.goal = &goalRun{state: state, gen: 1, baseSystemPrompt: e.session.Agent.SystemPrompt, basePromptSet: true, judgeUsage: baseJudgeUsage}
	if err := g.persistGoalStateLocked(e); err != nil {
		e.goal = nil
		return err
	}
	g.publishGoalLocked(e, "started", GoalUpdate{})
	if err := g.startGoalTurnLocked(e, objective); err != nil {
		e.goal.state.Status = goal.StatusStopped
		e.goal.state.PausedReason = err.Error()
		e.goal.state.UpdatedAt = time.Now().UTC()
		g.restoreGoalPromptLocked(e)
		if persistErr := g.persistGoalStateLocked(e); persistErr != nil {
			err = errors.Join(err, persistErr)
		}
		g.publishGoalLocked(e, "paused", GoalUpdate{Error: err.Error(), Notice: "Goal could not start."})
		return err
	}
	return nil
}

// StopGoal disables goal mode without cancelling the active main-agent turn.
// If the session is idle (for example while judging), queued work may resume.
func (g *Gateway) StopGoal(id string) error {
	e, err := g.lockSession(id)
	if err != nil {
		return err
	}
	defer e.mu.Unlock()
	if e.closing || e.closed {
		return ErrClosed
	}
	if e.goal == nil || e.goal.state.Terminal() {
		return nil
	}
	now := time.Now().UTC()
	if e.goal.judgeCancel != nil {
		e.goal.judgeCancel()
		e.goal.judgeCancel = nil
	}
	e.goal.judging = false
	e.goal.gen++
	e.goal.state.Status = goal.StatusStopped
	e.goal.state.Notice = "Goal mode stopped."
	e.goal.state.UpdatedAt = now
	e.goal.state.CompletedAt = &now
	g.restoreGoalPromptLocked(e)
	err = g.persistGoalStateLocked(e)
	g.publishGoalLocked(e, "stopped", GoalUpdate{Notice: e.goal.state.Notice})
	if e.active == nil && !e.queuePaused {
		g.scheduleQueueLocked(e)
	}
	return err
}

// GoalStatus returns the latest goal state for a session, or nil when no goal
// has been started in that session.
func (g *Gateway) GoalStatus(id string) (*GoalView, error) {
	e, err := g.lockSession(id)
	if err != nil {
		return nil, err
	}
	defer e.mu.Unlock()
	if e.closing || e.closed {
		return nil, ErrClosed
	}
	if e.goal == nil {
		return nil, nil
	}
	view := goalView(e.goal.state, time.Now().UTC())
	view = redactGoalView(view, e.redact)
	return &view, nil
}

// goalTurnFinished is called by finishTurn while entry.mu is held. It reports
// whether the finished turn belongs to an active goal and should be judged.
func (g *Gateway) goalTurnFinished(e *entry, t *turn, result agent.Result) bool {
	if !t.goal || e.goal == nil || e.goal.state.Status != goal.StatusActive {
		return false
	}
	if result.Err != nil || e.closing || e.closed || e.permissionsRestartRequired {
		if result.Err != nil && !e.closing && !e.closed && !e.permissionsRestartRequired {
			reason := "main agent turn failed: " + result.Err.Error()
			g.pauseGoalLocked(e, reason, "Goal paused because the main agent turn failed. State and last report were preserved.")
		} else if e.goal.state.Status == goal.StatusActive {
			e.goal.state.Status = goal.StatusPaused
			e.goal.state.PausedReason = "goal execution interrupted"
			e.goal.state.UpdatedAt = time.Now().UTC()
			e.goal.gen++
			g.restoreGoalPromptLocked(e)
			if err := g.persistGoalStateLocked(e); err != nil {
				e.goal.state.Notice = strings.TrimSpace(e.goal.state.Notice + " Persistence failed: " + err.Error())
			}
			if !e.closing && !e.closed {
				g.publishGoalLocked(e, "paused", GoalUpdate{Error: e.goal.state.PausedReason, Notice: e.goal.state.Notice})
			}
		}
		return true
	}
	report := result.Text
	now := time.Now().UTC()
	e.goal.state.LastReport = report
	e.goal.state.Rounds++
	e.goal.state.Status = goal.StatusJudging
	e.goal.state.UpdatedAt = now
	e.goal.state.Notice = ""
	e.goal.gen++
	gen := e.goal.gen
	judgeCtx, cancel := context.WithCancel(context.Background())
	e.goal.judgeCancel = cancel
	e.goal.judging = true
	round := e.goal.state.Rounds
	if err := g.persistGoalStateLocked(e); err != nil {
		cancel()
		e.goal.judgeCancel = nil
		e.goal.judging = false
		g.pauseGoalLocked(e, "goal persistence failed: "+err.Error(), "Goal paused because judging state could not be persisted.")
		return true
	}
	g.publishGoalLocked(e, "judging", GoalUpdate{Round: round, Report: report})

	provider := e.session.Agent.JudgeProvider
	if provider == nil {
		provider = e.session.Agent.Provider
	}
	params := judgeParams{
		id:        e.goal.state.ID,
		gen:       gen,
		round:     round,
		objective: e.goal.state.Effective,
		report:    report,
		model:     e.goal.state.JudgeModel,
		effort:    e.session.Agent.JudgeEffort,
		maxOutput: e.session.Agent.JudgeMaxOutputTokens,
		maxRounds: e.goal.state.MaxRounds,
		retryBase: e.session.Agent.RetryBase,
		timeout:   e.session.Agent.JudgeTimeout,
		provider:  provider,
	}
	go g.runJudge(e, judgeCtx, params)
	return true
}

func (g *Gateway) runJudge(e *entry, ctx context.Context, params judgeParams) {
	verdict, judgeErr := goal.Judge(ctx, goal.JudgeOptions{
		Provider:  params.provider,
		Model:     params.model,
		Effort:    params.effort,
		MaxOutput: params.maxOutput,
		RetryBase: params.retryBase,
		Timeout:   params.timeout,
	}, params.objective, params.report)

	afterUsage := g.judgeUsageSnapshot(e)

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing || e.closed || e.goal == nil || e.goal.state.ID != params.id {
		return
	}
	usageDelta, hasUsage := afterUsage.delta(e.goal.judgeUsage)
	if hasUsage {
		e.goal.judgeUsage = afterUsage
	}
	deltaCalls := usageDelta.calls
	deltaTokens := usageDelta.tokens
	deltaCost := usageDelta.cost
	deltaInput := usageDelta.input
	deltaOutput := usageDelta.output
	deltaCached := usageDelta.cached
	costKnown := hasUsage && usageDelta.unknownCalls == 0

	if e.goal.gen != params.gen || e.goal.state.Status != goal.StatusJudging {
		// The verdict is stale (for example steering or stopping changed the
		// lifecycle while the judge was running). Never apply it, but account for
		// any judging usage already recorded for the same goal.
		if hasUsage && deltaCalls > 0 {
			e.applyJudgeUsageLocked(deltaCalls, deltaTokens, deltaCost, costKnown)
			if err := g.persistGoalStateLocked(e); err != nil {
				if e.goal.state.Terminal() {
					e.goal.state.Notice = strings.TrimSpace(e.goal.state.Notice + " Persistence failed: " + err.Error())
				} else {
					g.goalPersistFailureLocked(e, params.round, params.report, err)
				}
			}
		}
		return
	}
	e.goal.judging = false
	e.goal.judgeCancel = nil
	now := time.Now().UTC()
	record := goal.JudgeRecord{
		Round:        params.round,
		Report:       params.report,
		Model:        params.model,
		At:           now,
		InputTokens:  int(deltaInput),
		OutputTokens: int(deltaOutput),
		CachedTokens: int(deltaCached),
		Calls:        deltaCalls,
		CostUSD:      deltaCost,
		CostKnown:    costKnown,
	}
	if judgeErr != nil {
		record.Error = judgeErr.Error()
		e.goal.state.Judging = append(e.goal.state.Judging, record)
		if deltaCalls > 0 {
			e.applyJudgeUsageLocked(deltaCalls, deltaTokens, deltaCost, costKnown)
		}
		reason := "judge failed: " + judgeErr.Error()
		notice := "Goal paused: a valid judge verdict could not be obtained. State and last report were preserved; use /goal stop to leave goal mode or start a new goal to continue."
		e.goal.state.LastFeedback = ""
		e.goal.state.UpdatedAt = now
		e.goal.state.Status = goal.StatusPaused
		e.goal.state.PausedReason = reason
		e.goal.state.Notice = notice
		e.goal.gen++
		g.restoreGoalPromptLocked(e)
		persistErr := errors.Join(g.persistGoalStateLocked(e), g.persistGoalVerdictLocked(e, params.round, params.report, nil, false, record.Error))
		if persistErr != nil {
			e.goal.state.PausedReason = reason + "; persistence failed: " + persistErr.Error()
			e.goal.state.Notice = strings.TrimSpace(notice + " Persistence failed: " + persistErr.Error())
		}
		g.publishGoalLocked(e, "paused", GoalUpdate{Round: params.round, Report: params.report, Error: reason, Notice: e.goal.state.Notice})
		g.resumeQueueAfterGoalLocked(e)
		return
	}

	v := verdict
	record.Verdict = &v
	record.Accepted = v.Completed
	e.goal.state.Judging = append(e.goal.state.Judging, record)
	e.goal.state.LastFeedback = v.Feedback
	if deltaCalls > 0 {
		e.applyJudgeUsageLocked(deltaCalls, deltaTokens, deltaCost, costKnown)
	}
	e.goal.state.UpdatedAt = now
	if err := g.persistGoalVerdictLocked(e, params.round, params.report, &v, v.Completed, ""); err != nil {
		g.goalPersistFailureLocked(e, params.round, params.report, err)
		return
	}

	if v.Completed {
		e.goal.state.Status = goal.StatusCompleted
		e.goal.state.CompletedAt = &now
		e.goal.state.PausedReason = ""
		e.goal.state.Notice = "Goal completed."
		e.goal.gen++
		g.restoreGoalPromptLocked(e)
		if err := g.persistGoalStateLocked(e); err != nil {
			g.goalPersistFailureLocked(e, params.round, params.report, err)
			return
		}
		g.publishGoalLocked(e, "completed", GoalUpdate{Round: params.round, Report: params.report, Verdict: &v, Notice: e.goal.state.Notice})
		if e.active == nil && !e.queuePaused {
			g.scheduleQueueLocked(e)
		}
		return
	}

	if params.maxRounds > 0 && e.goal.state.Rounds >= params.maxRounds {
		e.goal.state.Status = goal.StatusIncomplete
		e.goal.state.CompletedAt = &now
		e.goal.state.PausedReason = ""
		e.goal.state.Notice = fmt.Sprintf("Goal marked incomplete: maximum judging rounds (%d) reached. Start a new goal to continue.", params.maxRounds)
		e.goal.gen++
		g.restoreGoalPromptLocked(e)
		if err := g.persistGoalStateLocked(e); err != nil {
			g.goalPersistFailureLocked(e, params.round, params.report, err)
			return
		}
		g.publishGoalLocked(e, "incomplete", GoalUpdate{Round: params.round, Report: params.report, Verdict: &v, Notice: e.goal.state.Notice})
		if e.active == nil && !e.queuePaused {
			g.scheduleQueueLocked(e)
		}
		return
	}

	e.goal.state.Status = goal.StatusActive
	e.goal.state.Notice = "Judge rejected the final report; continuing."
	if err := g.persistGoalStateLocked(e); err != nil {
		g.goalPersistFailureLocked(e, params.round, params.report, err)
		return
	}
	g.publishGoalLocked(e, "rejected", GoalUpdate{Round: params.round, Report: params.report, Verdict: &v, Notice: e.goal.state.Notice})
	if err := g.startGoalContinuationLocked(e, params.round, v.Feedback); err != nil {
		reason := "could not continue goal: " + err.Error()
		e.goal.state.Status = goal.StatusPaused
		e.goal.state.PausedReason = reason
		e.goal.state.Notice = "Goal paused because continuation could not start. State and last report were preserved."
		e.goal.state.UpdatedAt = time.Now().UTC()
		e.goal.gen++
		g.restoreGoalPromptLocked(e)
		if persistErr := g.persistGoalStateLocked(e); persistErr != nil {
			e.goal.state.PausedReason = reason + "; persistence failed: " + persistErr.Error()
			e.goal.state.Notice = strings.TrimSpace(e.goal.state.Notice + " Persistence failed: " + persistErr.Error())
		}
		g.publishGoalLocked(e, "paused", GoalUpdate{Error: reason, Notice: e.goal.state.Notice})
		g.resumeQueueAfterGoalLocked(e)
	}
}

func (e *entry) applyJudgeUsageLocked(calls, tokens int64, cost float64, costKnown bool) {
	if e.goal == nil {
		return
	}
	if calls > 0 {
		if e.goal.state.JudgingCalls == 0 {
			e.goal.state.JudgingCostKnown = costKnown
		} else {
			e.goal.state.JudgingCostKnown = e.goal.state.JudgingCostKnown && costKnown
		}
	}
	e.goal.state.JudgingCalls += calls
	e.goal.state.JudgingTokens += tokens
	e.goal.state.JudgingCostUSD += cost
}

// steerGoalLocked amends the effective objective for an active or judging goal.
func (g *Gateway) steerGoalLocked(e *entry, text string) error {
	if e.goal == nil {
		return nil
	}
	now := time.Now().UTC()
	text = strings.TrimSpace(text)
	if text == "" {
		return errors.New("steering guidance must not be empty")
	}
	if e.compacting {
		return ErrBusy
	}
	if len(e.steering) >= cap(e.steering) {
		return errors.New("session steering queue is full")
	}
	switch e.goal.state.Status {
	case goal.StatusActive:
		if e.active == nil {
			return ErrBusy
		}
		prevAmendments := append([]goal.Amendment(nil), e.goal.state.Amendments...)
		prevEffective := e.goal.state.Effective
		e.goal.state.Amend(text, now)
		g.updateGoalPromptLocked(e)
		if err := g.persistGoalStateLocked(e); err != nil {
			e.goal.state.Amendments = prevAmendments
			e.goal.state.Effective = prevEffective
			g.updateGoalPromptLocked(e)
			return err
		}
		select {
		case e.steering <- text:
		default:
			// Capacity was checked under the same lock and only this thread
			// sends, so this is defensive; roll back the in-memory amendment.
			e.goal.state.Amendments = prevAmendments
			e.goal.state.Effective = prevEffective
			g.updateGoalPromptLocked(e)
			return errors.New("session steering queue is full")
		}
		g.publishGoalLocked(e, "amended", GoalUpdate{})
		return nil
	case goal.StatusJudging:
		// Invalidate the pending verdict so a stale judge result can never
		// continue or terminate the amended goal.
		if e.goal.judgeCancel != nil {
			e.goal.judgeCancel()
			e.goal.judgeCancel = nil
		}
		e.goal.judging = false
		e.goal.gen++
		e.goal.state.Amend(text, now)
		e.goal.state.Status = goal.StatusActive
		e.goal.state.Notice = ""
		e.goal.state.UpdatedAt = now
		g.updateGoalPromptLocked(e)
		if err := g.persistGoalStateLocked(e); err != nil {
			g.pauseGoalLocked(e, "goal persistence failed: "+err.Error(), "Goal paused because the steering amendment could not be persisted.")
			return err
		}
		g.publishGoalLocked(e, "amended", GoalUpdate{})
		select {
		case e.steering <- text:
		default:
			g.pauseGoalLocked(e, "session steering queue is full", "Goal paused because steering guidance could not be queued.")
			return errors.New("session steering queue is full")
		}
		if err := g.startGoalTurnLocked(e, ""); err != nil {
			select {
			case <-e.steering:
			default:
			}
			reason := "could not start steering continuation: " + err.Error()
			g.pauseGoalLocked(e, reason, "Goal paused because steering continuation could not start.")
			return err
		}
		return nil
	}
	return nil
}
