package tui

import (
	"fmt"
	"strings"

	"github.com/featheragent/featheragent/internal/mcp"
	"github.com/featheragent/featheragent/internal/sessions"
)

func mcpOverlay(runtime *sessions.Runtime) string {
	manager, ok := runtime.Agent.MCP.(*mcp.Manager)
	if !ok || manager == nil {
		return "MCP manager is not available."
	}
	statuses := manager.List()
	if len(statuses) == 0 {
		return "No MCP integrations configured."
	}
	var out strings.Builder
	out.WriteString("MCP integrations\n")
	for _, status := range statuses {
		out.WriteString(fmt.Sprintf("- %s: %s [%s]\n", status.Name, status.Description, status.State))
		if status.LastError != "" {
			out.WriteString("  error: " + status.LastError + "\n")
		}
	}
	return out.String()
}

func setMCPIntegration(runtime *sessions.Runtime, name string, enabled bool) error {
	manager, ok := runtime.Agent.MCP.(*mcp.Manager)
	if !ok || manager == nil {
		return fmt.Errorf("MCP manager is not available")
	}
	return manager.SetEnabled(name, enabled)
}
