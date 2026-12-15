package tui

import (
	"context"
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbletea"
	"github.com/featheragent/featheragent/internal/mcp"
)

type clientMCPMsg struct {
	session  string
	statuses []mcp.Status
	err      error
}
type clientMCPSetMsg struct {
	session string
	err     error
}

func (m *Model) clientMCPStatus() tea.Cmd {
	api, id := m.executionAPI, m.executionSession
	return func() tea.Msg {
		s, e := api.MCPStatus(context.Background(), id)
		return clientMCPMsg{session: id, statuses: s, err: e}
	}
}
func (m *Model) clientMCPSet(name string, enabled bool) tea.Cmd {
	api, id := m.executionAPI, m.executionSession
	return func() tea.Msg {
		e := api.SetMCPEnabled(context.Background(), id, name, enabled)
		if e != nil {
			return clientMCPSetMsg{session: id, err: e}
		}
		s, e := api.MCPStatus(context.Background(), id)
		if e != nil {
			return clientMCPMsg{session: id, err: e}
		}
		return clientMCPMsg{session: id, statuses: s}
	}
}
func mcpClientOverlay(statuses []mcp.Status) string {
	if len(statuses) == 0 {
		return "No MCP integrations configured."
	}
	var out strings.Builder
	out.WriteString("MCP integrations\n")
	for _, s := range statuses {
		state := s.State
		if s.Enabled && s.ToolCount > 0 {
			state = fmt.Sprintf("%s · %d tools loaded", state, s.ToolCount)
		}
		fmt.Fprintf(&out, "- %s: %s [%s]\n", s.Name, s.Description, state)
		if s.LastError != "" {
			out.WriteString("  error: " + s.LastError + "\n")
		}
	}
	return out.String()
}
