package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/goal"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/usage"
)

var goalCounter atomic.Uint64

type goalRun struct {
	state            goal.State
	gen              uint64
	judging          bool
	judgeCancel      context.CancelFunc
	baseSystemPrompt string
}

type judgeParams struct {
	id          string
	gen         uint64
	round       int
	objective   string
	report      string
	model       string
	effort      string
	maxOutput   int
	maxRounds   int
	retryBase   time.Duration
	timeout     time.Duration
	provider    agent.Provider
	usageBefore usage.Totals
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
		CompletedAt:        state.CompletedAt,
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

func loadGoalState(store *sessions.Store, sessionID string) (goal.State, bool) {
	if store == nil {
		return goal.State{}, false
	}
	session, err := store.Load(sessionID)
	if err != nil {
		return goal.State{}, false
	}
	for i := len(session.Records) - 1; i >= 0; i-- {
		r := session.Records[i]
		if r.Type != "goal_state" || strings.TrimSpace(r.Content) == "" {
			continue
		}
		var state goal.State
		if err := json.Unmarshal([]byte(r.Content), &state); err != nil || state.ID == "" {
			continue
		}
		state.Recompute()
		return state, true
	}
	return goal.State{}, false
}

func goalBlocksQueue(e *entry) bool {
	return e.goal != nil && e.goal.state.BlocksQueue()
}

func (g *Gateway) persistGoalStateLocked(e *entry) {
	if e.goal == nil || e.session.Store == nil {
		return
	}
	data, err := json.Marshal(e.goal.state)
	if err != nil {
		return
	}
	_ = e.session.Store.Append(e.session.Session.ID, sessions.Record{Type: "goal_state", Content: string(data), At: time.Now().UTC()})
}

func (g *Gateway) persistGoalVerdictLocked(e *entry, round int, report string, verdict *goal.Verdict, accepted bool, judgeErr string) {
	if e.session.Store == nil {
		return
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
		return
	}
	_ = e.session.Store.Append(e.session.Session.ID, sessions.Record{Type: "goal_verdict", Content: string(data), At: time.Now().UTC()})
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
	if e.goal.baseSystemPrompt == "" {
		e.goal.baseSystemPrompt = e.session.Agent.SystemPrompt
	}
	e.session.Agent.SystemPrompt = strings.TrimRight(e.goal.baseSystemPrompt, "\n") + "\n\n" + goal.ObjectiveGuidance(e.goal.state)
}

func (g *Gateway) restoreGoalPromptLocked(e *entry) {
	if e.goal == nil || e.goal.baseSystemPrompt == "" {
		return
	}
	e.session.Agent.SystemPrompt = e.goal.baseSystemPrompt
}

func (g *Gateway) pauseGoalLocked(e *entry, reason, notice string) {
	if e.goal == nil {
		return
	}
	e.goal.state.Status = goal.StatusPaused
	e.goal.state.PausedReason = reason
	e.goal.state.Notice = notice
	e.goal.state.UpdatedAt = time.Now().UTC()
	if e.goal.judgeCancel != nil {
		e.goal.judgeCancel()
		e.goal.judgeCancel = nil
	}
	e.goal.judging = false
	e.goal.gen++
	g.restoreGoalPromptLocked(e)
	g.persistGoalStateLocked(e)
	g.publishGoalLocked(e, "paused", GoalUpdate{Error: reason, Notice: notice})
}

func (g *Gateway) startGoalTurnLocked(e *entry, input string) error {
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
	goalID := fmt.Sprintf("goal-%d", goalCounter.Add(1))
	state := goal.New(goalID, objective, judgeModel, maxRounds, now)
	e.goal = &goalRun{state: state, gen: 1, baseSystemPrompt: e.session.Agent.SystemPrompt}
	g.persistGoalStateLocked(e)
	g.publishGoalLocked(e, "started", GoalUpdate{})
	if err := g.startGoalTurnLocked(e, objective); err != nil {
		e.goal.state.Status = goal.StatusStopped
		e.goal.state.PausedReason = err.Error()
		e.goal.state.UpdatedAt = time.Now().UTC()
		g.restoreGoalPromptLocked(e)
		g.persistGoalStateLocked(e)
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
	g.persistGoalStateLocked(e)
	g.publishGoalLocked(e, "stopped", GoalUpdate{Notice: e.goal.state.Notice})
	if e.active == nil && !e.queuePaused {
		g.scheduleQueueLocked(e)
	}
	return nil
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
		if !e.closing && !e.closed && !e.permissionsRestartRequired {
			reason := "main agent turn failed: " + result.Err.Error()
			g.pauseGoalLocked(e, reason, "Goal paused because the main agent turn failed. State and last report were preserved.")
		} else if e.goal.state.Status == goal.StatusActive {
			e.goal.state.Status = goal.StatusPaused
			e.goal.state.PausedReason = "goal execution interrupted"
			e.goal.state.UpdatedAt = time.Now().UTC()
			e.goal.gen++
			g.restoreGoalPromptLocked(e)
			g.persistGoalStateLocked(e)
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
	g.persistGoalStateLocked(e)
	g.publishGoalLocked(e, "judging", GoalUpdate{Round: round, Report: report})

	provider := e.session.Agent.JudgeProvider
	if provider == nil {
		provider = e.session.Agent.Provider
	}
	var before usage.Totals
	if e.session.Usage != nil {
		before = e.session.Usage.Snapshot(time.Now()).Session
	}
	params := judgeParams{
		id:          e.goal.state.ID,
		gen:         gen,
		round:       round,
		objective:   e.goal.state.Effective,
		report:      report,
		model:       e.goal.state.JudgeModel,
		effort:      e.session.Agent.JudgeEffort,
		maxOutput:   e.session.Agent.JudgeMaxOutputTokens,
		maxRounds:   e.goal.state.MaxRounds,
		retryBase:   e.session.Agent.RetryBase,
		timeout:     e.session.Agent.JudgeTimeout,
		provider:    provider,
		usageBefore: before,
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

	var after usage.Totals
	if e.session.Usage != nil {
		after = e.session.Usage.Snapshot(time.Now()).Session
	}
	deltaCalls := after.JudgeCalls - params.usageBefore.JudgeCalls
	deltaTokens := after.JudgeTokens - params.usageBefore.JudgeTokens
	deltaCost := after.JudgeCostUSD - params.usageBefore.JudgeCostUSD
	deltaInput := after.JudgeInputTokens - params.usageBefore.JudgeInputTokens
	deltaOutput := after.JudgeOutputTokens - params.usageBefore.JudgeOutputTokens
	deltaCached := after.JudgeCachedTokens - params.usageBefore.JudgeCachedTokens
	costKnown := deltaCalls > 0 && after.JudgeCostUnknownCalls == params.usageBefore.JudgeCostUnknownCalls

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.goal == nil || e.goal.state.ID != params.id || e.goal.gen != params.gen || e.goal.state.Status != goal.StatusJudging {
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
		e.applyJudgeUsageLocked(deltaCalls, deltaTokens, deltaCost, costKnown)
		reason := "judge failed: " + judgeErr.Error()
		notice := "Goal paused: a valid judge verdict could not be obtained. State and last report were preserved; use /goal stop to leave goal mode or start a new goal to continue."
		e.goal.state.LastFeedback = ""
		e.goal.state.UpdatedAt = now
		e.goal.state.Status = goal.StatusPaused
		e.goal.state.PausedReason = reason
		e.goal.state.Notice = notice
		e.goal.gen++
		g.restoreGoalPromptLocked(e)
		g.persistGoalStateLocked(e)
		g.persistGoalVerdictLocked(e, params.round, params.report, nil, false, record.Error)
		g.publishGoalLocked(e, "paused", GoalUpdate{Round: params.round, Report: params.report, Error: reason, Notice: notice})
		return
	}

	v := verdict
	record.Verdict = &v
	record.Accepted = v.Completed
	e.goal.state.Judging = append(e.goal.state.Judging, record)
	e.goal.state.LastFeedback = v.Feedback
	e.applyJudgeUsageLocked(deltaCalls, deltaTokens, deltaCost, costKnown)
	e.goal.state.UpdatedAt = now
	g.persistGoalVerdictLocked(e, params.round, params.report, &v, v.Completed, "")

	if v.Completed {
		e.goal.state.Status = goal.StatusCompleted
		e.goal.state.CompletedAt = &now
		e.goal.state.PausedReason = ""
		e.goal.state.Notice = "Goal completed."
		e.goal.gen++
		g.restoreGoalPromptLocked(e)
		g.persistGoalStateLocked(e)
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
		g.persistGoalStateLocked(e)
		g.publishGoalLocked(e, "incomplete", GoalUpdate{Round: params.round, Report: params.report, Verdict: &v, Notice: e.goal.state.Notice})
		if e.active == nil && !e.queuePaused {
			g.scheduleQueueLocked(e)
		}
		return
	}

	e.goal.state.Status = goal.StatusActive
	e.goal.state.Notice = "Judge rejected the final report; continuing."
	g.persistGoalStateLocked(e)
	g.publishGoalLocked(e, "rejected", GoalUpdate{Round: params.round, Report: params.report, Verdict: &v, Notice: e.goal.state.Notice})
	if err := g.startGoalContinuationLocked(e, params.round, v.Feedback); err != nil {
		reason := "could not continue goal: " + err.Error()
		e.goal.state.Status = goal.StatusPaused
		e.goal.state.PausedReason = reason
		e.goal.state.Notice = "Goal paused because continuation could not start. State and last report were preserved."
		e.goal.state.UpdatedAt = time.Now().UTC()
		e.goal.gen++
		g.restoreGoalPromptLocked(e)
		g.persistGoalStateLocked(e)
		g.publishGoalLocked(e, "paused", GoalUpdate{Error: reason, Notice: e.goal.state.Notice})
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
	switch e.goal.state.Status {
	case goal.StatusActive:
		e.goal.state.Amend(text, now)
		g.persistGoalStateLocked(e)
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
		g.persistGoalStateLocked(e)
		g.publishGoalLocked(e, "amended", GoalUpdate{})
		select {
		case e.steering <- text:
		default:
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
