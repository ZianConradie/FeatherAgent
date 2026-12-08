package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/featheragent/featheragent/internal/permissions"
)

// approvalOverlay renders the permission request awaiting a decision.
func approvalOverlay(approval *permissions.Approval) string {
	if approval == nil {
		return ""
	}
	var text strings.Builder
	if approval.Info.ToolName == "budget" {
		text.WriteString("Budget approval required\n\n")
		text.WriteString("Session budget reached\n")
	} else {
		text.WriteString("Permission required\n\n")
		text.WriteString("Tool: " + approval.Info.ToolName + "\n")
	}
	if approval.Info.Reason != "" {
		text.WriteString("Reason: " + approval.Info.Reason + "\n")
	}
	text.WriteString("\nArguments:\n")
	arguments := approval.Info.Arguments
	if strings.TrimSpace(arguments) == "" {
		arguments = "(none)"
	}
	if len(arguments) > 1600 {
		arguments = arguments[:1600] + "\n…"
	}
	text.WriteString(arguments)
	text.WriteString("\n\n[y] approve · [n]/Esc deny")
	return text.String()
}

// handlePermissions reports or changes the runtime permission mode.
func (m *Model) handlePermissions(argument string) {
	if m.permissions == nil {
		m.status = "no permission manager is attached to this runtime"
		return
	}
	if argument == "" {
		m.overlay = fmt.Sprintf("Permission mode: %s\n\nplan   read-only, side effects blocked\nmanual approve every tool call\nauto   deterministic checks plus the configured classifier\nbypass no interactive approval\n\nUse /permissions plan|manual|auto|bypass", m.permissions.Mode())
		return
	}
	mode, err := permissions.ParseMode(argument)
	if err == nil {
		err = m.permissions.SetMode(mode)
	}
	if err != nil {
		m.overlay = err.Error()
		return
	}
	m.status = "permissions: " + mode.String()
}

// handleApprovalKey answers a pending request. While a request is pending,
// every other key is swallowed so the overlay cannot be dismissed without a
// decision.
func (m *Model) handleApprovalKey(msg tea.KeyMsg) (bool, tea.Cmd) {
	if m.approval == nil {
		return false, nil
	}
	approve := false
	deny := false
	quit := false
	switch msg.String() {
	case "y", "Y":
		approve = true
	case "n", "N", "esc":
		deny = true
	case "ctrl+c":
		deny, quit = true, true
	default:
		return true, nil
	}
	if approve {
		m.approval.Respond(true)
		m.status = "approved"
	} else if deny {
		m.approval.Respond(false)
		m.status = "denied"
	}
	m.approval = nil
	m.overlay = ""
	if quit {
		return true, tea.Quit
	}
	if m.attached != nil {
		// The parent model keeps the nested approval waiter alive.
		return true, nil
	}
	return true, m.waitApproval()
}
