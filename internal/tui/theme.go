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
)
