package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

var selectedStyle = lipgloss.NewStyle().Reverse(true).Bold(true)

// openOverlayOptions turns m.overlay into an interactive option list. The
// caller supplies the rendered overlay text, the option labels and the
// initial selection; apply receives the selected index.
func (m *Model) openOverlayOptions(text string, options []string, index int, apply func(int)) {
	m.overlay = text
	m.overlayTitle = ""
	if strings.HasPrefix(text, "Sessions (") {
		m.overlayTitle = "Sessions ("
	}
	m.overlayOptions = options
	m.overlayIndex = index
	m.overlayApply = apply
}

// closeOverlayOptions closes an interactive option overlay without applying
// the current selection.
func (m *Model) closeOverlayOptions() {
	m.overlay = ""
	m.overlayOptions = nil
	m.overlayIndex = 0
	m.overlayApply = nil
}

// handleOverlayOptionsKey drives interactive option overlays: up/down move
// the selection and Enter applies it; Esc closes without applying.
func (m *Model) handleOverlayOptionsKey(msg tea.KeyMsg) tea.Cmd {
	key := msg.String()
	switch key {
	case "up", "shift+tab":
		if m.overlayIndex > 0 {
			m.overlayIndex--
		}
	case "down", "tab", "right":
		if m.overlayIndex < len(m.overlayOptions)-1 {
			m.overlayIndex++
		}
	case "enter":
		if m.overlayApply != nil {
			m.overlayApply(m.overlayIndex)
		}
		m.closeOverlayOptions()
		return nil
	case "esc":
		m.closeOverlayOptions()
		return nil
	default:
		return nil
	}
	return nil
}

// interactiveOptionLabels keeps the overlay interactive by listing each
// session id as its own option. The list is built from the rendered overlay
// text so the option index matches the row the user sees.
func interactiveOptionLabels(text string, options []string) []string {
	if len(options) == 0 {
		return nil
	}
	return options
}

// stripOverlayHighlight removes the styling introduced by selectedStyle so
// the overlay can be rendered again after changing its selected row.
func stripOverlayHighlight(text string) string {
	text = strings.ReplaceAll(text, "\x1b[7;1m", "")
	text = strings.ReplaceAll(text, "\x1b[1;7m", "")
	text = strings.ReplaceAll(text, "\x1b[27m", "")
	text = strings.ReplaceAll(text, "\x1b[22m", "")
	return text
}

// sessionsOverlayLines renders the interactive session list with the current
// session highlighted and each line showing id, working directory, the first
// user message, and a local-time timestamp.
func sessionsOverlayLines(text string, options []string, index int) string {
	if len(options) == 0 {
		return text
	}
	var out strings.Builder
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if i == 0 {
			out.WriteString(line)
			out.WriteByte('\n')
			continue
		}
		if i == 1 && line == "" {
			out.WriteByte('\n')
			continue
		}
		optionIndex := i - 2
		if optionIndex < len(options) {
			if optionIndex == index {
				out.WriteString(selectedStyle.Render(line))
			} else {
				out.WriteString(line)
			}
		} else {
			out.WriteString(line)
		}
		out.WriteByte('\n')
	}
	return strings.TrimRight(out.String(), "\n")
}
