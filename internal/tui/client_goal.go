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

func goalStatusLine(g *client.Goal) string {
	cost := "unknown"
	if g.JudgingCostKnown {
		cost = fmt.Sprintf("$%.4f", g.JudgingCostUSD)
	}
	return fmt.Sprintf("goal %s · round %d/%s · elapsed %s · judge %s · objective %s · effective %s", g.Status, g.Rounds, goalRoundLimit(g.MaxRounds), time.Duration(g.ElapsedSeconds)*time.Second, cost, g.Objective, g.EffectiveObjective)
}

func (m *Model) showGoal(g *client.Goal) {
	if g == nil {
		m.clientGoal = nil
		m.status = "no goal in this session"
		return
	}
	m.clientGoal = g
	m.status = goalStatusLine(g)
}

func (m *Model) restoreGoalHistory(records []client.HistoryRecord) {
	for _, record := range records {
		if record.Type != "goal_verdict" {
			continue
		}
		var persisted struct {
			GoalID   string        `json:"goal_id"`
			Round    int           `json:"round"`
			Report   string        `json:"report"`
			Verdict  *goal.Verdict `json:"verdict"`
			Error    string        `json:"error"`
			Accepted bool          `json:"accepted"`
		}
		if json.Unmarshal([]byte(record.Content), &persisted) == nil && persisted.Round > 0 {
			if persisted.Verdict == nil && persisted.Accepted {
				persisted.Verdict = &goal.Verdict{Completed: true, Feedback: "Accepted"}
			}
			m.appendGoalRecord(persisted.GoalID, persisted.Round, persisted.Report, persisted.Verdict, persisted.Error)
		}
	}
}

func (m *Model) applyGoal(g *client.Goal) {
	if m.panes == nil {
		return
	}
	if g == nil {
		m.clientGoal = nil
		return
	}
	m.clientGoal = g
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
	m.showGoal(&g)
}

func goalRecordKey(goalID string, round int, report string) string {
	if goalID == "" {
		return fmt.Sprintf("goal-round:%d:%s", round, report)
	}
	return fmt.Sprintf("goal-round:%s:%d:%s", goalID, round, report)
}

func (m *Model) appendGoalRecord(goalID string, round int, report string, verdict *goal.Verdict, judgeErr string) {
	if m.panes == nil || m.panes.Panes[ChatPaneID] == nil || round <= 0 {
		return
	}
	p := m.panes.Panes[ChatPaneID]
	key := goalRecordKey(goalID, round, report)
	verdictKey := key + ":verdict"
	reportIndex, verdictIndex := -1, -1
	findBlocks := func(recordKey, recordVerdictKey string) {
		for i := range p.Blocks {
			switch p.Blocks[i].GoalKey {
			case recordKey:
				reportIndex = i
			case recordVerdictKey:
				verdictIndex = i
			}
		}
	}
	findBlocks(key, verdictKey)
	if goalID != "" && reportIndex < 0 && verdictIndex < 0 {
		legacyKey := goalRecordKey("", round, report)
		findBlocks(legacyKey, legacyKey+":verdict")
		if reportIndex >= 0 || verdictIndex >= 0 {
			key = legacyKey
			verdictKey = legacyKey + ":verdict"
		}
	}
	if report != "" && reportIndex < 0 {
		// Live streaming or persisted assistant records may already contain the
		// final report as an untagged assistant block. Reuse it in place so the
		// snapshot or goal verdict never renders a duplicate report after it.
		for i := len(p.Blocks) - 1; i >= 0; i-- {
			block := &p.Blocks[i]
			if block.GoalKey == "" && block.Kind == "message" && block.Role == "assistant" && block.Content == report {
				block.GoalKey = key
				reportIndex = i
				p.renderCache = nil
				break
			}
		}
	}
	if report != "" && reportIndex < 0 {
		p.Blocks = append(p.Blocks, ChatBlock{Kind: "message", Role: "assistant", Content: report, GoalKey: key})
		p.renderCache = nil
	}
	if verdict != nil || judgeErr != "" {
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
		content := fmt.Sprintf("Round %d · %s", round, text)
		if verdictIndex >= 0 {
			if p.Blocks[verdictIndex].Content != content {
				p.Blocks[verdictIndex].Content = content
				p.renderCache = nil
			}
		} else {
			p.Blocks = append(p.Blocks, ChatBlock{Kind: "goal_verdict", Content: content, GoalKey: verdictKey})
			p.renderCache = nil
		}
	}
	if m.goalChatKeys == nil {
		m.goalChatKeys = make(map[string]struct{})
	}
	m.goalChatKeys[key] = struct{}{}
	if m.chatFollow {
		p.Scroll = -1
	}
}

func goalRoundLimit(rounds int) string {
	if rounds == 0 {
		return "∞"
	}
	return fmt.Sprint(rounds)
}
