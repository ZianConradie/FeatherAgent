package tui

import (
	"context"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/featheragent/featheragent/internal/client"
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
	m.status = fmt.Sprintf("goal %s · round %d/%s · %s", g.Status, g.Rounds, goalRoundLimit(g.MaxRounds), g.EffectiveObjective)
}

func goalRoundLimit(rounds int) string {
	if rounds == 0 {
		return "∞"
	}
	return fmt.Sprint(rounds)
}
