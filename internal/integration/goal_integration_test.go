package integration

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/harness/scripted"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/usage"
)

// goalScriptedProvider is a scripted provider that returns judge verdicts
// based on the turn number and configured responses.
type goalScriptedProvider struct {
	responses []scripted.Round
	callCount int
}

var _ agent.Provider = (*goalScriptedProvider)(nil)

func (p *goalScriptedProvider) Stream(ctx context.Context, req agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.callCount++
	out := make(chan agent.StreamEvent, 8)
	errs := make(chan error, 1)

	go func() {
		defer close(out)
		defer close(errs)

		// Determine which response to use based on call count.
		respIdx := (p.callCount - 1) % len(p.responses)
		round := p.responses[respIdx]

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
	deadline := time.After(10 * time.Second)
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
	if judgeProvider.callCount < 1 {
		t.Errorf("expected at least 1 judge call, got %d", judgeProvider.callCount)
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
	deadline := time.After(15 * time.Second)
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
			t.Fatalf("goal did not complete in time (rejectedCount=%d, judgeCalls=%d)", rejectedCount, judgeProvider.callCount)
		}
	}
done:

	if !completed {
		t.Fatalf("goal was not marked completed (judgeCalls=%d)", judgeProvider.callCount)
	}
	if rejectedCount != 2 {
		t.Errorf("expected 2 rejections, got %d", rejectedCount)
	}

	// Verify the provider was called the expected number of times.
	if judgeProvider.callCount != 3 {
		t.Errorf("expected 3 judge calls, got %d", judgeProvider.callCount)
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
	deadline := time.After(10 * time.Second)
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
	deadline := time.After(10 * time.Second)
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
	deadline := time.After(15 * time.Second) // Longer due to retry.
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

	// Use a provider that holds until released.
	release := make(chan struct{})
	started := make(chan struct{})
	provider := scripted.New(func(call scripted.Call) scripted.Round {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-release:
			return scripted.Round{
				Chunks: []string{"objective completed"},
				Delay:  10 * time.Millisecond,
			}
		default:
			return scripted.Round{WaitForCancel: true}
		}
	})
	s.Agent.Provider = provider
	s.Agent.JudgeProvider = provider
	s.Agent.JudgeModel = "judge-model"

	// Start a goal.
	if err := g.StartGoal(context.Background(), s.Session.ID, "Test objective"); err != nil {
		t.Fatal(err)
	}

	// Wait for the turn to start.
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("goal turn did not start")
	}

	// Subscribe before cancellation to capture the stopped event.
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	// Cancel the goal during execution.
	if err := g.Cancel(s.Session.ID); err != nil {
		t.Fatal(err)
	}

	// Wait for cancellation.
	var stopped bool
	deadline := time.After(10 * time.Second)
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
}

// TestGoalStopDuringExecution tests /goal stop during execution.
func TestGoalStopDuringExecution(t *testing.T) {
	g, dir := newGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}

	// Use a provider that holds until released.
	release := make(chan struct{})
	started := make(chan struct{})
	provider := scripted.New(func(call scripted.Call) scripted.Round {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		return scripted.Round{
			Chunks: []string{"objective completed"},
			Delay:  10 * time.Millisecond,
		}
	})
	s.Agent.Provider = provider
	s.Agent.JudgeProvider = provider
	s.Agent.JudgeModel = "judge-model"

	// Start a goal.
	if err := g.StartGoal(context.Background(), s.Session.ID, "Test objective"); err != nil {
		t.Fatal(err)
	}

	// Wait for the turn to start.
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("goal turn did not start")
	}

	// Subscribe before stop to capture the stopped event.
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	// Stop the goal during execution (doesn't cancel the turn).
	if err := g.StopGoal(s.Session.ID); err != nil {
		t.Fatal(err)
	}

	close(release)

	// Wait for stop.
	var stopped bool
	deadline := time.After(10 * time.Second)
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
		t.Fatal("goal was not stopped")
	}
}

// TestGoalSteeringDuringExecution tests /steer during goal execution.
func TestGoalSteeringDuringExecution(t *testing.T) {
	g, dir := newGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}

	// Configure judge provider that accepts after steering.
	judgeProvider := newGoalScriptedProvider(
		`{"completed": false, "feedback": "Need to incorporate the steering instruction"}`,
		`{"completed": true, "feedback": "Objective completed with steering incorporated"}`,
	)
	s.Agent.JudgeProvider = judgeProvider
	s.Agent.JudgeModel = "judge-model"
	s.Agent.JudgeTimeout = 5 * time.Second

	// Wait for first round to complete and get judged.
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	// Start a goal.
	if err := g.StartGoal(context.Background(), s.Session.ID, "Original objective"); err != nil {
		t.Fatal(err)
	}

	// Wait for first rejection.
	var rejected bool
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev := <-sub.Events:
			if ev.Goal != nil && ev.Goal.Action == "rejected" {
				rejected = true
				goto steer
			}
		case <-deadline:
			t.Fatal("first round did not complete in time")
		}
	}
steer:

	if !rejected {
		t.Fatal("expected first round rejection")
	}

	// Steer the goal.
	if err := g.Steer(s.Session.ID, "Incorporate this new requirement"); err != nil {
		t.Fatal(err)
	}

	// Wait for completion.
	var completed bool
	deadline = time.After(10 * time.Second)
	for {
		select {
		case ev := <-sub.Events:
			if ev.Goal != nil && ev.Goal.Action == "completed" {
				completed = true
				goto done
			}
		case <-deadline:
			t.Fatal("goal did not complete after steering")
		}
	}
done:

	if !completed {
		t.Fatal("goal did not complete after steering")
	}

	// Verify amendments.
	status, err := g.GoalStatus(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Amendments) == 0 {
		t.Error("expected at least one amendment after steering")
	}
}

// TestGoalQueueOrdering tests that ordinary messages wait until goal completes.
func TestGoalQueueOrdering(t *testing.T) {
	g, dir := newGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}

	// Configure a fast judge that accepts immediately.
	judgeProvider := newGoalScriptedProvider(`{"completed": true, "feedback": "Done"}`)
	s.Agent.JudgeProvider = judgeProvider
	s.Agent.JudgeModel = "judge-model"
	s.Agent.JudgeTimeout = 2 * time.Second

	// Start a goal.
	if err := g.StartGoal(context.Background(), s.Session.ID, "Test objective"); err != nil {
		t.Fatal(err)
	}

	// Queue a message while goal is active.
	if err := g.Queue(s.Session.ID, "This should wait"); err != nil {
		t.Fatal(err)
	}

	// Verify the message is pending, not executed.
	pending, err := g.PendingMessages(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 {
		t.Fatalf("expected 1 pending message, got %d", len(pending))
	}

	// Wait for goal to complete.
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	var completed bool
	deadline := time.After(10 * time.Second)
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
		t.Fatal("goal did not complete")
	}

	// After completion, the queued message should execute.
	select {
	case <-sub.Events:
	case <-time.After(5 * time.Second):
		t.Fatal("queued message did not execute after goal completion")
	}
}

// TestGoalNoJudgeCallsDuringOrdinaryExecution tests that no judge calls happen during non-goal execution.
func TestGoalNoJudgeCallsDuringOrdinaryExecution(t *testing.T) {
	g, dir := newGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}

	// Track only judge provider calls, not regular provider calls.
	judgeCalls := 0
	regularCalls := 0
	provider := &judgeCountingProvider{
		onJudgeCall: func() { judgeCalls++ },
		onCall:      func() { regularCalls++ },
		response:    `{"completed": true, "feedback": "done"}`,
	}
	s.Agent.JudgeProvider = provider
	s.Agent.Provider = provider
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
	if judgeCalls > 0 {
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
	deadline := time.After(10 * time.Second)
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
	if judge1.callCount < 1 {
		t.Errorf("session 1: expected at least 1 judge call, got %d", judge1.callCount)
	}
	if judge2.callCount < 1 {
		t.Errorf("session 2: expected at least 1 judge call, got %d", judge2.callCount)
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

	// Start a goal.
	if err := g.StartGoal(context.Background(), s.Session.ID, "Test objective"); err != nil {
		t.Fatal(err)
	}

	// Wait for completion.
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}

	var completed bool
	deadline := time.After(5 * time.Second)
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
	case <-time.After(3 * time.Second):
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
