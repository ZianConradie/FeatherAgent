package integration

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/usage"
)

const (
	testJudgeKnownInputPerMillion  = 10.0
	testJudgeKnownOutputPerMillion = 20.0
	testMainInputPerMillion        = 1.0
	testMainOutputPerMillion       = 2.0
)

func trackedProvider(s *sessions.Runtime, inner agent.Provider, category string) agent.Provider {
	return wrapTracked(s, inner, category)
}

func setKnownTestPricing(t *testing.T, s *sessions.Runtime) {
	t.Helper()
	tracker, ok := s.Agent.Usage.(*usage.Tracker)
	if !ok {
		t.Fatalf("runtime usage sink is %T, want *usage.Tracker", s.Agent.Usage)
	}
	tracker.SetPricing(map[string]usage.Pricing{
		"main-model": {
			InputPerMillion:  testMainInputPerMillion,
			OutputPerMillion: testMainOutputPerMillion,
			Known:            true,
		},
		"judge-model": {
			InputPerMillion:  testJudgeKnownInputPerMillion,
			OutputPerMillion: testJudgeKnownOutputPerMillion,
			Known:            true,
		},
	})
}

func reopenGateway(t *testing.T, originalDir string) *gateway.Gateway {
	t.Helper()
	root := filepath.Dir(originalDir)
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
	return g
}

func TestGoalUsageIsSeparateAggregatedKnownAndNotFabricated(t *testing.T) {
	t.Run("known pricing with retry failure and acceptance", func(t *testing.T) {
		g, dir := newGateway(t)
		s, err := g.Create(context.Background(), dir)
		if err != nil {
			t.Fatal(err)
		}
		s.Agent.Model = "main-model"
		s.Agent.JudgeModel = "judge-model"
		s.Agent.RetryBase = time.Millisecond
		s.Agent.JudgeTimeout = 5 * time.Second
		setKnownTestPricing(t, s)

		mainProvider := newGatedProvider(
			gatedRound{text: "draft report", usage: &agent.Usage{InputTokens: 200, OutputTokens: 50}},
			gatedRound{text: "final report", usage: &agent.Usage{InputTokens: 220, OutputTokens: 60}},
		)
		judgeProvider := newGatedProvider(
			gatedRound{err: os.ErrDeadlineExceeded, retryable: true, usage: &agent.Usage{InputTokens: 100, OutputTokens: 20}},
			gatedRound{text: `{"completed":false,"feedback":"Add the missing verification section to the report"}`, usage: &agent.Usage{InputTokens: 110, OutputTokens: 25}},
			gatedRound{text: `{"completed":true,"feedback":"Objective complete with verification"}`, usage: &agent.Usage{InputTokens: 120, OutputTokens: 30}},
		)
		s.Agent.Provider = trackedProvider(s, mainProvider, "main")
		s.Agent.JudgeProvider = trackedProvider(s, judgeProvider, "goal-judge")

		sub, err := g.Subscribe(s.Session.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer sub.Close()
		events := collectEvents(t, sub)
		if err := g.StartGoal(context.Background(), s.Session.ID, "Produce verified report"); err != nil {
			t.Fatal(err)
		}
		events.awaitGoalAction(t, "completed")

		status, err := g.GoalStatus(s.Session.ID)
		if err != nil {
			t.Fatal(err)
		}
		if status == nil || status.Status != "completed" || status.Rounds != 2 {
			t.Fatalf("goal status = %+v", status)
		}
		if mainProvider.Calls() != 2 || judgeProvider.Calls() != 3 {
			t.Fatalf("provider calls main=%d judge=%d, want 2 and 3", mainProvider.Calls(), judgeProvider.Calls())
		}
		if status.JudgingCalls != 3 || status.JudgingTokens != (100+20)+(110+25)+(120+30) {
			t.Fatalf("goal judge totals calls=%d tokens=%d", status.JudgingCalls, status.JudgingTokens)
		}
		if !status.JudgingCostKnown {
			t.Fatal("expected known judging cost")
		}
		wantJudgeCost := float64(100+110+120)*testJudgeKnownInputPerMillion/1e6 + float64(20+25+30)*testJudgeKnownOutputPerMillion/1e6
		if math.Abs(status.JudgingCostUSD-wantJudgeCost) > 1e-9 {
			t.Fatalf("judging cost = %.12f, want %.12f", status.JudgingCostUSD, wantJudgeCost)
		}
		if len(status.Judging) != 2 {
			t.Fatalf("judging records = %+v", status.Judging)
		}
		if status.Judging[0].Round != 1 || status.Judging[0].Calls != 2 || status.Judging[0].Verdict == nil || status.Judging[0].Verdict.Completed {
			t.Fatalf("round 1 record = %+v", status.Judging[0])
		}
		if status.Judging[1].Round != 2 || status.Judging[1].Calls != 1 || status.Judging[1].Verdict == nil || !status.Judging[1].Verdict.Completed {
			t.Fatalf("round 2 record = %+v", status.Judging[1])
		}

		tracker := s.Agent.Usage.(*usage.Tracker)
		snap := tracker.Snapshot(time.Now().UTC()).Session
		wantMainCost := float64(200+220)*testMainInputPerMillion/1e6 + float64(50+60)*testMainOutputPerMillion/1e6
		if snap.Calls != 5 || snap.TotalTokens != (200+50)+(220+60)+(100+20)+(110+25)+(120+30) {
			t.Fatalf("session aggregate calls=%d tokens=%d", snap.Calls, snap.TotalTokens)
		}
		if snap.JudgeCalls != 3 || snap.JudgeTokens != status.JudgingTokens {
			t.Fatalf("session judge calls=%d tokens=%d", snap.JudgeCalls, snap.JudgeTokens)
		}
		if snap.InternalCalls["goal-judge"] != 3 {
			t.Fatalf("internal goal-judge calls = %d, want 3", snap.InternalCalls["goal-judge"])
		}
		if _, ok := snap.InternalCalls["main"]; ok {
			t.Fatalf("main calls must not be recorded as internal: %+v", snap.InternalCalls)
		}
		if !snap.CostKnown || math.Abs(snap.CostUSD-(wantMainCost+wantJudgeCost)) > 1e-9 {
			t.Fatalf("session cost known=%v cost=%.12f want %.12f", snap.CostKnown, snap.CostUSD, wantMainCost+wantJudgeCost)
		}
	})

	t.Run("unknown pricing is not fabricated", func(t *testing.T) {
		g, dir := newGateway(t)
		s, err := g.Create(context.Background(), dir)
		if err != nil {
			t.Fatal(err)
		}
		s.Agent.Model = "unpriced-main"
		s.Agent.JudgeModel = "unpriced-judge"
		s.Agent.JudgeTimeout = 5 * time.Second
		mainProvider := newGatedProvider(gatedRound{text: "report", usage: &agent.Usage{InputTokens: 50, OutputTokens: 10}})
		judgeProvider := newGatedProvider(gatedRound{text: `{"completed":true,"feedback":"Accepted"}`, usage: &agent.Usage{InputTokens: 100, OutputTokens: 20}})
		s.Agent.Provider = trackedProvider(s, mainProvider, "main")
		s.Agent.JudgeProvider = trackedProvider(s, judgeProvider, "goal-judge")

		sub, err := g.Subscribe(s.Session.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer sub.Close()
		events := collectEvents(t, sub)
		if err := g.StartGoal(context.Background(), s.Session.ID, "Unknown price goal"); err != nil {
			t.Fatal(err)
		}
		events.awaitGoalAction(t, "completed")

		status, err := g.GoalStatus(s.Session.ID)
		if err != nil {
			t.Fatal(err)
		}
		if status == nil || status.Status != "completed" {
			t.Fatalf("status = %+v", status)
		}
		if status.JudgingCostKnown || status.JudgingCostUSD != 0 {
			t.Fatalf("unknown pricing should not fabricate cost: known=%v cost=%v", status.JudgingCostKnown, status.JudgingCostUSD)
		}
		if status.JudgingCalls != 1 || status.JudgingTokens != 120 {
			t.Fatalf("judging totals calls=%d tokens=%d", status.JudgingCalls, status.JudgingTokens)
		}
		snap := s.Agent.Usage.(*usage.Tracker).Snapshot(time.Now().UTC()).Session
		if snap.JudgeCalls != 1 || snap.JudgeCostKnown || snap.JudgeCostUSD != 0 || snap.JudgeCostUnknownCalls != 1 {
			t.Fatalf("session judge pricing = calls %d known %v cost %v unknown %d", snap.JudgeCalls, snap.JudgeCostKnown, snap.JudgeCostUSD, snap.JudgeCostUnknownCalls)
		}
		if snap.Calls != 2 || snap.CostKnown || snap.CostUnknownCalls != 2 || snap.CostUSD != 0 {
			t.Fatalf("session aggregate pricing = calls %d known %v cost %v unknown %d", snap.Calls, snap.CostKnown, snap.CostUSD, snap.CostUnknownCalls)
		}
		if snap.TotalTokens != 60+120 {
			t.Fatalf("session total tokens = %d, want 180", snap.TotalTokens)
		}
	})

	t.Run("failed judge without usage is not fabricated", func(t *testing.T) {
		g, dir := newGateway(t)
		s, err := g.Create(context.Background(), dir)
		if err != nil {
			t.Fatal(err)
		}
		s.Agent.JudgeModel = "judge-model"
		s.Agent.JudgeTimeout = 5 * time.Second
		mainProvider := newGatedProvider(gatedRound{text: "report", usage: &agent.Usage{InputTokens: 50, OutputTokens: 10}})
		failing := os.ErrPermission
		judgeProvider := newGatedProvider(gatedRound{err: failing})
		s.Agent.Provider = trackedProvider(s, mainProvider, "main")
		s.Agent.JudgeProvider = trackedProvider(s, judgeProvider, "goal-judge")

		sub, err := g.Subscribe(s.Session.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer sub.Close()
		events := collectEvents(t, sub)
		if err := g.StartGoal(context.Background(), s.Session.ID, "Judge failure goal"); err != nil {
			t.Fatal(err)
		}
		events.awaitGoalAction(t, "paused")

		status, err := g.GoalStatus(s.Session.ID)
		if err != nil {
			t.Fatal(err)
		}
		if status == nil || status.Status != "paused" || status.Rounds != 1 {
			t.Fatalf("status = %+v", status)
		}
		if status.JudgingCalls != 0 || status.JudgingTokens != 0 || status.JudgingCostUSD != 0 || status.JudgingCostKnown {
			t.Fatalf("failed judge usage should stay empty: %+v", status)
		}
		if len(status.Judging) != 1 || status.Judging[0].Calls != 0 || status.Judging[0].Error == "" || status.Judging[0].Verdict != nil {
			t.Fatalf("failed judge record = %+v", status.Judging)
		}
		if status.LastReport != "report" {
			t.Fatalf("last report = %q", status.LastReport)
		}
		snap := s.Agent.Usage.(*usage.Tracker).Snapshot(time.Now().UTC()).Session
		if snap.Calls != 1 || snap.JudgeCalls != 0 || snap.InternalCalls["goal-judge"] != 0 {
			t.Fatalf("session usage should only contain main call: %+v", snap)
		}
	})

	t.Run("retry exhaustion records available failed-attempt usage", func(t *testing.T) {
		g, dir := newGateway(t)
		s, err := g.Create(context.Background(), dir)
		if err != nil {
			t.Fatal(err)
		}
		s.Agent.Model = "main-model"
		s.Agent.JudgeModel = "judge-model"
		s.Agent.RetryBase = time.Millisecond
		s.Agent.JudgeTimeout = 5 * time.Second
		setKnownTestPricing(t, s)
		mainProvider := newGatedProvider(gatedRound{text: "report", usage: &agent.Usage{InputTokens: 10, OutputTokens: 5}})
		judgeProvider := newGatedProvider(
			gatedRound{err: os.ErrDeadlineExceeded, retryable: true, usage: &agent.Usage{InputTokens: 100, OutputTokens: 10}},
			gatedRound{err: os.ErrDeadlineExceeded, retryable: true, usage: &agent.Usage{InputTokens: 200, OutputTokens: 20}},
			gatedRound{err: os.ErrDeadlineExceeded, retryable: true, usage: &agent.Usage{InputTokens: 300, OutputTokens: 30}},
		)
		s.Agent.Provider = trackedProvider(s, mainProvider, "main")
		s.Agent.JudgeProvider = trackedProvider(s, judgeProvider, "goal-judge")

		sub, err := g.Subscribe(s.Session.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer sub.Close()
		events := collectEvents(t, sub)
		if err := g.StartGoal(context.Background(), s.Session.ID, "Retry exhaustion goal"); err != nil {
			t.Fatal(err)
		}
		paused := events.awaitGoalAction(t, "paused")

		status, err := g.GoalStatus(s.Session.ID)
		if err != nil {
			t.Fatal(err)
		}
		if status == nil || status.Status != "paused" || judgeProvider.Calls() != 3 {
			t.Fatalf("status = %+v judgeCalls=%d", status, judgeProvider.Calls())
		}
		if paused.Goal == nil || paused.Goal.Error == "" || status.PausedReason == "" || status.Notice == "" {
			t.Fatalf("paused event=%+v status=%+v", paused, status)
		}
		if status.JudgingCalls != 3 || status.JudgingTokens != (100+10)+(200+20)+(300+30) || !status.JudgingCostKnown {
			t.Fatalf("retry usage = calls %d tokens %d known %v", status.JudgingCalls, status.JudgingTokens, status.JudgingCostKnown)
		}
		if len(status.Judging) != 1 || status.Judging[0].Calls != 3 || status.Judging[0].Error == "" {
			t.Fatalf("retry judging record = %+v", status.Judging)
		}
	})
}

func TestGoalPersistenceAndRestartRestoreUsageWithoutDoubleCount(t *testing.T) {
	g, dir := newGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Agent.Model = "main-model"
	s.Agent.JudgeModel = "judge-model"
	s.Agent.JudgeTimeout = 5 * time.Second
	setKnownTestPricing(t, s)
	mainProvider := newGatedProvider(gatedRound{text: "persisted final report", usage: &agent.Usage{InputTokens: 40, OutputTokens: 8}})
	judgeProvider := newGatedProvider(gatedRound{text: `{"completed":true,"feedback":"Persisted acceptance"}`, usage: &agent.Usage{InputTokens: 70, OutputTokens: 14}})
	s.Agent.Provider = trackedProvider(s, mainProvider, "main")
	s.Agent.JudgeProvider = trackedProvider(s, judgeProvider, "goal-judge")

	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	events := collectEvents(t, sub)
	if err := g.StartGoal(context.Background(), s.Session.ID, "Persist goal usage"); err != nil {
		t.Fatal(err)
	}
	events.awaitGoalAction(t, "completed")
	sub.Close()

	before, err := g.GoalStatus(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	beforeSnap := s.Agent.Usage.(*usage.Tracker).Snapshot(time.Now().UTC()).Session
	sessionID := s.Session.ID
	goalID := before.ID
	if err := g.Shutdown(); err != nil {
		t.Fatal(err)
	}

	g2 := reopenGateway(t, dir)
	rt, err := g2.Resume(context.Background(), sessionID)
	if err != nil {
		t.Fatal(err)
	}
	after, err := g2.GoalStatus(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if after == nil || after.ID != goalID || after.Status != "completed" || after.Rounds != 1 {
		t.Fatalf("restored status = %+v", after)
	}
	if after.JudgingCalls != before.JudgingCalls || after.JudgingTokens != before.JudgingTokens || after.JudgingCostUSD != before.JudgingCostUSD || after.JudgingCostKnown != before.JudgingCostKnown {
		t.Fatalf("restored usage = %+v, want %+v", after, before)
	}
	if len(after.Judging) != 1 || after.Judging[0].Verdict == nil || !after.Judging[0].Verdict.Completed {
		t.Fatalf("restored judging = %+v", after.Judging)
	}
	afterSnap := rt.Agent.Usage.(*usage.Tracker).Snapshot(time.Now().UTC()).Session
	if afterSnap.Calls != beforeSnap.Calls || afterSnap.TotalTokens != beforeSnap.TotalTokens || afterSnap.CostUSD != beforeSnap.CostUSD || afterSnap.CostKnown != beforeSnap.CostKnown {
		t.Fatalf("restored session usage = %+v, want %+v", afterSnap, beforeSnap)
	}
	if afterSnap.JudgeCalls != 1 || afterSnap.JudgeTokens != beforeSnap.JudgeTokens || afterSnap.Calls != 2 {
		t.Fatalf("restored judge usage = %+v", afterSnap)
	}

	// Reconnect through the client surface: snapshot is complete and reading it
	// does not replay or double-count any calls.
	store := sessions.NewStore(filepath.Join(filepath.Dir(dir), "sessions"))
	adapter := client.NewGatewayAdapter(g2, store)
	clientSub, err := adapter.Subscribe(context.Background(), sessionID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if clientSub.Snapshot.Goal == nil || clientSub.Snapshot.Goal.ID != goalID || clientSub.Snapshot.Goal.Status != "completed" {
		t.Fatalf("client snapshot goal = %+v", clientSub.Snapshot.Goal)
	}
	history, err := adapter.History(context.Background(), sessionID)
	if err != nil {
		t.Fatal(err)
	}
	verdictRecords := 0
	reportRecords := 0
	for _, rec := range history {
		switch rec.Type {
		case "goal_verdict":
			var payload struct {
				GoalID   string `json:"goal_id"`
				Round    int    `json:"round"`
				Accepted bool   `json:"accepted"`
			}
			if err := json.Unmarshal([]byte(rec.Content), &payload); err != nil {
				t.Fatalf("decode persisted verdict: %v", err)
			}
			if payload.GoalID != goalID || payload.Round != 1 || !payload.Accepted {
				t.Fatalf("persisted verdict payload = %+v", payload)
			}
			verdictRecords++
		case "assistant_delta", "assistant":
			if rec.Content == "persisted final report" {
				reportRecords++
			}
		}
	}
	if verdictRecords != 1 || reportRecords != 1 {
		t.Fatalf("history verdict records=%d report records=%d, want 1 each", verdictRecords, reportRecords)
	}
	clientSub.Close()
	afterReconnect := rt.Agent.Usage.(*usage.Tracker).Snapshot(time.Now().UTC()).Session
	if afterReconnect.Calls != beforeSnap.Calls || afterReconnect.JudgeCalls != beforeSnap.JudgeCalls || afterReconnect.CostUSD != beforeSnap.CostUSD {
		t.Fatalf("reconnect changed usage: %+v, want %+v", afterReconnect, beforeSnap)
	}
}

func TestGoalInterruptedGatewayRestartPausesAndPreservesState(t *testing.T) {
	for _, phase := range []string{"active", "judging"} {
		t.Run(phase, func(t *testing.T) {
			g, dir := newGateway(t)
			s, err := g.Create(context.Background(), dir)
			if err != nil {
				t.Fatal(err)
			}
			s.Agent.JudgeModel = "judge-model"
			mainGate := make(chan struct{})
			judgeGate := make(chan struct{})
			mainProvider := newGatedProvider(gatedRound{text: "report before restart", gate: mainGate})
			judgeProvider := newGatedProvider(gatedRound{text: `{"completed":true,"feedback":"Done"}`, gate: judgeGate})
			s.Agent.Provider = mainProvider
			s.Agent.JudgeProvider = judgeProvider

			sub, err := g.Subscribe(s.Session.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			events := collectEvents(t, sub)
			if err := g.StartGoal(context.Background(), s.Session.ID, "Interrupted goal"); err != nil {
				t.Fatal(err)
			}
			mainProvider.awaitCall(t, 1)
			if phase == "judging" {
				close(mainGate)
				judgeProvider.awaitCall(t, 1)
				events.awaitGoalAction(t, "judging")
			}
			goalID := ""
			if status, err := g.GoalStatus(s.Session.ID); err == nil && status != nil {
				goalID = status.ID
			}
			sessionID := s.Session.ID
			sub.Close()
			if err := g.Shutdown(); err != nil {
				t.Fatal(err)
			}
			if phase == "active" {
				close(mainGate)
			}
			close(judgeGate)
			if goalID == "" {
				// The active status read happened before shutdown; the goal must
				// still have been persisted at StartGoal.
				t.Fatal("goal was not persisted before restart")
			}

			g2 := reopenGateway(t, dir)
			rt, err := g2.Resume(context.Background(), sessionID)
			if err != nil {
				t.Fatal(err)
			}
			status, err := g2.GoalStatus(sessionID)
			if err != nil {
				t.Fatal(err)
			}
			if status == nil || status.ID != goalID {
				t.Fatalf("restored goal = %+v", status)
			}
			if status.Status != "paused" || status.PausedReason == "" {
				t.Fatalf("restart status = %+v", status)
			}
			if phase == "judging" {
				if status.PausedReason != "gateway restarted during goal execution" || !strings.Contains(status.Notice, "paused after gateway restart") {
					t.Fatalf("judging restart status = %+v", status)
				}
			} else if !strings.Contains(status.PausedReason, "interrupted") {
				t.Fatalf("active restart status = %+v", status)
			}
			if phase == "judging" {
				if status.LastReport != "report before restart" || status.Rounds != 1 {
					t.Fatalf("judging restart lost report/rounds: %+v", status)
				}
			} else if status.LastReport != "" || status.Rounds != 0 {
				t.Fatalf("active restart unexpectedly advanced: %+v", status)
			}
			if len(status.Judging) != 0 {
				t.Fatalf("restart should not fabricate verdicts: %+v", status.Judging)
			}

			// A new goal after restart must start cleanly with a fresh unique ID.
			nextMain := newGatedProvider(gatedRound{text: "fresh report"})
			nextJudge := newGatedProvider(gatedRound{text: `{"completed":true,"feedback":"Fresh acceptance"}`})
			rt.Agent.Provider = nextMain
			rt.Agent.JudgeProvider = nextJudge
			nextSub, err := g2.Subscribe(sessionID, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer nextSub.Close()
			nextEvents := collectEvents(t, nextSub)
			if err := g2.StartGoal(context.Background(), sessionID, "Fresh goal"); err != nil {
				t.Fatal(err)
			}
			nextEvents.awaitGoalAction(t, "completed")
			fresh, err := g2.GoalStatus(sessionID)
			if err != nil {
				t.Fatal(err)
			}
			if fresh == nil || fresh.ID == goalID || fresh.Status != "completed" {
				t.Fatalf("fresh goal = %+v, previous ID %q", fresh, goalID)
			}
		})
	}
}

type lateJudgeProvider struct {
	started chan struct{}
	release chan struct{}
	done    chan struct{}
}

func newLateJudgeProvider() *lateJudgeProvider {
	return &lateJudgeProvider{started: make(chan struct{}), release: make(chan struct{}), done: make(chan struct{})}
}

func (p *lateJudgeProvider) Stream(context.Context, agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	close(p.started)
	out := make(chan agent.StreamEvent, 2)
	errs := make(chan error, 1)
	go func() {
		defer close(p.done)
		defer close(out)
		defer close(errs)
		<-p.release
		out <- agent.StreamEvent{TextDelta: `{"completed":true,"feedback":"Stale verdict that must be ignored"}`}
		out <- agent.StreamEvent{Finish: true}
	}()
	return out, errs
}

func TestGoalCancelAndStopDuringJudgingRejectStaleVerdict(t *testing.T) {
	for _, action := range []string{"cancel", "stop"} {
		t.Run(action, func(t *testing.T) {
			g, dir := newGateway(t)
			s, err := g.Create(context.Background(), dir)
			if err != nil {
				t.Fatal(err)
			}
			mainProvider := newGatedProvider(gatedRound{text: "final report"})
			judgeProvider := newLateJudgeProvider()
			s.Agent.Provider = mainProvider
			s.Agent.JudgeProvider = judgeProvider

			sub, err := g.Subscribe(s.Session.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer sub.Close()
			events := collectEvents(t, sub)
			if err := g.StartGoal(context.Background(), s.Session.ID, "Cancel judge goal"); err != nil {
				t.Fatal(err)
			}
			<-judgeProvider.started
			events.awaitGoalAction(t, "judging")

			if action == "cancel" {
				if err := g.Cancel(s.Session.ID); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := g.StopGoal(s.Session.ID); err != nil {
					t.Fatal(err)
				}
			}
			close(judgeProvider.release)
			<-judgeProvider.done
			stopped := events.awaitGoalAction(t, "stopped")
			if stopped.Goal == nil || stopped.Goal.Goal.Status != "stopped" {
				t.Fatalf("stopped event = %+v", stopped)
			}
			// Give any stale continuation a deterministic chance to run through
			// another main call; it must never happen.
			status, err := g.GoalStatus(s.Session.ID)
			if err != nil {
				t.Fatal(err)
			}
			if status == nil || status.Status != "stopped" || len(status.Judging) != 0 {
				t.Fatalf("status after %s = %+v", action, status)
			}
			if status.CompletedAt == nil {
				t.Fatalf("stopped goal missing completed_at: %+v", status)
			}
			if mainProvider.Calls() != 1 {
				t.Fatalf("stale verdict continued main provider: calls=%d", mainProvider.Calls())
			}
			snapSub, err := g.Subscribe(s.Session.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			snapshot := snapSub.Snapshot
			snapSub.Close()
			if action == "cancel" && !snapshot.Queue.Paused {
				t.Fatal("cancel during judging should pause the queue")
			}
		})
	}
}

func TestGoalSteeringDuringJudgingInvalidatesStaleVerdictAndContinues(t *testing.T) {
	g, dir := newGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	staleGate := make(chan struct{})
	mainProvider := newGatedProvider(
		gatedRound{text: "original report"},
		gatedRound{text: "steered report"},
	)
	judgeProvider := newGatedProvider(
		gatedRound{text: `{"completed":true,"feedback":"Stale acceptance"}`, gate: staleGate},
		gatedRound{text: `{"completed":true,"feedback":"Steered acceptance"}`},
	)
	s.Agent.Provider = mainProvider
	s.Agent.JudgeProvider = judgeProvider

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
	judgeProvider.awaitCall(t, 1)
	events.awaitGoalAction(t, "judging")

	if err := g.Steer(s.Session.ID, "Add the steering requirement"); err != nil {
		t.Fatal(err)
	}
	events.awaitGoalAction(t, "amended")
	mainProvider.awaitCall(t, 2)
	request := mainProvider.requestText(2)
	if !contains(request, "Original objective") || !contains(request, "Add the steering requirement") {
		t.Fatalf("steered judging continuation request missing objective/amendment: %q", request)
	}
	judgeProvider.awaitCall(t, 2)
	events.awaitGoalAction(t, "completed")

	status, err := g.GoalStatus(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if status == nil || status.Status != "completed" || status.Rounds != 2 || len(status.Amendments) != 1 {
		t.Fatalf("status = %+v", status)
	}
	if status.LastReport != "steered report" {
		t.Fatalf("last report = %q", status.LastReport)
	}
	if len(status.Judging) != 1 || status.Judging[0].Round != 2 || status.Judging[0].Verdict == nil || !status.Judging[0].Verdict.Completed {
		t.Fatalf("judging = %+v", status.Judging)
	}
	if status.Judging[0].Verdict.Feedback == "Stale acceptance" {
		t.Fatal("stale judge verdict was applied")
	}
	if mainProvider.Calls() != 2 || judgeProvider.Calls() != 2 {
		t.Fatalf("calls main=%d judge=%d, want 2 and 2", mainProvider.Calls(), judgeProvider.Calls())
	}
	if !contains(status.Objective, "Original objective") || !contains(status.EffectiveObjective, "Original objective") || !contains(status.EffectiveObjective, "Add the steering requirement") {
		t.Fatalf("amendment did not preserve original objective: %+v", status)
	}
}

func TestGoalSteeringValidationAndAtomicPersistenceFailure(t *testing.T) {
	g, dir := newGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	mainGate := make(chan struct{})
	mainProvider := newGatedProvider(
		gatedRound{text: "report", gate: mainGate},
		gatedRound{text: "should not run"},
	)
	judgeProvider := newGatedProvider(gatedRound{text: `{"completed":true,"feedback":"Accepted"}`})
	s.Agent.Provider = mainProvider
	s.Agent.JudgeProvider = judgeProvider

	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	events := collectEvents(t, sub)
	if err := g.StartGoal(context.Background(), s.Session.ID, "Atomic steering objective"); err != nil {
		t.Fatal(err)
	}
	mainProvider.awaitCall(t, 1)

	if err := g.Steer(s.Session.ID, "   "); err == nil {
		t.Fatal("expected whitespace steering to be rejected")
	}
	status, err := g.GoalStatus(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if status == nil || status.Status != "active" || len(status.Amendments) != 0 {
		t.Fatalf("empty steering mutated state: %+v", status)
	}

	blocker := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocker, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	validStore := s.Store
	s.Store = sessions.NewStore(blocker)
	if err := g.Steer(s.Session.ID, "must roll back on persistence failure"); err == nil {
		t.Fatal("expected steering persistence failure")
	}
	status, err = g.GoalStatus(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if status == nil || status.Status != "active" || len(status.Amendments) != 0 || status.EffectiveObjective != "Atomic steering objective" {
		t.Fatalf("failed steering was not rolled back: %+v", status)
	}
	s.Store = validStore
	close(mainGate)
	events.awaitGoalAction(t, "completed")
	if mainProvider.Calls() != 1 || judgeProvider.Calls() != 1 {
		t.Fatalf("rejected steering leaked into runtime: main=%d judge=%d", mainProvider.Calls(), judgeProvider.Calls())
	}
	request := mainProvider.requestText(1)
	if contains(request, "must roll back on persistence failure") {
		t.Fatalf("rolled back steering leaked into provider request: %q", request)
	}
}

type reducingCompactor struct{}

func (reducingCompactor) Compact(ctx context.Context, request agent.CompactionRequest) (agent.CompactionResult, error) {
	if err := ctx.Err(); err != nil {
		return agent.CompactionResult{}, err
	}
	if len(request.Messages) == 0 {
		return agent.CompactionResult{}, os.ErrInvalid
	}
	return agent.CompactionResult{
		Summary: "compacted task summary",
		Context: []agent.Message{{Role: "user", Content: "compacted task summary"}},
		Removed: len(request.Messages),
	}, nil
}

func TestGoalCompactionIsRejectedDuringJudging(t *testing.T) {
	g, dir := newGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Agent.Compactor = reducingCompactor{}
	judgeGate := make(chan struct{})
	mainProvider := newGatedProvider(gatedRound{text: "report"})
	judgeProvider := newGatedProvider(gatedRound{text: `{"completed":true,"feedback":"Complete"}`, gate: judgeGate})
	s.Agent.Provider = mainProvider
	s.Agent.JudgeProvider = judgeProvider
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	events := collectEvents(t, sub)
	if err := g.StartGoal(context.Background(), s.Session.ID, "Complete the task"); err != nil {
		t.Fatal(err)
	}
	judgeProvider.awaitCall(t, 1)
	events.awaitGoalAction(t, "judging")
	if _, err := g.Compact(context.Background(), s.Session.ID); !errors.Is(err, gateway.ErrBusy) {
		t.Fatalf("Compact during judging error = %v, want ErrBusy", err)
	}
	close(judgeGate)
	events.awaitGoalAction(t, "completed")
}

func TestGoalMalformedJudgeVerdictsNeverAccept(t *testing.T) {
	cases := map[string]string{
		"missing completed": `{"feedback":"no completed field"}`,
		"null completed":    `{"completed":null,"feedback":"null completed"}`,
		"string completed":  `{"completed":"true","feedback":"string completed"}`,
		"missing feedback":  `{"completed":true}`,
		"null feedback":     `{"completed":true,"feedback":null}`,
		"empty feedback":    `{"completed":true,"feedback":"   "}`,
		"not object":        `["completed",true]`,
		"malformed json":    `{"completed":true,"feedback":`,
		"unknown field":     `{"completed":true,"feedback":"accepted","extra":true}`,
		"empty verdict":     ``,
	}
	for name, verdict := range cases {
		t.Run(name, func(t *testing.T) {
			g, dir := newGateway(t)
			s, err := g.Create(context.Background(), dir)
			if err != nil {
				t.Fatal(err)
			}
			s.Agent.JudgeTimeout = 5 * time.Second
			mainProvider := newGatedProvider(gatedRound{text: "reported work"})
			judgeProvider := newGatedProvider(gatedRound{text: verdict})
			s.Agent.Provider = mainProvider
			s.Agent.JudgeProvider = judgeProvider

			sub, err := g.Subscribe(s.Session.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer sub.Close()
			events := collectEvents(t, sub)
			if err := g.StartGoal(context.Background(), s.Session.ID, "Malformed verdict objective"); err != nil {
				t.Fatal(err)
			}
			events.awaitGoalAction(t, "paused")

			status, err := g.GoalStatus(s.Session.ID)
			if err != nil {
				t.Fatal(err)
			}
			if status == nil || status.Status != "paused" || status.Status == "completed" {
				t.Fatalf("malformed verdict status = %+v", status)
			}
			if status.LastReport != "reported work" {
				t.Fatalf("last report not retained: %+v", status)
			}
			if len(status.Judging) != 1 || status.Judging[0].Verdict != nil || status.Judging[0].Error == "" {
				t.Fatalf("malformed verdict record = %+v", status.Judging)
			}
			if status.Notice == "" || status.PausedReason == "" {
				t.Fatalf("malformed verdict pause missing notice/reason: %+v", status)
			}
		})
	}
}

func TestGoalQueuedPromptsAndNewGoalsWaitForLifecycleEnd(t *testing.T) {
	g, dir := newGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	mainGate := make(chan struct{})
	judgeGate := make(chan struct{})
	mainProvider := newGatedProvider(
		gatedRound{text: "goal report", gate: mainGate},
		gatedRound{text: "queued ordinary response"},
		gatedRound{text: "second goal report"},
	)
	judgeProvider := newGatedProvider(
		gatedRound{text: `{"completed":true,"feedback":"Accepted"}`, gate: judgeGate},
		gatedRound{text: `{"completed":true,"feedback":"Second accepted"}`},
	)
	s.Agent.Provider = mainProvider
	s.Agent.JudgeProvider = judgeProvider

	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	events := collectEvents(t, sub)
	if err := g.StartGoal(context.Background(), s.Session.ID, "First goal"); err != nil {
		t.Fatal(err)
	}
	mainProvider.awaitCall(t, 1)
	if err := g.Queue(s.Session.ID, "wait for goal lifecycle"); err != nil {
		t.Fatal(err)
	}
	if err := g.StartGoal(context.Background(), s.Session.ID, "Queued new goal"); err == nil {
		t.Fatal("new goal must not replace an active goal")
	}
	close(mainGate)
	judgeProvider.awaitCall(t, 1)
	events.awaitGoalAction(t, "judging")
	if err := g.StartGoal(context.Background(), s.Session.ID, "Queued new goal during judging"); err == nil {
		t.Fatal("new goal must not start while judging")
	}
	if mainProvider.Calls() != 1 {
		t.Fatalf("queued prompt ran while judging: main calls=%d", mainProvider.Calls())
	}
	pending, err := g.PendingMessages(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].Text != "wait for goal lifecycle" {
		t.Fatalf("pending messages = %+v", pending)
	}

	close(judgeGate)
	events.awaitGoalAction(t, "completed")
	mainProvider.awaitCall(t, 2)
	events.awaitQueueAction(t, "scheduled")
	pending, err = g.PendingMessages(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("queued prompt still pending after lifecycle end: %+v", pending)
	}
	firstStatus, err := g.GoalStatus(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if firstStatus == nil || firstStatus.Status != "completed" {
		t.Fatalf("first goal status = %+v", firstStatus)
	}
}

func TestGoalNewGoalRequiresPreviousLifecycleEnd(t *testing.T) {
	g, dir := newGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	mainGate := make(chan struct{})
	judgeGate := make(chan struct{})
	mainProvider := newGatedProvider(
		gatedRound{text: "first report", gate: mainGate},
		gatedRound{text: "second report"},
	)
	judgeProvider := newGatedProvider(
		gatedRound{text: `{"completed":true,"feedback":"First accepted"}`, gate: judgeGate},
		gatedRound{text: `{"completed":true,"feedback":"Second accepted"}`},
	)
	s.Agent.Provider = mainProvider
	s.Agent.JudgeProvider = judgeProvider
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	events := collectEvents(t, sub)
	if err := g.StartGoal(context.Background(), s.Session.ID, "First goal"); err != nil {
		t.Fatal(err)
	}
	mainProvider.awaitCall(t, 1)
	if err := g.StartGoal(context.Background(), s.Session.ID, "Too early active"); err == nil {
		t.Fatal("new goal must not start while active")
	}
	close(mainGate)
	judgeProvider.awaitCall(t, 1)
	events.awaitGoalAction(t, "judging")
	if err := g.StartGoal(context.Background(), s.Session.ID, "Too early judging"); err == nil {
		t.Fatal("new goal must not start while judging")
	}
	close(judgeGate)
	events.awaitGoalAction(t, "completed")
	first, err := g.GoalStatus(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.StartGoal(context.Background(), s.Session.ID, "Second goal after lifecycle"); err != nil {
		t.Fatal(err)
	}
	events.awaitCount(t, "second goal completed", 1, func(ev gateway.Event) bool {
		return ev.Goal != nil && ev.Goal.Action == "completed" && ev.Goal.Goal.ID != first.ID
	})
	second, err := g.GoalStatus(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if second == nil || second.ID == first.ID || second.Status != "completed" {
		t.Fatalf("second goal status = %+v, first ID %q", second, first.ID)
	}
}

func TestGoalPromptGuidanceNotDuplicatedWithEmptyBasePrompt(t *testing.T) {
	g, dir := newGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Agent.SystemPrompt = ""
	firstGate := make(chan struct{})
	mainProvider := newGatedProvider(
		gatedRound{text: "first response", gate: firstGate},
		gatedRound{text: "steered report"},
	)
	judgeProvider := newGatedProvider(gatedRound{text: `{"completed":true,"feedback":"Accepted"}`})
	s.Agent.Provider = mainProvider
	s.Agent.JudgeProvider = judgeProvider

	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	events := collectEvents(t, sub)
	if err := g.StartGoal(context.Background(), s.Session.ID, "Empty base prompt objective"); err != nil {
		t.Fatal(err)
	}
	mainProvider.awaitCall(t, 1)
	if err := g.Steer(s.Session.ID, "Keep guidance single"); err != nil {
		t.Fatal(err)
	}
	close(firstGate)
	mainProvider.awaitCall(t, 2)
	request := mainProvider.requestText(2)
	if strings.Count(request, "Effective objective") != 1 {
		t.Fatalf("goal guidance duplicated in request: %q", request)
	}
	if strings.Count(request, "--- Goal Mode ---") != 1 {
		t.Fatalf("goal mode marker duplicated in request: %q", request)
	}
	events.awaitGoalAction(t, "completed")
}

func TestGoalQueuedPromptResumesAfterJudgePause(t *testing.T) {
	g, dir := newGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	mainGate := make(chan struct{})
	mainProvider := newGatedProvider(
		gatedRound{text: "goal report", gate: mainGate},
		gatedRound{text: "queued ordinary response"},
	)
	judgeProvider := newGatedProvider(gatedRound{err: os.ErrPermission})
	s.Agent.Provider = mainProvider
	s.Agent.JudgeProvider = judgeProvider

	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	events := collectEvents(t, sub)
	if err := g.StartGoal(context.Background(), s.Session.ID, "Pause with queued prompt"); err != nil {
		t.Fatal(err)
	}
	mainProvider.awaitCall(t, 1)
	if err := g.Queue(s.Session.ID, "queued follow-up"); err != nil {
		t.Fatal(err)
	}
	close(mainGate)
	paused := events.awaitGoalAction(t, "paused")
	if paused.Goal == nil || paused.Goal.Goal.Status != "paused" {
		t.Fatalf("paused event = %+v", paused)
	}
	mainProvider.awaitCall(t, 2)
	events.awaitQueueAction(t, "scheduled")
	events.awaitCount(t, "agent completed events", 2, func(ev gateway.Event) bool {
		return ev.Event.Type == agent.EventCompleted
	})
	pending, err := g.PendingMessages(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("queued prompt still pending after goal pause: %+v", pending)
	}
}

func TestGoalMalformedPersistedStateLoadErrors(t *testing.T) {
	cases := map[string]string{
		"empty":      "   ",
		"malformed":  "{not-json",
		"missing id": `{"objective":"no identity","status":"active"}`,
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			g, dir := newGateway(t)
			s, err := g.Create(context.Background(), dir)
			if err != nil {
				t.Fatal(err)
			}
			sessionID := s.Session.ID
			if err := s.Store.Append(sessionID, sessions.Record{Type: "goal_state", Content: content}); err != nil {
				t.Fatal(err)
			}
			if err := g.Shutdown(); err != nil {
				t.Fatal(err)
			}
			g2 := reopenGateway(t, dir)
			if _, err := g2.Resume(context.Background(), sessionID); err == nil {
				t.Fatal("expected malformed goal_state to fail resume")
			}
			if _, err := g2.GoalStatus(sessionID); err == nil {
				t.Fatal("session with malformed goal state must not be registered")
			}
		})
	}
}

func TestGoalInterruptedJudgingRestartPreservesVerdictAndUsage(t *testing.T) {
	g, dir := newGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Agent.Model = "main-model"
	s.Agent.JudgeModel = "judge-model"
	s.Agent.JudgeTimeout = 5 * time.Second
	setKnownTestPricing(t, s)
	judgeGate := make(chan struct{})
	mainGate := make(chan struct{})
	mainProvider := newGatedProvider(
		gatedRound{text: "first report", usage: &agent.Usage{InputTokens: 20, OutputTokens: 5}},
		gatedRound{text: "second report", gate: mainGate, usage: &agent.Usage{InputTokens: 30, OutputTokens: 6}},
	)
	judgeProvider := newGatedProvider(
		gatedRound{text: `{"completed":false,"feedback":"Improve the report with concrete verification"}`, usage: &agent.Usage{InputTokens: 100, OutputTokens: 20}},
		gatedRound{text: `{"completed":true,"feedback":"Never applied due to restart"}`, gate: judgeGate, usage: &agent.Usage{InputTokens: 200, OutputTokens: 30}},
	)
	s.Agent.Provider = trackedProvider(s, mainProvider, "main")
	s.Agent.JudgeProvider = trackedProvider(s, judgeProvider, "goal-judge")

	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	events := collectEvents(t, sub)
	if err := g.StartGoal(context.Background(), s.Session.ID, "Restart preserving verdict and usage"); err != nil {
		t.Fatal(err)
	}
	mainProvider.awaitCall(t, 1)
	judgeProvider.awaitCall(t, 1)
	events.awaitGoalAction(t, "rejected")
	mainProvider.awaitCall(t, 2)
	close(mainGate)
	judgeProvider.awaitCall(t, 2)
	events.awaitCount(t, "judging goal actions", 2, func(ev gateway.Event) bool {
		return ev.Goal != nil && ev.Goal.Action == "judging"
	})

	before, err := g.GoalStatus(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if before == nil || before.Status != "judging" || before.Rounds != 2 || len(before.Judging) != 1 || before.Judging[0].Verdict == nil || before.Judging[0].Verdict.Completed {
		t.Fatalf("status before restart = %+v", before)
	}
	if before.JudgingCalls != 1 || before.JudgingTokens != 120 || !before.JudgingCostKnown || before.LastReport != "second report" {
		t.Fatalf("usage/verdict before restart = %+v", before)
	}
	sessionID := s.Session.ID
	sub.Close()
	if err := g.Shutdown(); err != nil {
		t.Fatal(err)
	}
	close(judgeGate)

	g2 := reopenGateway(t, dir)
	rt, err := g2.Resume(context.Background(), sessionID)
	if err != nil {
		t.Fatal(err)
	}
	after, err := g2.GoalStatus(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if after == nil || after.Status != "paused" || after.PausedReason != "gateway restarted during goal execution" {
		t.Fatalf("status after restart = %+v", after)
	}
	if after.Rounds != 2 || after.LastReport != "second report" || len(after.Judging) != 1 || after.Judging[0].Verdict == nil || after.Judging[0].Verdict.Completed {
		t.Fatalf("verdict/report after restart = %+v", after)
	}
	if after.JudgingCalls != 1 || after.JudgingTokens != 120 || !after.JudgingCostKnown || after.JudgingCostUSD != before.JudgingCostUSD {
		t.Fatalf("usage after restart = %+v, want calls/tokens/cost from %+v", after, before)
	}
	snap := rt.Agent.Usage.(*usage.Tracker).Snapshot(time.Now().UTC()).Session
	if snap.JudgeCalls != 1 || snap.Calls != 3 || !snap.CostKnown {
		t.Fatalf("session usage after restart = %+v", snap)
	}
}

func TestGoalPersistenceFailuresAreSurfaced(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocker, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}

	t.Run("start goal persistence failure", func(t *testing.T) {
		g, dir := newGateway(t)
		s, err := g.Create(context.Background(), dir)
		if err != nil {
			t.Fatal(err)
		}
		mainProvider := newGatedProvider(gatedRound{text: "should not run"})
		s.Agent.Provider = mainProvider
		validStore := s.Store
		s.Store = sessions.NewStore(blocker)
		if err := g.StartGoal(context.Background(), s.Session.ID, "cannot persist"); err == nil {
			t.Fatal("expected persistence failure from StartGoal")
		}
		if mainProvider.Calls() != 0 {
			t.Fatalf("failed goal start still ran provider: calls=%d", mainProvider.Calls())
		}
		status, err := g.GoalStatus(s.Session.ID)
		if err != nil {
			t.Fatal(err)
		}
		if status != nil {
			t.Fatalf("failed goal start left goal state: %+v", status)
		}
		s.Store = validStore
	})

	t.Run("turn persistence failure pauses without judging and surfaces error", func(t *testing.T) {
		g, dir := newGateway(t)
		s, err := g.Create(context.Background(), dir)
		if err != nil {
			t.Fatal(err)
		}
		mainGate := make(chan struct{})
		mainProvider := newGatedProvider(gatedRound{text: "report", gate: mainGate})
		judgeProvider := newGatedProvider(gatedRound{text: `{"completed":true,"feedback":"Accepted"}`})
		s.Agent.Provider = mainProvider
		s.Agent.JudgeProvider = judgeProvider
		sub, err := g.Subscribe(s.Session.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer sub.Close()
		events := collectEvents(t, sub)
		if err := g.StartGoal(context.Background(), s.Session.ID, "persist judging failure"); err != nil {
			t.Fatal(err)
		}
		mainProvider.awaitCall(t, 1)
		validStore := s.Store
		s.Store = sessions.NewStore(blocker)
		close(mainGate)
		events.awaitGoalAction(t, "paused")
		status, err := g.GoalStatus(s.Session.ID)
		if err != nil {
			t.Fatal(err)
		}
		if status == nil || status.Status != "paused" || status.JudgingCalls != 0 || judgeProvider.Calls() != 0 {
			t.Fatalf("status after judging persistence failure = %+v judgeCalls=%d", status, judgeProvider.Calls())
		}
		if !contains(strings.ToLower(status.PausedReason), "persist") || !contains(status.Notice, "Persistence failed") {
			t.Fatalf("persistence failure not surfaced: reason=%q notice=%q", status.PausedReason, status.Notice)
		}
		s.Store = validStore
	})
}
