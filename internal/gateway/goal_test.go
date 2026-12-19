package gateway

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
)

// goalTestTimeout bounds a three-round goal lifecycle. Each round persists
// session, archive and goal state, which can take seconds on contended native
// CI runners even though the scripted providers return immediately.
const goalTestTimeout = 30 * time.Second

type gatewayGoalResponseProvider struct {
	mu        sync.Mutex
	responses []string
	next      int
}

func (p *gatewayGoalResponseProvider) Stream(_ context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.mu.Lock()
	text := `{"completed":true,"feedback":"done"}`
	if p.next < len(p.responses) {
		text = p.responses[p.next]
		p.next++
	}
	p.mu.Unlock()
	out := make(chan agent.StreamEvent, 2)
	errs := make(chan error)
	out <- agent.StreamEvent{TextDelta: text}
	out <- agent.StreamEvent{Finish: true}
	close(out)
	close(errs)
	return out, errs
}

func TestGoalDefaultsJudgeModelUnlimitedRoundsAndPersistsGoalID(t *testing.T) {
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	mainModel := s.Agent.Model
	s.Agent.JudgeProvider = &gatewayGoalResponseProvider{responses: []string{
		`{"completed":false,"feedback":"Tests are missing for the new behavior"}`,
		`{"completed":false,"feedback":"The error path is incomplete and docs need updating"}`,
		`{"completed":true,"feedback":"accepted"}`,
	}}
	s.Agent.JudgeModel = ""
	s.Agent.GoalMaxRounds = 0
	s.Agent.JudgeTimeout = 2 * time.Second
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if err := g.StartGoal(context.Background(), s.Session.ID, "Use defaults"); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(goalTestTimeout)
	var last *GoalUpdate
	for {
		select {
		case ev, ok := <-sub.Events:
			if !ok {
				t.Fatal("subscription closed before goal completed")
			}
			if ev.Goal != nil {
				last = ev.Goal
				if ev.Goal.Action == "completed" {
					goto completed
				}
				if ev.Goal.Action == "paused" || ev.Goal.Action == "incomplete" || ev.Goal.Action == "stopped" {
					t.Fatalf("goal ended with action %s error=%q notice=%q", ev.Goal.Action, ev.Goal.Error, ev.Goal.Notice)
				}
			}
		case <-deadline:
			t.Fatalf("goal did not complete; last update = %+v", last)
		}
	}
completed:
	status, err := g.GoalStatus(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if status == nil || status.Status != "completed" || status.Rounds != 3 {
		t.Fatalf("goal status = %+v", status)
	}
	if status.MaxRounds != 0 {
		t.Fatalf("max rounds = %d, want unlimited (0)", status.MaxRounds)
	}
	if status.JudgeModel != mainModel || mainModel == "" {
		t.Fatalf("judge model = %q, main model = %q", status.JudgeModel, mainModel)
	}
	stored, err := g.store.Load(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	verdicts := 0
	for _, record := range stored.Records {
		if record.Type != "goal_verdict" {
			continue
		}
		var payload struct {
			GoalID string `json:"goal_id"`
			Round  int    `json:"round"`
		}
		if err := json.Unmarshal([]byte(record.Content), &payload); err != nil {
			t.Fatalf("persisted goal verdict: %v", err)
		}
		if payload.GoalID != status.ID || payload.Round != verdicts+1 {
			t.Fatalf("persisted goal verdict payload = %+v, status id = %q", payload, status.ID)
		}
		verdicts++
	}
	if verdicts != 3 {
		t.Fatalf("persisted goal verdicts = %d, want 3", verdicts)
	}
}
