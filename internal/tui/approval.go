package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/featheragent/featheragent/internal/permissions"
)

// approvalOverlay renders the permission request awaiting a decision. The
// selected option is highlighted so arrow keys and Enter can drive it.
func approvalOverlay(approval *permissions.Approval, choice int) string {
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
	text.WriteString("\n\n")
	text.WriteString(approvalOption("Approve", choice == 0))
	text.WriteString("\n")
	text.WriteString(approvalOption("Deny", choice == 1))
	text.WriteString("\n\n↑/↓ or ←/→ select · Enter confirm · y/n shortcuts · Esc deny")
	return text.String()
}

// approvalOption renders one selectable row in the approval overlay.
func approvalOption(label string, selected bool) string {
	if selected {
		return accentStyle.Render("> " + label)
	}
	return dimStyle.Render("  " + label)
}

// handlePermissions reports or changes the runtime permission mode.
func (m *Model) handlePermissions(argument string) {
	if m.executionAPI != nil && m.executionSession != "" {
		m.handleClientPermissions(argument)
		return
	}
	if m.permissions == nil {
		m.status = "no permission manager is attached to this runtime"
		return
	}
	if argument == "" {
		// Interactive mode selection: the list is navigable with the
		// overlay option keys and Enter applies the selected mode.
		options := []string{"plan", "manual", "auto", "bypass"}
		index := 0
		for i, option := range options {
			if option == m.permissions.Mode().String() {
				index = i
			}
		}
		lines := []string{fmt.Sprintf("Permission mode: %s", m.permissions.Mode().String()), "", "plan   read-only, side effects blocked", "manual approve every tool call", "auto   deterministic checks plus the configured classifier", "bypass no interactive approval"}
		m.openOverlayOptions(strings.Join(lines, "\n"), options, index, func(i int) {
			mode, err := permissions.ParseMode(options[i])
			if err != nil {
				m.status = err.Error()
				return
			}
			if err := m.permissions.SetMode(mode); err != nil {
				m.status = err.Error()
				return
			}
			m.status = "permissions: " + mode.String()
		})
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
	case "up", "left", "shift+tab":
		m.approvalChoice = 0
		m.overlay = approvalOverlay(m.approval, m.approvalChoice)
		return true, nil
	case "down", "right", "tab":
		m.approvalChoice = 1
		m.overlay = approvalOverlay(m.approval, m.approvalChoice)
		return true, nil
	case "enter":
		approve = m.approvalChoice == 0
		deny = !approve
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
	m.approvalChoice = 0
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
