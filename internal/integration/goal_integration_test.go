package integration

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/harness/scripted"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/usage"
)

// goalTestTimeout bounds goal lifecycle waits. Each round persists session,
// archive and goal state, which can take seconds on contended native CI runners.
const goalTestTimeout = 30 * time.Second

// goalScriptedProvider is a scripted provider that returns judge verdicts
// based on the turn number and configured responses.
type goalScriptedProvider struct {
	mu        sync.Mutex
	responses []scripted.Round
	callCount int
}

var _ agent.Provider = (*goalScriptedProvider)(nil)

func (p *goalScriptedProvider) Calls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.callCount
}

func (p *goalScriptedProvider) nextRound() scripted.Round {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.callCount++
	respIdx := (p.callCount - 1) % len(p.responses)
	return p.responses[respIdx]
}

func (p *goalScriptedProvider) Stream(ctx context.Context, req agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	round := p.nextRound()
	out := make(chan agent.StreamEvent, 8)
	errs := make(chan error, 1)

	go func() {
		defer close(out)
		defer close(errs)

		// Stream chunks.
		for _, chunk := range round.Chunks {
			if chunk == "" {
				continue
			}
			select {
			case out <- agent.StreamEvent{TextDelta: chunk}:
			case <-ctx.Done():
				errs <- ctx.Err()
				return
			}
		}

		// Send finish.
		select {
		case out <- agent.StreamEvent{Finish: true}:
		case <-ctx.Done():
			errs <- ctx.Err()
			return
		}

		// Send error if any.
		if round.Err != nil {
			err := round.Err
			if round.Retryable {
				err = &agent.RetryableError{Err: err}
			}
			errs <- err
			return
		}
	}()

	return out, errs
}

// newGoalScriptedProvider creates a provider from a sequence of judge responses.
func newGoalScriptedProvider(responses ...string) *goalScriptedProvider {
	rounds := make([]scripted.Round, len(responses))
	for i, resp := range responses {
		rounds[i] = scripted.Round{
			Chunks: []string{resp},
		}
	}
	return &goalScriptedProvider{responses: rounds}
}

// TestGoalFirstRoundAcceptance tests that a goal is accepted on the first round.
func TestGoalFirstRoundAcceptance(t *testing.T) {
	g, dir := newGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}

	// Configure judge provider that accepts immediately.
	judgeProvider := newGoalScriptedProvider(`{"completed": true, "feedback": "Objective completed successfully"}`)
	s.Agent.JudgeProvider = judgeProvider
	s.Agent.JudgeModel = "judge-model"
	s.Agent.JudgeTimeout = 5 * time.Second

	// Wait for goal completion.
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	// Start a goal.
	if err := g.StartGoal(context.Background(), s.Session.ID, "Test objective"); err != nil {
		t.Fatal(err)
	}

	var completed bool
	deadline := time.After(goalTestTimeout)
	for {
		select {
		case ev := <-sub.Events:
			if ev.Goal != nil && ev.Goal.Action == "completed" {
				completed = true
				goto done
			}
		case <-deadline:
			t.Fatal("goal did not complete in time")
		}
	}
done:

	if !completed {
		t.Fatal("goal was not marked completed")
	}

	// Verify usage accounting.
	status, err := g.GoalStatus(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if status == nil {
		t.Fatal("goal status is nil")
	}
	if status.Rounds != 1 {
		t.Errorf("expected 1 round, got %d", status.Rounds)
	}
	if status.Status != "completed" {
		t.Errorf("expected status 'completed', got %q", status.Status)
	}
	if judgeProvider.Calls() < 1 {
		t.Errorf("expected at least 1 judge call, got %d", judgeProvider.Calls())
	}
}

// TestGoalMultipleRejectionsThenAcceptance tests multiple rejections followed by acceptance.
func TestGoalMultipleRejectionsThenAcceptance(t *testing.T) {
	g, dir := newGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}

	// Configure judge provider: reject twice, then accept.
	judgeProvider := newGoalScriptedProvider(
		`{"completed": false, "feedback": "Report does not fully address the objective; missing key details"}`,
		`{"completed": false, "feedback": "Still missing critical information; needs more work"}`,
		`{"completed": true, "feedback": "Objective completed successfully"}`,
	)
	s.Agent.JudgeProvider = judgeProvider
	s.Agent.JudgeModel = "judge-model"
	s.Agent.JudgeTimeout = 5 * time.Second

	// Wait for goal completion.
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	// Start a goal.
	if err := g.StartGoal(context.Background(), s.Session.ID, "Test objective"); err != nil {
		t.Fatal(err)
	}

	var completed bool
	var rejectedCount int
	deadline := time.After(goalTestTimeout)
	for {
		select {
		case ev := <-sub.Events:
			if ev.Goal != nil {
				switch ev.Goal.Action {
				case "rejected":
					rejectedCount++
				case "completed":
					completed = true
					goto done
				}
			}
		case <-deadline:
			t.Fatalf("goal did not complete in time (rejectedCount=%d, judgeCalls=%d)", rejectedCount, judgeProvider.Calls())
		}
	}
done:

	if !completed {
		t.Fatalf("goal was not marked completed (judgeCalls=%d)", judgeProvider.Calls())
	}
	if rejectedCount != 2 {
		t.Errorf("expected 2 rejections, got %d", rejectedCount)
	}

	// Verify the provider was called the expected number of times.
	if judgeProvider.Calls() != 3 {
		t.Errorf("expected 3 judge calls, got %d", judgeProvider.Calls())
	}

	// Verify rounds.
	status, err := g.GoalStatus(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if status.Rounds != 3 {
		t.Errorf("expected 3 rounds, got %d", status.Rounds)
	}
}

// TestGoalRoundLimitTermination tests that the goal ends as incomplete when the round limit is reached.
func TestGoalRoundLimitTermination(t *testing.T) {
	g, dir := newGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}

	// Configure judge provider that always rejects.
	judgeProvider := newGoalScriptedProvider(
		`{"completed": false, "feedback": "Not done yet"}`,
		`{"completed": false, "feedback": "Still not done"}`,
		`{"completed": false, "feedback": "Not done again"}`,
	)
	s.Agent.JudgeProvider = judgeProvider
	s.Agent.JudgeModel = "judge-model"
	s.Agent.JudgeTimeout = 5 * time.Second
	s.Agent.GoalMaxRounds = 2 // Limit to 2 rounds.

	// Wait for goal termination.
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	// Start a goal.
	if err := g.StartGoal(context.Background(), s.Session.ID, "Test objective"); err != nil {
		t.Fatal(err)
	}

	var incomplete bool
	deadline := time.After(goalTestTimeout)
	for {
		select {
		case ev := <-sub.Events:
			if ev.Goal != nil && ev.Goal.Action == "incomplete" {
				incomplete = true
				goto done
			}
		case <-deadline:
			t.Fatal("goal did not terminate in time")
		}
	}
done:

	if !incomplete {
		t.Fatal("goal was not marked incomplete")
	}

	// Verify usage accounting.
	status, err := g.GoalStatus(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if status.Rounds != 2 {
		t.Errorf("expected 2 rounds, got %d", status.Rounds)
	}
	if status.Status != "incomplete" {
		t.Errorf("expected status 'incomplete', got %q", status.Status)
	}
}

// TestGoalInvalidVerdictHandling tests that invalid verdicts cause judge failure handling.
func TestGoalInvalidVerdictHandling(t *testing.T) {
	g, dir := newGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}

	// Configure judge provider that returns invalid verdict (missing feedback).
	judgeProvider := newGoalScriptedProvider(`{"completed": true}`)
	s.Agent.JudgeProvider = judgeProvider
	s.Agent.JudgeModel = "judge-model"
	s.Agent.JudgeTimeout = 5 * time.Second

	// Wait for judge failure.
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	// Start a goal.
	if err := g.StartGoal(context.Background(), s.Session.ID, "Test objective"); err != nil {
		t.Fatal(err)
	}

	var paused bool
	var pauseReason string
	deadline := time.After(goalTestTimeout)
	for {
		select {
		case ev := <-sub.Events:
			if ev.Goal != nil {
				if ev.Goal.Action == "paused" && ev.Goal.Error != "" {
					paused = true
					pauseReason = ev.Goal.Error
					goto done
				}
			}
		case <-deadline:
			t.Fatal("goal did not pause in time")
		}
	}
done:

	if !paused {
		t.Fatal("goal was not paused due to invalid verdict")
	}
	if !errors.Is(errors.New(pauseReason), err) && !contains(pauseReason, "judge failed") {
		t.Errorf("expected judge failure reason, got: %q", pauseReason)
	}
}

// TestGoalProviderFailureHandling tests that provider failures pause the goal.
func TestGoalProviderFailureHandling(t *testing.T) {
	g, dir := newGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}

	// Configure judge provider that fails.
	judgeProvider := newGoalScriptedProvider("")
	judgeProvider.responses[0].Err = fmt.Errorf("provider connection failed")
	judgeProvider.responses[0].Retryable = true // Make it retryable.
	s.Agent.JudgeProvider = judgeProvider
	s.Agent.JudgeModel = "judge-model"
	s.Agent.JudgeTimeout = 5 * time.Second
	s.Agent.RetryBase = 10 * time.Millisecond

	// Wait for judge failure.
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	// Start a goal.
	if err := g.StartGoal(context.Background(), s.Session.ID, "Test objective"); err != nil {
		t.Fatal(err)
	}

	var paused bool
	deadline := time.After(goalTestTimeout) // Longer due to retry.
	for {
		select {
		case ev := <-sub.Events:
			if ev.Goal != nil && ev.Goal.Action == "paused" && ev.Goal.Error != "" {
				paused = true
				goto done
			}
		case <-deadline:
			t.Fatal("goal did not pause in time")
		}
	}
done:

	if !paused {
		t.Fatal("goal was not paused due to provider failure")
	}
}

// TestGoalCancellationDuringExecution tests cancellation during goal execution.
func TestGoalCancellationDuringExecution(t *testing.T) {
	g, dir := newGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}

	// Use a deterministic barrier provider that is cancellation-safe.
	release := make(chan struct{})
	defer close(release)
	mainProvider := newGatedProvider(gatedRound{text: "objective completed", gate: release})
	judgeProvider := newGatedProvider(gatedRound{text: `{"completed":true,"feedback":"Done"}`})
	s.Agent.Provider = mainProvider
	s.Agent.JudgeProvider = judgeProvider
	s.Agent.JudgeModel = "judge-model"

	// Subscribe before starting so stopped events cannot be missed.
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	if err := g.StartGoal(context.Background(), s.Session.ID, "Test objective"); err != nil {
		t.Fatal(err)
	}
	mainProvider.awaitCall(t, 1)

	// Cancel the goal during execution.
	if err := g.Cancel(s.Session.ID); err != nil {
		t.Fatal(err)
	}

	// Wait for cancellation.
	var stopped bool
	deadline := time.After(goalTestTimeout)
	for {
		select {
		case ev := <-sub.Events:
			if ev.Goal != nil && ev.Goal.Action == "stopped" {
				stopped = true
				goto done
			}
		case <-deadline:
			t.Fatal("goal did not stop in time")
		}
	}
done:

	if !stopped {
		t.Fatal("goal was not stopped after cancellation")
	}
	if judgeProvider.Calls() != 0 {
		t.Fatalf("judge called %d times after cancellation", judgeProvider.Calls())
	}
	status, err := g.GoalStatus(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if status == nil || status.Status != "stopped" {
		t.Fatalf("status after cancellation = %+v", status)
	}
}

// TestGoalStopDuringExecution tests /goal stop during execution.
func TestGoalStopDuringExecution(t *testing.T) {
	g, dir := newGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}

	release := make(chan struct{})
	mainProvider := newGatedProvider(gatedRound{text: "objective completed", gate: release})
	judgeProvider := newGatedProvider(gatedRound{text: `{"completed":true,"feedback":"Done"}`})
	s.Agent.Provider = mainProvider
	s.Agent.JudgeProvider = judgeProvider
	s.Agent.JudgeModel = "judge-model"

	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	if err := g.StartGoal(context.Background(), s.Session.ID, "Test objective"); err != nil {
		t.Fatal(err)
	}
	mainProvider.awaitCall(t, 1)

	events := collectEvents(t, sub)
	// Stopping goal mode must not cancel the current ordinary main-agent turn.
	if err := g.StopGoal(s.Session.ID); err != nil {
		t.Fatal(err)
	}
	close(release)
	events.awaitGoalAction(t, "stopped")
	events.awaitAgentEvent(t, agent.EventCompleted)
	if judgeProvider.Calls() != 0 {
		t.Fatalf("judge called %d times after goal stop", judgeProvider.Calls())
	}
	status, err := g.GoalStatus(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if status == nil || status.Status != "stopped" {
		t.Fatalf("status after stop = %+v", status)
	}
}

// TestGoalSteeringDuringExecution tests /steer during active goal execution.
func TestGoalSteeringDuringExecution(t *testing.T) {
	g, dir := newGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}

	firstGate := make(chan struct{})
	mainProvider := newGatedProvider(
		gatedRound{text: "first provider response", gate: firstGate},
		gatedRound{text: "report with steering incorporated"},
		gatedRound{text: "final report after judge feedback"},
	)
	judgeProvider := newGatedProvider(
		gatedRound{text: `{"completed": false, "feedback": "Incorporate the steering requirement"}`},
		gatedRound{text: `{"completed": true, "feedback": "Objective completed with steering incorporated"}`},
	)
	s.Agent.Provider = mainProvider
	s.Agent.JudgeProvider = judgeProvider
	s.Agent.JudgeModel = "judge-model"
	s.Agent.JudgeTimeout = 5 * time.Second

	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	events := collectEvents(t, sub)

	if err := g.StartGoal(context.Background(), s.Session.ID, "Original objective"); err != nil {
		t.Fatal(err)
	}
	mainProvider.awaitCall(t, 1)

	if err := g.Steer(s.Session.ID, "Incorporate this new requirement"); err != nil {
		t.Fatal(err)
	}
	status, err := g.GoalStatus(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if status == nil || len(status.Amendments) != 1 || status.Amendments[0].Text != "Incorporate this new requirement" {
		t.Fatalf("active amendment = %+v", status)
	}
	if !contains(status.Objective, "Original objective") || !contains(status.EffectiveObjective, "Original objective") || !contains(status.EffectiveObjective, "Incorporate this new requirement") {
		t.Fatalf("amendment did not preserve original objective: %+v", status)
	}
	close(firstGate)

	// Steering arrives during the first provider round; the runtime drains it
	// before ending the active turn, producing a second request within the same
	// turn. That report is judged, rejected, and then a continuation turn runs.
	mainProvider.awaitCall(t, 2)
	requestText := mainProvider.requestText(2)
	if !contains(requestText, "Original objective") || !contains(requestText, "Incorporate this new requirement") {
		t.Fatalf("steered same-turn request did not include objective and amendment: %q", requestText)
	}
	mainProvider.awaitCall(t, 3)
	requestText = mainProvider.requestText(3)
	if !contains(requestText, "Original objective") || !contains(requestText, "Incorporate this new requirement") || !contains(requestText, "Incorporate the steering requirement") {
		t.Fatalf("continuation request did not include effective objective and judge feedback: %q", requestText)
	}
	events.awaitGoalAction(t, "completed")

	status, err = g.GoalStatus(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if status == nil || status.Status != "completed" || status.Rounds != 2 || len(status.Amendments) != 1 {
		t.Fatalf("final steering status = %+v", status)
	}
	if len(status.Judging) != 2 || status.Judging[0].Verdict == nil || status.Judging[0].Verdict.Completed || status.Judging[1].Verdict == nil || !status.Judging[1].Verdict.Completed {
		t.Fatalf("steering judging records = %+v", status.Judging)
	}
	if mainProvider.Calls() != 3 || judgeProvider.Calls() != 2 {
		t.Fatalf("calls main=%d judge=%d", mainProvider.Calls(), judgeProvider.Calls())
	}
}

// TestGoalQueueOrdering tests that ordinary messages wait until goal completes.
func TestGoalQueueOrdering(t *testing.T) {
	g, dir := newGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}

	release := make(chan struct{})
	mainProvider := newGatedProvider(
		gatedRound{text: "goal report", gate: release},
		gatedRound{text: "queued ordinary response"},
	)
	judgeProvider := newGatedProvider(gatedRound{text: `{"completed": true, "feedback": "Done"}`})
	s.Agent.Provider = mainProvider
	s.Agent.JudgeProvider = judgeProvider
	s.Agent.JudgeModel = "judge-model"
	s.Agent.JudgeTimeout = 2 * time.Second

	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	events := collectEvents(t, sub)

	if err := g.StartGoal(context.Background(), s.Session.ID, "Test objective"); err != nil {
		t.Fatal(err)
	}
	mainProvider.awaitCall(t, 1)

	if err := g.Queue(s.Session.ID, "This should wait"); err != nil {
		t.Fatal(err)
	}
	pending, err := g.PendingMessages(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].Text != "This should wait" {
		t.Fatalf("expected 1 pending message, got %+v", pending)
	}
	if mainProvider.Calls() != 1 {
		t.Fatalf("queued prompt ran before goal lifecycle ended: main calls=%d", mainProvider.Calls())
	}

	close(release)
	events.awaitGoalAction(t, "completed")
	mainProvider.awaitCall(t, 2)
	pending, err = g.PendingMessages(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("queued prompt was not dequeued after goal completion: %+v", pending)
	}
}

// TestGoalNoJudgeCallsDuringOrdinaryExecution tests that no judge calls happen during non-goal execution.
func TestGoalNoJudgeCallsDuringOrdinaryExecution(t *testing.T) {
	g, dir := newGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}

	// Track judge and regular providers separately so a judge call can never be
	// mistaken for an ordinary main-agent call.
	judgeCalls := 0
	regularCalls := 0
	mainProvider := &judgeCountingProvider{
		onCall:   func() { regularCalls++ },
		response: "ordinary answer",
	}
	judgeProvider := &judgeCountingProvider{
		onJudgeCall: func() { judgeCalls++ },
		response:    `{"completed": true, "feedback": "done"}`,
	}
	s.Agent.JudgeProvider = judgeProvider
	s.Agent.Provider = mainProvider
	s.Agent.JudgeModel = "judge-model"

	// Execute an ordinary (non-goal) turn.
	h, err := g.Start(context.Background(), s.Session.ID, "Ordinary request", nil)
	if err != nil {
		t.Fatal(err)
	}
	awaitHandle(t, h)

	// The regular provider should be called but not the judge provider.
	if regularCalls == 0 {
		t.Error("expected at least 1 regular provider call")
	}
	if judgeCalls != 0 {
		t.Errorf("expected 0 judge calls during ordinary execution, got %d", judgeCalls)
	}
}

type judgeCountingProvider struct {
	onJudgeCall func()
	onCall      func()
	response    string
}

var _ agent.Provider = (*judgeCountingProvider)(nil)

func (p *judgeCountingProvider) Stream(ctx context.Context, req agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	if p.onJudgeCall != nil {
		p.onJudgeCall()
	}
	if p.onCall != nil {
		p.onCall()
	}
	out := make(chan agent.StreamEvent, 2)
	errs := make(chan error, 1)
	go func() {
		defer close(out)
		defer close(errs)
		if p.response != "" {
			out <- agent.StreamEvent{TextDelta: p.response}
			out <- agent.StreamEvent{Finish: true}
		}
	}()
	return out, errs
}

// TestGoalConcurrentIndependentSessions tests concurrent independent sessions.
func TestGoalConcurrentIndependentSessions(t *testing.T) {
	g, dir := newGateway(t)

	// Create two sessions.
	s1, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}

	// Configure different judge responses for each.
	judge1 := newGoalScriptedProvider(`{"completed": true, "feedback": "Session 1 done"}`)
	judge2 := newGoalScriptedProvider(`{"completed": true, "feedback": "Session 2 done"}`)

	s1.Agent.JudgeProvider = judge1
	s1.Agent.JudgeModel = "judge-model"
	s2.Agent.JudgeProvider = judge2
	s2.Agent.JudgeModel = "judge-model"

	// Subscribe before starting so completion events cannot be missed.
	sub1, err := g.Subscribe(s1.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub1.Close()

	sub2, err := g.Subscribe(s2.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub2.Close()

	// Start goals in both sessions concurrently.
	if err := g.StartGoal(context.Background(), s1.Session.ID, "Session 1 objective"); err != nil {
		t.Fatal(err)
	}
	if err := g.StartGoal(context.Background(), s2.Session.ID, "Session 2 objective"); err != nil {
		t.Fatal(err)
	}

	// Wait for both to complete.

	var s1Done, s2Done bool
	deadline := time.After(goalTestTimeout)
	for {
		select {
		case ev := <-sub1.Events:
			if ev.Goal != nil && ev.Goal.Action == "completed" {
				s1Done = true
			}
		case ev := <-sub2.Events:
			if ev.Goal != nil && ev.Goal.Action == "completed" {
				s2Done = true
			}
		case <-deadline:
			if !s1Done || !s2Done {
				t.Fatal("not all goals completed in time")
			}
			goto done
		}
		if s1Done && s2Done {
			goto done
		}
	}
done:

	if !s1Done {
		t.Fatal("session 1 goal did not complete")
	}
	if !s2Done {
		t.Fatal("session 2 goal did not complete")
	}

	// Verify isolation.
	status1, _ := g.GoalStatus(s1.Session.ID)
	status2, _ := g.GoalStatus(s2.Session.ID)

	if status1.ID == status2.ID {
		t.Error("goal IDs should be different across sessions")
	}
	if judge1.Calls() < 1 {
		t.Errorf("session 1: expected at least 1 judge call, got %d", judge1.Calls())
	}
	if judge2.Calls() < 1 {
		t.Errorf("session 2: expected at least 1 judge call, got %d", judge2.Calls())
	}
}

// TestGoalReconnectionRecovery tests that goal state is restored after gateway restart.
func TestGoalReconnectionRecovery(t *testing.T) {
	g, dir := newGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}

	// Configure a fast judge.
	judgeProvider := newGoalScriptedProvider(`{"completed": true, "feedback": "Done"}`)
	s.Agent.JudgeProvider = judgeProvider
	s.Agent.JudgeModel = "judge-model"
	s.Agent.JudgeTimeout = 2 * time.Second

	// Subscribe before starting so the completion event cannot be missed.
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}

	// Start a goal.
	if err := g.StartGoal(context.Background(), s.Session.ID, "Test objective"); err != nil {
		t.Fatal(err)
	}

	var completed bool
	deadline := time.After(goalTestTimeout)
	for {
		select {
		case ev := <-sub.Events:
			if ev.Goal != nil && ev.Goal.Action == "completed" {
				completed = true
				goto shutdown
			}
		case <-deadline:
			t.Fatal("goal did not complete in time")
		}
	}
shutdown:
	sub.Close()

	if !completed {
		t.Fatal("goal did not complete")
	}

	// Get the session ID before shutdown.
	sessionID := s.Session.ID

	// Shutdown the gateway.
	if err := g.Shutdown(); err != nil {
		t.Fatal(err)
	}

	// Create new gateway with the same store.
	storePath := filepath.Join(filepath.Dir(dir), "sessions")
	usagePath := filepath.Join(filepath.Dir(dir), "usage.jsonl")
	g2, err := gateway.New(gateway.Options{
		Store:            sessions.NewStore(storePath),
		UsageStore:       usage.NewStore(usagePath),
		ReplayLimit:      1024,
		SubscriberBuffer: 64,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer g2.Shutdown()

	// Resume the session.
	_, err = g2.Resume(context.Background(), sessionID)
	if err != nil {
		t.Fatal(err)
	}

	// Verify goal state is restored.
	status, err := g2.GoalStatus(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if status == nil {
		t.Fatal("goal status is nil after resume")
	}
	if status.Status != "completed" {
		t.Errorf("expected status 'completed' after resume, got %q", status.Status)
	}
}

// awaitHandle waits for a handle to complete.
func awaitHandle(t *testing.T, h gateway.Handle) agent.Result {
	t.Helper()
	for range h.Events {
	}
	select {
	case r := <-h.Result:
		return r
	case <-time.After(goalTestTimeout):
		t.Fatal("turn timed out")
		return agent.Result{}
	}
}

// contains checks if a string contains a substring.
func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > 0 && containsAt(s, substr))
}

func containsAt(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

type gatedRound struct {
	text      string
	gate      <-chan struct{}
	usage     *agent.Usage
	err       error
	retryable bool
}

// gatedProvider is a deterministic scripted provider. Each provider call waits
// on an optional gate until released or cancelled, and every started call is
// observable so tests can synchronize without sleeps or timing assumptions.
type gatedProvider struct {
	mu       sync.Mutex
	rounds   []gatedRound
	calls    int
	requests []agent.Request
	notify   chan struct{}
}

var _ agent.Provider = (*gatedProvider)(nil)

func newGatedProvider(rounds ...gatedRound) *gatedProvider {
	return &gatedProvider{rounds: rounds, notify: make(chan struct{})}
}

func (p *gatedProvider) broadcastLocked() {
	close(p.notify)
	p.notify = make(chan struct{})
}

func cloneRequest(req agent.Request) agent.Request {
	out := req
	out.Messages = make([]agent.Message, len(req.Messages))
	for i, msg := range req.Messages {
		out.Messages[i] = msg
		if msg.ToolCalls != nil {
			out.Messages[i].ToolCalls = append([]agent.ToolCall(nil), msg.ToolCalls...)
		}
	}
	out.Tools = append([]agent.ToolSpec(nil), req.Tools...)
	return out
}

func (p *gatedProvider) Stream(ctx context.Context, req agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.mu.Lock()
	index := p.calls
	p.calls++
	var round gatedRound
	if len(p.rounds) > 0 {
		if index >= len(p.rounds) {
			index = len(p.rounds) - 1
		}
		round = p.rounds[index]
	}
	p.requests = append(p.requests, cloneRequest(req))
	p.broadcastLocked()
	p.mu.Unlock()

	out := make(chan agent.StreamEvent, 4)
	errs := make(chan error, 1)
	go func() {
		defer close(out)
		defer close(errs)
		if round.gate != nil {
			select {
			case <-round.gate:
			case <-ctx.Done():
				errs <- ctx.Err()
				return
			}
		}
		if err := ctx.Err(); err != nil {
			errs <- err
			return
		}
		if round.usage != nil {
			u := *round.usage
			select {
			case out <- agent.StreamEvent{Usage: &u}:
			case <-ctx.Done():
				errs <- ctx.Err()
				return
			}
		}
		if round.err != nil {
			err := round.err
			if round.retryable {
				err = &agent.RetryableError{Err: err}
			}
			errs <- err
			return
		}
		if round.text != "" {
			select {
			case out <- agent.StreamEvent{TextDelta: round.text}:
			case <-ctx.Done():
				errs <- ctx.Err()
				return
			}
		}
		select {
		case out <- agent.StreamEvent{Finish: true}:
		case <-ctx.Done():
			errs <- ctx.Err()
		}
	}()
	return out, errs
}

func (p *gatedProvider) Calls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func (p *gatedProvider) awaitCall(t *testing.T, n int) {
	t.Helper()
	deadline := time.NewTimer(goalTestTimeout)
	defer deadline.Stop()
	for {
		p.mu.Lock()
		if p.calls >= n {
			p.mu.Unlock()
			return
		}
		notify := p.notify
		p.mu.Unlock()
		select {
		case <-notify:
		case <-deadline.C:
			t.Fatalf("provider did not start call %d (calls=%d)", n, p.Calls())
		}
	}
}

func (p *gatedProvider) requestText(n int) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if n < 1 || n > len(p.requests) {
		return ""
	}
	var b strings.Builder
	for _, msg := range p.requests[n-1].Messages {
		b.WriteString(msg.Role)
		b.WriteString(": ")
		b.WriteString(msg.Content)
		b.WriteString("\n")
	}
	return b.String()
}

func wrapTracked(s *sessions.Runtime, inner agent.Provider, category string) agent.Provider {
	tracker, _ := s.Agent.Usage.(*usage.Tracker)
	return &usage.Provider{Inner: inner, Tracker: tracker, Category: category}
}

type eventCollector struct {
	mu     sync.Mutex
	events []gateway.Event
	notify chan struct{}
}

func collectEvents(t *testing.T, sub *gateway.Subscription) *eventCollector {
	t.Helper()
	c := &eventCollector{notify: make(chan struct{})}
	go func() {
		for ev := range sub.Events {
			c.mu.Lock()
			c.events = append(c.events, ev)
			close(c.notify)
			c.notify = make(chan struct{})
			c.mu.Unlock()
		}
	}()
	return c
}

func (c *eventCollector) await(t *testing.T, description string, predicate func(gateway.Event) bool) gateway.Event {
	t.Helper()
	deadline := time.NewTimer(goalTestTimeout)
	defer deadline.Stop()
	for {
		c.mu.Lock()
		for _, ev := range c.events {
			if predicate(ev) {
				c.mu.Unlock()
				return ev
			}
		}
		notify := c.notify
		c.mu.Unlock()
		select {
		case <-notify:
		case <-deadline.C:
			t.Fatalf("timed out waiting for %s", description)
		}
	}
}

func (c *eventCollector) awaitGoalAction(t *testing.T, action string) gateway.Event {
	t.Helper()
	return c.await(t, "goal action "+action, func(ev gateway.Event) bool {
		return ev.Goal != nil && ev.Goal.Action == action
	})
}

func (c *eventCollector) awaitAgentEvent(t *testing.T, eventType agent.EventType) gateway.Event {
	t.Helper()
	return c.await(t, "agent event "+string(eventType), func(ev gateway.Event) bool {
		return ev.Event.Type == eventType
	})
}

func (c *eventCollector) awaitCount(t *testing.T, description string, count int, predicate func(gateway.Event) bool) []gateway.Event {
	t.Helper()
	deadline := time.NewTimer(goalTestTimeout)
	defer deadline.Stop()
	for {
		c.mu.Lock()
		var matched []gateway.Event
		for _, ev := range c.events {
			if predicate(ev) {
				matched = append(matched, ev)
			}
		}
		if len(matched) >= count {
			c.mu.Unlock()
			return matched
		}
		notify := c.notify
		c.mu.Unlock()
		select {
		case <-notify:
		case <-deadline.C:
			t.Fatalf("timed out waiting for %d %s (got %d)", count, description, len(matched))
		}
	}
}

func (c *eventCollector) awaitQueueAction(t *testing.T, action string) gateway.Event {
	t.Helper()
	return c.await(t, "queue action "+action, func(ev gateway.Event) bool {
		return ev.Queue != nil && ev.Queue.Action == action
	})
}

func awaitGoalAction(t *testing.T, sub *gateway.Subscription, action string) gateway.Event {
	t.Helper()
	deadline := time.NewTimer(goalTestTimeout)
	defer deadline.Stop()
	for {
		select {
		case ev, ok := <-sub.Events:
			if !ok {
				t.Fatalf("subscription closed before goal action %q", action)
			}
			if ev.Goal != nil && ev.Goal.Action == action {
				return ev
			}
		case <-deadline.C:
			t.Fatalf("timed out waiting for goal action %q", action)
		}
	}
}

func awaitAgentEvent(t *testing.T, sub *gateway.Subscription, eventType agent.EventType) gateway.Event {
	t.Helper()
	deadline := time.NewTimer(goalTestTimeout)
	defer deadline.Stop()
	for {
		select {
		case ev, ok := <-sub.Events:
			if !ok {
				t.Fatalf("subscription closed before agent event %q", eventType)
			}
			if ev.Event.Type == eventType {
				return ev
			}
		case <-deadline.C:
			t.Fatalf("timed out waiting for agent event %q", eventType)
		}
	}
}

// newGateway creates a test gateway.
func newGateway(t *testing.T) (*gateway.Gateway, string) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "project")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "config"))
	g, err := gateway.New(gateway.Options{
		Store:            sessions.NewStore(filepath.Join(root, "sessions")),
		UsageStore:       usage.NewStore(filepath.Join(root, "usage.jsonl")),
		ReplayLimit:      1024,
		SubscriberBuffer: 64,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = g.Shutdown() })
	return g, dir
}
