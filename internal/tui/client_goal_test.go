package tui

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/goal"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/usage"
)

func TestGoalRecordsRenderAndDeduplicate(t *testing.T) {
	m := New(nil)
	verdict := &goal.Verdict{Feedback: "Needs more detail"}
	m.appendGoalRecord("g1", 1, "First report", verdict, "")
	m.appendGoalRecord("g1", 1, "First report", verdict, "")
	p := m.panes.Panes[ChatPaneID]
	if len(p.Blocks) != 2 || p.Blocks[0].Kind != "message" || p.Blocks[0].Role != "assistant" || p.Blocks[1].Kind != "goal_verdict" {
		t.Fatalf("blocks = %#v", p.Blocks)
	}
}

func TestGoalVerdictsCollapseIndependently(t *testing.T) {
	m := New(nil)
	m.width, m.height = 100, 40
	m.panes.Resize(100, 33)
	m.appendGoalRecord("g1", 1, "report one", &goal.Verdict{Feedback: "one"}, "")
	m.appendGoalRecord("g1", 2, "report two", &goal.Verdict{Feedback: "two"}, "")
	p := m.panes.Panes[ChatPaneID]
	p.Blocks[1].Expanded, p.Blocks[3].Expanded = true, true
	m.changeBlockExpansion(p, 1, false)
	if p.Blocks[1].Expanded || !p.Blocks[3].Expanded {
		t.Fatalf("verdict expansion states = %v, %v", p.Blocks[1].Expanded, p.Blocks[3].Expanded)
	}
}

func TestRestoreClientHistoryPreservesGoalChronology(t *testing.T) {
	m := New(nil)
	older := `{"round":1,"report":"older report","verdict":{"feedback":"retry"}}`
	newer := `{"round":2,"report":"newer report","verdict":{"completed":true}}`
	m.restoreClientHistoryRecords(m.panes.Panes[ChatPaneID], []client.HistoryRecord{{Type: "user_message", Content: "before"}, {Type: "goal_verdict", Content: older}, {Type: "user_message", Content: "between"}, {Type: "goal_verdict", Content: newer}, {Type: "user_message", Content: "after"}})
	blocks := m.panes.Panes[ChatPaneID].Blocks
	if len(blocks) != 7 || blocks[0].Content != "before" || blocks[1].Content != "older report" || blocks[3].Content != "between" || blocks[4].Content != "newer report" || blocks[6].Content != "after" {
		t.Fatalf("goal/chat chronology lost: %#v", blocks)
	}
}

func TestPersistedGoalRecordsDeduplicateAndSnapshotAddsNewRound(t *testing.T) {
	m := New(nil)
	persisted := `{"round":1,"report":"persisted report","verdict":{"feedback":"retry"}}`
	m.restoreClientHistory([]client.HistoryRecord{{Type: "goal_verdict", Content: persisted}, {Type: "goal_verdict", Content: persisted}})
	m.applyGoal(&client.Goal{ID: "active", Rounds: 2, Judging: []goal.JudgeRecord{{Round: 1, Report: "persisted report", Verdict: &goal.Verdict{Feedback: "retry"}}, {Round: 2, Report: "live report", Verdict: &goal.Verdict{Completed: true}}}})
	blocks := m.panes.Panes[ChatPaneID].Blocks
	verdicts := 0
	for _, block := range blocks {
		if block.Kind == "goal_verdict" {
			verdicts++
		}
	}
	if verdicts != 2 || len(blocks) != 4 {
		t.Fatalf("history/snapshot merge = %#v", blocks)
	}
}

func TestGoalStatusIncludesObjectiveRoundsElapsedAndCost(t *testing.T) {
	m := New(nil)
	m.showGoal(&client.Goal{Status: "judging", Objective: "original", EffectiveObjective: "amended", Rounds: 2, MaxRounds: 4, ElapsedSeconds: 65, JudgingCostKnown: true, JudgingCostUSD: 0.125})
	for _, want := range []string{"original", "amended", "round 2/4", "1m5s", "$0.1250"} {
		if !strings.Contains(m.status, want) {
			t.Errorf("status %q missing %q", m.status, want)
		}
	}
}

type goalCommandAPI struct {
	client.API
	statusCalls, stopCalls    int
	startedSession, objective string
}

func (a *goalCommandAPI) StartGoal(_ context.Context, session, objective string) error {
	a.startedSession, a.objective = session, objective
	return nil
}
func (a *goalCommandAPI) GoalStatus(context.Context, string) (*client.Goal, error) {
	a.statusCalls++
	return nil, nil
}
func (a *goalCommandAPI) StopGoal(context.Context, string) error {
	a.stopCalls++
	return nil
}

func TestGoalCommandRoutesStartStatusAndStop(t *testing.T) {
	api := &goalCommandAPI{}
	m := New(nil)
	m.executionAPI, m.executionSession = api, "session-1"
	if msg := m.goalCommand("Build it")(); msg.(clientGoalActionMsg).err != nil || api.startedSession != "session-1" || api.objective != "Build it" {
		t.Fatalf("start was not routed: %#v", msg)
	}
	if msg := m.goalCommand("status")(); msg.(clientGoalMsg).err != nil || api.statusCalls != 1 {
		t.Fatalf("status was not routed: %#v", msg)
	}
	if msg := m.goalCommand("stop")(); msg.(clientGoalActionMsg).err != nil || api.stopCalls != 1 {
		t.Fatalf("stop was not routed: %#v", msg)
	}
}

func TestApplyGoalSnapshotAfterHistoryRestoresOneVerdict(t *testing.T) {
	m := New(nil)
	persisted := `{"round":1,"report":"report one","verdict":{"feedback":"retry"}}`
	m.restoreClientHistory([]client.HistoryRecord{{Type: "goal_verdict", Content: persisted}})
	m.applyGoal(&client.Goal{ID: "g1", Status: "judging", Objective: "objective", EffectiveObjective: "objective", Rounds: 1, Judging: []goal.JudgeRecord{{Round: 1, Report: "report one", Verdict: &goal.Verdict{Feedback: "retry"}}}})
	blocks := m.panes.Panes[ChatPaneID].Blocks
	if len(blocks) != 2 || blocks[1].Kind != "goal_verdict" {
		t.Fatalf("history/snapshot merge = %#v", blocks)
	}
}

func TestRestoreGoalHistoryIgnoresMalformedRecords(t *testing.T) {
	m := New(nil)
	m.restoreGoalHistory([]client.HistoryRecord{{Type: "goal_verdict", Content: "{"}})
	if len(m.panes.Panes[ChatPaneID].Blocks) != 0 {
		t.Fatal("malformed goal record was rendered")
	}
}

func TestGoalSnapshotCanRestoreVerdictWithoutHistory(t *testing.T) {
	m := New(nil)
	m.applyGoal(&client.Goal{ID: "g1", Status: "judging", Judging: []goal.JudgeRecord{{Round: 1, Report: "snapshot report", Verdict: &goal.Verdict{Feedback: "retry"}}}})
	if blocks := m.panes.Panes[ChatPaneID].Blocks; len(blocks) != 2 || blocks[1].Kind != "goal_verdict" {
		t.Fatalf("snapshot verdicts = %#v", blocks)
	}
}

func TestGoalVerdictUpdatesPendingRoundWithoutDuplicatingReport(t *testing.T) {
	m := New(nil)
	m.applyGoalUpdate(client.GoalUpdate{
		Round: 1, Report: "report one",
		Goal: client.Goal{ID: "g1", Status: goal.StatusJudging, Objective: "obj", EffectiveObjective: "obj", Rounds: 1, MaxRounds: 2, LastReport: "report one"},
	})
	p := m.panes.Panes[ChatPaneID]
	if len(p.Blocks) != 1 || p.Blocks[0].Kind != "message" || p.Blocks[0].Role != "assistant" || p.Blocks[0].Content != "report one" {
		t.Fatalf("pending judging blocks = %#v", p.Blocks)
	}
	m.applyGoalUpdate(client.GoalUpdate{
		Round: 1, Report: "report one", Verdict: &goal.Verdict{Feedback: "more"},
		Goal: client.Goal{ID: "g1", Status: goal.StatusActive, Objective: "obj", EffectiveObjective: "obj", Rounds: 1, MaxRounds: 2, LastReport: "report one", Judging: []goal.JudgeRecord{{Round: 1, Report: "report one", Verdict: &goal.Verdict{Feedback: "more"}}}},
	})
	if len(p.Blocks) != 2 || p.Blocks[0].GoalKey != p.Blocks[1].GoalKey[:len(p.Blocks[1].GoalKey)-len(":verdict")] {
		t.Fatalf("rejected verdict blocks = %#v", p.Blocks)
	}
	if p.Blocks[1].Kind != "goal_verdict" || !strings.Contains(p.Blocks[1].Content, "Rejected · more") {
		t.Fatalf("rejected verdict content = %#v", p.Blocks[1])
	}
	m.applyGoalUpdate(client.GoalUpdate{
		Round: 1, Report: "report one", Verdict: &goal.Verdict{Completed: true, Feedback: "done"},
		Goal: client.Goal{ID: "g1", Status: goal.StatusCompleted, Objective: "obj", EffectiveObjective: "obj", Rounds: 1, MaxRounds: 2, LastReport: "report one", Judging: []goal.JudgeRecord{{Round: 1, Report: "report one", Verdict: &goal.Verdict{Completed: true, Feedback: "done"}}}},
	})
	if len(p.Blocks) != 2 || !strings.Contains(p.Blocks[1].Content, "Accepted · done") {
		t.Fatalf("updated verdict blocks = %#v", p.Blocks)
	}
	// A different report in the same round is a separate record.
	m.appendGoalRecord("g1", 1, "different report", &goal.Verdict{Completed: true}, "")
	if len(p.Blocks) != 4 || p.Blocks[2].Content != "different report" || p.Blocks[3].Kind != "goal_verdict" {
		t.Fatalf("same-round different report blocks = %#v", p.Blocks)
	}
}

func TestRestoreClientHistoryRecordsReplaysReasoningOnce(t *testing.T) {
	m := New(nil)
	m.restoreClientHistoryRecords(m.panes.Panes[ChatPaneID], []client.HistoryRecord{
		{Type: "user_message", Content: "question"},
		{Type: "reasoning_block", Content: "thought", Duration: 2 * time.Second},
		{Type: "assistant_delta", Content: "answer"},
	})
	blocks := m.panes.Panes[ChatPaneID].Blocks
	if len(blocks) != 3 || blocks[0].Content != "question" || blocks[1].Kind != "reasoning" || blocks[1].Duration != 2*time.Second || !blocks[1].Finished || blocks[2].Content != "answer" {
		t.Fatalf("restored chronological blocks = %#v", blocks)
	}
}

func TestOlderHistoryPagePrependingDoesNotDuplicateBlocks(t *testing.T) {
	m := New(nil)
	m.executionSession = "s1"
	p := m.panes.Panes[ChatPaneID]
	p.Blocks = []ChatBlock{{Kind: "message", Role: "assistant", Content: "newer"}}
	m.applyClientOlderHistory(clientOlderHistoryMsg{
		session: "s1", gen: m.clientHistoryGen, offset: 0, total: 3,
		records: []client.HistoryRecord{
			{Type: "user_message", Content: "older-1"},
			{Type: "user_message", Content: "older-2"},
		},
	})
	if len(p.Blocks) != 3 || p.Blocks[0].Content != "older-1" || p.Blocks[1].Content != "older-2" || p.Blocks[2].Content != "newer" {
		t.Fatalf("prepended blocks = %#v", p.Blocks)
	}
}

func TestPersistentGoalIndicatorVisibleInStatusBar(t *testing.T) {
	m := New(nil)
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 30})
	panesBefore := len(m.panes.Panes)
	m.applyGoal(&client.Goal{ID: "g1", Status: goal.StatusJudging, Objective: "original objective", EffectiveObjective: "amended objective", Rounds: 2, MaxRounds: 4, ElapsedSeconds: 65, JudgingCostKnown: true, JudgingCostUSD: 0.125})
	if len(m.panes.Panes) != panesBefore {
		t.Fatalf("goal indicator added panes: before=%d after=%d", panesBefore, len(m.panes.Panes))
	}
	view := ansi.Strip(m.View())
	for _, want := range []string{"goal judging", "round 2/4", "1m5s", "$0.1250", "original objective", "amended objective"} {
		if !strings.Contains(view, want) {
			t.Errorf("persistent goal indicator missing %q in %q", want, view)
		}
	}
}

func TestGoalStateIsClearedAcrossSessionsAndStaleMessagesIgnored(t *testing.T) {
	m := New(nil)
	m.executionSession = "current"
	m.applyGoal(&client.Goal{ID: "g1", Status: goal.StatusActive, Objective: "current objective", EffectiveObjective: "current objective"})
	m.Update(clientGoalMsg{session: "other", goal: &client.Goal{ID: "g2", Status: goal.StatusActive, Objective: "stale objective", EffectiveObjective: "stale objective"}})
	if m.clientGoal == nil || m.clientGoal.Objective != "current objective" {
		t.Fatalf("stale goal message replaced current goal: %#v", m.clientGoal)
	}
	m.clearPreviousSessionState()
	if m.clientGoal != nil || m.goalChatKeys != nil {
		t.Fatalf("session switch retained goal state: goal=%#v keys=%v", m.clientGoal, m.goalChatKeys)
	}
}

func TestAttachRestoresPersistedGoalStateAndChronologicalHistory(t *testing.T) {
	root := t.TempDir()
	store := sessions.NewStore(filepath.Join(root, "sessions"))
	usageStore := usage.NewStore(filepath.Join(root, "usage.jsonl"))
	g1, err := gateway.New(gateway.Options{Store: store, UsageStore: usageStore})
	if err != nil {
		t.Fatal(err)
	}
	rt, err := g1.Create(context.Background(), root)
	if err != nil {
		_ = g1.Shutdown()
		t.Fatal(err)
	}
	id := rt.Session.ID
	base := time.Now().UTC().Add(-2 * time.Minute).Truncate(time.Second)
	end := base.Add(65 * time.Second)
	verdict := &goal.Verdict{Completed: false, Feedback: "needs tests"}
	state := goal.State{
		ID: "goal-1", Objective: "ship v1", Effective: "ship v1", JudgeModel: "mock",
		MaxRounds: 4, Rounds: 1, Status: goal.StatusStopped,
		StartedAt: base, UpdatedAt: end, CompletedAt: &end,
		LastReport:     "draft report",
		Judging:        []goal.JudgeRecord{{Round: 1, Report: "draft report", Verdict: verdict}},
		JudgingCostUSD: 0.125, JudgingCostKnown: true,
	}
	stateData, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	verdictData, err := json.Marshal(struct {
		Round   int           `json:"round"`
		Report  string        `json:"report"`
		Verdict *goal.Verdict `json:"verdict"`
	}{1, "draft report", verdict})
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range []sessions.Record{
		{Type: "user_message", Content: "question"},
		{Type: "goal_verdict", Content: string(verdictData)},
		{Type: "goal_state", Content: string(stateData)},
		{Type: "assistant_delta", Content: "final answer"},
	} {
		if err := store.Append(id, record); err != nil {
			t.Fatal(err)
		}
	}
	if err := g1.Shutdown(); err != nil {
		t.Fatal(err)
	}
	g2, err := gateway.New(gateway.Options{Store: store, UsageStore: usageStore})
	if err != nil {
		t.Fatal(err)
	}
	defer g2.Shutdown()
	if _, err := g2.Resume(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	api := client.NewGatewayAdapter(g2, store)
	m, err := NewClientModel(api, id)
	if err != nil {
		t.Fatal(err)
	}
	defer m.CloseClient()
	if m.clientGoal == nil || m.clientGoal.Objective != "ship v1" || m.clientGoal.Status != goal.StatusStopped {
		t.Fatalf("attached goal = %#v", m.clientGoal)
	}
	for _, want := range []string{"goal stopped", "round 1/4", "1m5s", "$0.1250", "ship v1"} {
		if !strings.Contains(m.status, want) {
			t.Errorf("attached status %q missing %q", m.status, want)
		}
	}
	blocks := m.panes.Panes[ChatPaneID].Blocks
	if len(blocks) != 4 || blocks[0].Content != "question" || blocks[1].Content != "draft report" || blocks[1].Role != "assistant" || blocks[2].Kind != "goal_verdict" || !strings.Contains(blocks[2].Content, "Rejected · needs tests") || blocks[3].Content != "final answer" {
		t.Fatalf("attached chronological blocks = %#v", blocks)
	}
}

func TestGoalStreamedReportIsReusedForSnapshotAndVerdict(t *testing.T) {
	m := New(nil)
	p := m.panes.Panes[ChatPaneID]
	p.Blocks = append(p.Blocks, ChatBlock{Kind: "message", Role: "assistant", Content: "streamed final report"})
	m.applyGoalUpdate(client.GoalUpdate{
		Action:  "completed",
		Goal:    client.Goal{ID: "g1", Status: "completed", Rounds: 1, LastReport: "streamed final report"},
		Round:   1,
		Report:  "streamed final report",
		Verdict: &goal.Verdict{Completed: true, Feedback: "Accepted"},
	})
	m.applyGoal(&client.Goal{ID: "g1", Status: "completed", Rounds: 1, LastReport: "streamed final report", Judging: []goal.JudgeRecord{{Round: 1, Report: "streamed final report", Verdict: &goal.Verdict{Completed: true, Feedback: "Accepted"}}}})
	if len(p.Blocks) != 2 || p.Blocks[0].Content != "streamed final report" || p.Blocks[0].GoalKey == "" || p.Blocks[1].Kind != "goal_verdict" {
		t.Fatalf("streamed report was duplicated or misordered: %#v", p.Blocks)
	}
}

func TestPersistedAssistantReportAndGoalVerdictRenderOnceInOrder(t *testing.T) {
	m := New(nil)
	m.restoreClientHistoryRecords(m.panes.Panes[ChatPaneID], []client.HistoryRecord{
		{Type: "user_message", Content: "do the work"},
		{Type: "assistant", Content: "persisted final report"},
		{Type: "goal_verdict", Content: `{"goal_id":"g1","round":1,"report":"persisted final report","verdict":{"completed":true,"feedback":"Accepted"},"accepted":true}`},
	})
	blocks := m.panes.Panes[ChatPaneID].Blocks
	if len(blocks) != 3 || blocks[0].Role != "user" || blocks[1].Content != "persisted final report" || blocks[1].GoalKey == "" || blocks[2].Kind != "goal_verdict" {
		t.Fatalf("persisted goal chronology = %#v", blocks)
	}
}
