package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/goal"
)

type clientGoalMsg struct {
	session string
	goal    *client.Goal
	err     error
}
type clientGoalActionMsg struct {
	session string
	err     error
}

func (m *Model) goalCommand(argument string) tea.Cmd {
	if m.executionAPI == nil {
		m.status = "goal mode requires a gateway-backed session"
		return nil
	}
	api, id := m.executionAPI, m.executionSession
	argument = strings.TrimSpace(argument)
	if argument == "status" || argument == "" {
		return func() tea.Msg {
			g, err := api.GoalStatus(context.Background(), id)
			return clientGoalMsg{session: id, goal: g, err: err}
		}
	}
	if argument == "stop" {
		return func() tea.Msg { return clientGoalActionMsg{session: id, err: api.StopGoal(context.Background(), id)} }
	}
	return func() tea.Msg {
		return clientGoalActionMsg{session: id, err: api.StartGoal(context.Background(), id, argument)}
	}
}

func (m *Model) showGoal(g *client.Goal) {
	if g == nil {
		m.status = "no goal in this session"
		return
	}
	cost := "unknown"
	if g.JudgingCostKnown {
		cost = fmt.Sprintf("$%.4f", g.JudgingCostUSD)
	}
	m.status = fmt.Sprintf("goal %s · round %d/%s · elapsed %s · judge %s · %s", g.Status, g.Rounds, goalRoundLimit(g.MaxRounds), time.Duration(g.ElapsedSeconds)*time.Second, cost, g.EffectiveObjective)
}

func (m *Model) restoreGoalHistory(records []client.HistoryRecord) {
	for _, record := range records {
		if record.Type != "goal_verdict" {
			continue
		}
		var persisted struct {
			Round    int           `json:"round"`
			Report   string        `json:"report"`
			Verdict  *goal.Verdict `json:"verdict"`
			Error    string        `json:"error"`
			Accepted bool          `json:"accepted"`
		}
		if json.Unmarshal([]byte(record.Content), &persisted) == nil {
			if persisted.Verdict == nil && persisted.Accepted {
				persisted.Verdict = &goal.Verdict{Completed: true, Feedback: "Accepted"}
			}
			m.appendGoalRecord("persisted", persisted.Round, persisted.Report, persisted.Verdict, persisted.Error)
		}
	}
}

func (m *Model) applyGoal(g *client.Goal) {
	if g == nil || m.panes == nil {
		return
	}
	m.clientGoal = g
	if m.goalChatKeys == nil {
		m.goalChatKeys = map[string]struct{}{}
	}
	for _, record := range g.Judging {
		m.appendGoalRecord(g.ID, record.Round, record.Report, record.Verdict, record.Error)
	}
	if g.Rounds > 0 && g.LastReport != "" {
		m.appendGoalRecord(g.ID, g.Rounds, g.LastReport, nil, "")
	}
	if m.chatFollow {
		m.panes.Panes[ChatPaneID].Scroll = -1
	}
}

func (m *Model) applyGoalUpdate(update client.GoalUpdate) {
	g := update.Goal
	m.applyGoal(&g)
	if update.Round > 0 {
		m.appendGoalRecord(g.ID, update.Round, update.Report, update.Verdict, update.Error)
	}
}

func (m *Model) appendGoalRecord(goalID string, round int, report string, verdict *goal.Verdict, judgeErr string) {
	if m.panes == nil || m.panes.Panes[ChatPaneID] == nil || round <= 0 {
		return
	}
	key := fmt.Sprintf("goal:%s:%d", goalID, round)
	if m.goalChatKeys == nil {
		m.goalChatKeys = map[string]struct{}{}
	}
	if _, exists := m.goalChatKeys[key]; exists {
		return
	}
	m.goalChatKeys[key] = struct{}{}
	if report != "" {
		m.panes.Panes[ChatPaneID].Blocks = append(m.panes.Panes[ChatPaneID].Blocks, ChatBlock{Kind: "goal_report", Content: report, GoalKey: key})
	}
	text := "Judge verdict unavailable"
	if verdict != nil {
		text = "Rejected"
		if verdict.Completed {
			text = "Accepted"
		}
		if verdict.Feedback != "" {
			text += " · " + verdict.Feedback
		}
	}
	if judgeErr != "" {
		text = "Judge error · " + judgeErr
	}
	m.panes.Panes[ChatPaneID].Blocks = append(m.panes.Panes[ChatPaneID].Blocks, ChatBlock{Kind: "goal_verdict", Content: fmt.Sprintf("Round %d · %s", round, text), GoalKey: key + ":verdict"})
	m.panes.Panes[ChatPaneID].renderCache = nil
	if m.chatFollow {
		m.panes.Panes[ChatPaneID].Scroll = -1
	}
}

func goalRoundLimit(rounds int) string {
	if rounds == 0 {
		return "∞"
	}
	return fmt.Sprint(rounds)
}
