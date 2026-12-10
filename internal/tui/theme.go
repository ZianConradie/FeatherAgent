package tui

import "github.com/charmbracelet/lipgloss"

const (
	paneHeaderColor = "#28303B"
	paneTextColor   = "#D7DCE5"
	paneMutedColor  = "#8792A2"
	paneAddColor    = "#173A2B"
	paneDelColor    = "#40242B"
	paneCyanColor   = "86"
	paneFocusColor  = "205"
)

var (
	borderStyle      = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("62"))
	focusBorder      = lipgloss.NewStyle().Border(lipgloss.ThickBorder()).BorderForeground(lipgloss.Color(paneFocusColor))
	inputStyle       = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("62"))
	overlayStyle     = lipgloss.NewStyle().Border(lipgloss.ThickBorder()).BorderForeground(lipgloss.Color(paneFocusColor))
	paneContentStyle = lipgloss.NewStyle().Padding(0, 1)
	userMessageStyle = lipgloss.NewStyle().Background(lipgloss.Color("#202A36"))
	accentStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color(paneCyanColor))
	headStyle        = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(paneCyanColor))
	dimStyle         = lipgloss.NewStyle().Foreground(lipgloss.Color(paneMutedColor))
	toolStyle        = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(paneTextColor))
	headerStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color(paneTextColor)).Background(lipgloss.Color(paneHeaderColor))
	runningStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color(paneCyanColor)).Bold(true)
	completedStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("42")).Bold(true)
	failedStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("196")).Bold(true)
	addStyle         = lipgloss.NewStyle().Background(lipgloss.Color(paneAddColor))
	delStyle         = lipgloss.NewStyle().Background(lipgloss.Color(paneDelColor))
	addMarkerStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color(paneTextColor)).Bold(true)
	delMarkerStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color(paneTextColor)).Bold(true)
	diffContextStyle = lipgloss.NewStyle().Foreground(lipgloss.Color(paneTextColor))
	lineNumberStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color(paneMutedColor))
	statusStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color(paneCyanColor))

	// Context usage keeps the default status color until it passes 75% of the
	// configured window, then warns in yellow and turns red past 90%.
	contextUsageWarningStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#FACC15"))
	contextUsageCriticalStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#F87171"))
)

// Agent status indicator styles: each state is color-coded and the label is
// always the full state name (READY, THINKING, WORKING, WAITING, COMPLETED,
// FAILED, CANCELLED).
var (
	statusReadyStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("#4ADE80")).Bold(true)
	statusThinkingStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("86")).Bold(true)
	statusWorkingStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("86")).Bold(true)
	statusWaitingStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("#FACC15")).Bold(true)
	statusCompletedStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#4ADE80")).Bold(true)
	statusFailedStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("#F87171")).Bold(true)
	statusCancelledStyle = lipgloss.NewStyle().Foreground(lipgloss.Color(paneMutedColor))
)

// agentStatusLabels maps internal state names to display labels.
var agentStatusLabels = map[string]string{
	"READY":                "READY",
	"THINKING":             "THINKING",
	"STREAMING":            "STREAMING",
	"GENERATING TOOL CALL": "GENERATING TOOL CALL",
	"WORKING":              "WORKING",
	"WAITING":              "WAITING",
	"COMPLETED":            "COMPLETED",
	"FAILED":               "FAILED",
	"CANCELLED":            "CANCELLED",
}

// agentSpinnerFrames are the Braille frames cycled while a turn is busy.
var agentSpinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

func agentStatusStyle(state string) lipgloss.Style {
	switch state {
	case "READY", "COMPLETED":
		return statusCompletedStyle
	case "THINKING", "WORKING", "STREAMING", "GENERATING TOOL CALL":
		return statusThinkingStyle
	case "WAITING":
		return statusWaitingStyle
	case "FAILED":
		return statusFailedStyle
	case "CANCELLED":
		return statusCancelledStyle
	default:
		return statusThinkingStyle
	}
}

// agentStatusIndicator renders the prominent, color-coded agent status with
// the full state name. While busy (THINKING or WORKING) an animated spinner
// frame is appended.
func agentStatusIndicator(state string, frame int) string {
	label := agentStatusLabels[state]
	if label == "" {
		label = state
	}
	text := "● " + label
	if state == "THINKING" || state == "WORKING" || state == "STREAMING" || state == "GENERATING TOOL CALL" {
		if frame < len(agentSpinnerFrames) {
			text += " " + agentSpinnerFrames[frame]
		}
	}
	return agentStatusStyle(state).Render(text)
}
