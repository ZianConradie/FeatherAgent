package tui

import (
	"context"
	"fmt"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/tui/layout"
	"strings"
)

type clientSubagentsMsg struct {
	session string
	items   []client.Subagent
	err     error
}
type clientSubagentActionMsg struct {
	session string
	err     error
}

func (m *Model) refreshClientSubagents() tea.Cmd {
	api, id := m.executionAPI, m.executionSession
	return func() tea.Msg {
		x, e := api.ListSubagents(context.Background(), id)
		return clientSubagentsMsg{session: id, items: x, err: e}
	}
}
func (m *Model) attachClientSubagent(id string) tea.Cmd {
	api, sid := m.executionAPI, m.executionSession
	return func() tea.Msg {
		x, e := api.GetSubagent(context.Background(), sid, id)
		if e != nil {
			return clientSubagentsMsg{session: sid, err: e}
		}
		return clientSubagentsMsg{session: sid, items: []client.Subagent{x}}
	}
}
func (m *Model) renderClientSubagents(items []client.Subagent) {
	seen := map[string]bool{}
	for _, x := range items {
		seen[x.ID] = true
		pid := layout.ID("subagent-" + x.ID)
		var body strings.Builder
		fmt.Fprintf(&body, "%s\n\nTask:\n%s\n\nStatus: %s", x.Profile, x.Task, x.Status)
		if x.Result != "" {
			fmt.Fprintf(&body, "\n\nResult:\n%s", x.Result)
		}
		if x.Usage != nil {
			fmt.Fprintf(&body, "\n\nUsage: %+v", x.Usage)
		}
		for _, ev := range x.History {
			if ev.Text != "" {
				body.WriteString("\n" + ev.Text)
			}
		}
		status := PaneRunning
		if strings.Contains(string(x.Status), "completed") {
			status = PaneCompleted
		} else if strings.Contains(string(x.Status), "failed") || strings.Contains(string(x.Status), "cancelled") {
			status = PaneFailed
		}
		m.panes.Add(Pane{ID: pid, Tool: "subagent", Kind: "subagent", Title: x.Profile + " · " + x.ID, Content: body.String(), Status: status})
		m.nestedPane[x.ID] = pid
		m.nestedIDs[pid] = x.ID
	}
	for id, pid := range m.nestedPane {
		if !seen[id] {
			m.panes.Remove(pid)
			delete(m.nestedPane, id)
			delete(m.nestedIDs, pid)
		}
	}
	if m.focus != "" {
		m.activateFocusedClientInteraction()
	}
}
func (m *Model) clientSubagentAction(id, action, text string) tea.Cmd {
	api, sid := m.executionAPI, m.executionSession
	return func() tea.Msg {
		var e error
		switch action {
		case "message":
			e = api.MessageSubagent(context.Background(), sid, id, text)
		case "steer":
			e = api.SteerSubagent(context.Background(), sid, id, text)
		case "cancel":
			e = api.CancelSubagent(context.Background(), sid, id)
		}
		return clientSubagentActionMsg{session: sid, err: e}
	}
}
func (m *Model) handleClientSubagentEvent(ev client.Event) {
	if ev.Event.Type != agent.EventSubagent {
		return
	}
	var x client.Subagent
	if items, err := m.executionAPI.ListSubagents(context.Background(), m.executionSession); err == nil {
		for _, it := range items {
			if "subagent-"+it.ID == ev.TurnID {
				x = it
				break
			}
		}
	}
	if x.ID != "" {
		m.renderClientSubagents([]client.Subagent{x})
	}
}
