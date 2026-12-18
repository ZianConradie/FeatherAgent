package gateway

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/goal"
)

func setGoalJudging(t *testing.T, g *Gateway, id string) {
	t.Helper()
	e, err := g.lockSession(id)
	if err != nil {
		t.Fatal(err)
	}
	e.goal = &goalRun{state: goal.New("goal-test", "objective", "model", 0, time.Now().UTC())}
	e.goal.state.Status = goal.StatusJudging
	e.mu.Unlock()
}

func TestGoalJudgingBlocksSkillInvocation(t *testing.T) {
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	writeTestSkill(t, dir+"/.featheragent/skills", "Review the change")
	setGoalJudging(t, g, s.Session.ID)
	if _, err := g.InvokeSkill(context.Background(), s.Session.ID, "review", "inspect this"); !errors.Is(err, ErrBusy) {
		t.Fatalf("InvokeSkill during judging error = %v, want ErrBusy", err)
	}
}

func TestGoalJudgingBlocksCompaction(t *testing.T) {
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	setGoalJudging(t, g, s.Session.ID)
	if _, err := g.Compact(context.Background(), s.Session.ID); !errors.Is(err, ErrBusy) {
		t.Fatalf("Compact during judging error = %v, want ErrBusy", err)
	}
}
