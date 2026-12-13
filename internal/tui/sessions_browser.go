package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/sessions"
)

// sessionEntry is one row in the searchable session browser.
type sessionEntry struct {
	ID        string
	Title     string
	WorkDir   string
	CreatedAt time.Time
	Preview   string
	// Transcript is the complete conversation text used for search. It is
	// never displayed, so previews stay concise while search covers every
	// message rather than only the title and latest snippet.
	Transcript string
}

// sessionBrowser keeps the full session list, the current search query and a
// scrolling window. The overlay options mirror the visible rows so selection
// highlighting reuses the existing overlay renderer.
type sessionBrowser struct {
	entries []sessionEntry
	query   string
	index   int
	offset  int
	notice  string
}

func (b *sessionBrowser) filtered() []sessionEntry {
	query := strings.ToLower(strings.TrimSpace(b.query))
	if query == "" {
		return b.entries
	}
	matches := make([]sessionEntry, 0, len(b.entries))
	for _, entry := range b.entries {
		haystack := strings.ToLower(strings.Join([]string{entry.Title, entry.WorkDir, entry.ID, entry.Preview, entry.Transcript}, " "))
		if strings.Contains(haystack, query) {
			matches = append(matches, entry)
		}
	}
	return matches
}

// previewFor renders a short conversation preview, preferring the latest
// assistant reply and falling back to the latest non-empty message.
func previewFor(messages []agent.Message) string {
	last := func(role string) string {
		for i := len(messages) - 1; i >= 0; i-- {
			message := messages[i]
			if role != "" && message.Role != role {
				continue
			}
			text := strings.Join(strings.Fields(message.Content), " ")
			if text == "" {
				continue
			}
			if len(text) > 72 {
				text = text[:69] + "..."
			}
			return message.Role + ": " + text
		}
		return ""
	}
	if preview := last("assistant"); preview != "" {
		return preview
	}
	return last("")
}

// openSessionsOverlay builds the searchable session list. Browsing stays
// available during active work; resumption still goes through the existing
// session-switch guards.
func (m *Model) openSessionsOverlay() {
	if m.browserAPI != nil {
		entries, err := clientSessionEntries(m.browserAPI)
		if err != nil {
			m.overlay = "Sessions: " + err.Error()
			return
		}
		m.openSessionEntries(entries)
		return
	}
	store := m.sessionStore()
	if store == nil {
		m.overlay = "No session store is available"
		return
	}
	metas, err := store.List()
	if err != nil {
		m.overlay = "Sessions: " + err.Error()
		return
	}
	entries := make([]sessionEntry, 0, len(metas))
	for _, meta := range metas {
		session, loadErr := store.Load(meta.ID)
		if loadErr != nil {
			continue
		}
		entries = append(entries, sessionEntryFromHistory(meta.ID, meta.WorkingDir, meta.CreatedAt, legacyHistoryRecords(session.Records)))
	}
	m.openSessionEntries(entries)
}

// clientSessionEntries is the presentation adapter from client DTOs to browser
// rows. It does not attach, resume or transfer ownership of any runtime.
func clientSessionEntries(api client.API) ([]sessionEntry, error) {
	sessions, err := api.List(context.Background())
	if err != nil {
		return nil, err
	}
	entries := make([]sessionEntry, 0, len(sessions))
	for _, session := range sessions {
		history, err := api.History(context.Background(), session.ID)
		if err != nil {
			continue
		}
		entries = append(entries, sessionEntryFromHistory(session.ID, session.WorkingDir, session.CreatedAt, history))
	}
	return entries, nil
}

func sessionEntryFromHistory(id, workDir string, created time.Time, history []client.HistoryRecord) sessionEntry {
	var messages []agent.Message
	var transcript strings.Builder
	for _, record := range history {
		role := ""
		switch record.Type {
		case "user_message", "steering_message", "agent_message":
			role = "user"
		case "assistant_delta", "assistant":
			role = "assistant"
		case "reasoning_delta", "reasoning_summary", "reasoning_block":
			role = "reasoning"
		}
		if role != "" && record.Content != "" {
			messages = append(messages, agent.Message{Role: role, Content: record.Content})
			fmt.Fprintf(&transcript, "%s: %s\n", role, strings.Join(strings.Fields(record.Content), " "))
		}
		for _, call := range record.Calls {
			fmt.Fprintf(&transcript, "tool call %s %s %s\n", call.Name, call.Arguments, call.ID)
		}
		if len(record.ToolResults) > 0 {
			for _, result := range record.ToolResults {
				fmt.Fprintf(&transcript, "tool output %s %s %s\n", result.ToolName, result.Output, result.Error)
			}
		} else if record.ToolName != "" || record.Output != "" || record.Error != "" {
			fmt.Fprintf(&transcript, "tool output %s %s %s\n", record.ToolName, record.Output, record.Error)
		}
	}
	return sessionEntry{ID: id, Title: strings.Join(strings.Fields(firstUserMessage(messages)), " "), WorkDir: workDir, CreatedAt: created, Preview: previewFor(messages), Transcript: transcript.String()}
}

func legacyHistoryRecords(records []sessions.Record) []client.HistoryRecord {
	out := make([]client.HistoryRecord, 0, len(records))
	for _, record := range records {
		r := client.HistoryRecord{ID: record.ID, Type: record.Type, At: record.At, Content: record.Content, ToolCallID: record.ToolCallID, ToolName: record.ToolName, Output: record.Output, Error: record.Error, AgentID: record.AgentID, Duration: record.Duration}
		calls := record.Calls
		if record.Call != nil {
			calls = append(append([]agent.ToolCall(nil), calls...), *record.Call)
		}
		for _, call := range calls {
			r.Calls = append(r.Calls, client.ToolCall{ID: call.ID, Name: call.Name, Arguments: string(call.Arguments)})
		}
		if record.Type == "tool_result" {
			r.ToolResults = []client.ToolResult{{ToolCallID: record.ToolCallID, ToolName: record.ToolName, Output: record.Output, Error: record.Error, AgentID: record.AgentID, At: record.At, Duration: record.Duration}}
		}
		out = append(out, r)
	}
	return out
}

func (m *Model) openSessionEntries(entries []sessionEntry) {
	filtered := entries[:0]
	for _, entry := range entries {
		if entry.Title != "" {
			filtered = append(filtered, entry)
		}
	}
	entries = filtered
	if len(entries) == 0 {
		m.overlay = "No sessions found"
		return
	}
	browser := &sessionBrowser{entries: entries}
	if m.runtime != nil || m.executionAPI != nil {
		for i, entry := range entries {
			current := m.executionSession
			if m.runtime != nil {
				current = m.runtime.Session.ID
			}
			if entry.ID == current {
				browser.index = i
				break
			}
		}
	}
	m.browser = browser
	m.overlayApply = nil
	m.overlayTitle = "Sessions ("
	m.renderSessionsBrowser()
}

// transcriptFor flattens the complete conversation for search. Formatting is
// irrelevant here; the displayed preview is computed separately.
func transcriptFor(messages []agent.Message) string {
	var out strings.Builder
	for _, message := range messages {
		if text := strings.Join(strings.Fields(message.Content), " "); text != "" {
			out.WriteString(text)
			out.WriteByte('\n')
		}
	}
	return out.String()
}

// sessionVisibleRows budgets the session list against the real overlay height:
// two header lines, one blank line, the navigation footer, an optional notice,
// the Enter/Esc close line and the two border rows all stay on screen.
func (m *Model) sessionVisibleRows() int {
	if m.height <= 0 {
		return 20
	}
	return max(1, m.height-9)
}

func (m *Model) renderSessionsBrowser() {
	browser := m.browser
	if browser == nil {
		return
	}
	filtered := browser.filtered()
	rows := m.sessionVisibleRows()
	if len(filtered) == 0 {
		browser.index, browser.offset = 0, 0
	} else {
		if browser.index >= len(filtered) {
			browser.index = len(filtered) - 1
		}
		if browser.index < 0 {
			browser.index = 0
		}
		if browser.index < browser.offset {
			browser.offset = browser.index
		}
		if browser.index >= browser.offset+rows {
			browser.offset = browser.index - rows + 1
		}
		if browser.offset < 0 {
			browser.offset = 0
		}
	}
	query := browser.query
	if query == "" {
		query = "(type to search)"
	}
	lineWidth := 0
	if m.width > 0 {
		lineWidth = max(8, m.width-10)
	}
	header := fmt.Sprintf("Sessions · search: %s", query)
	if lineWidth > 0 {
		header = ansi.Truncate(header, lineWidth, "…")
	}
	var out strings.Builder
	out.WriteString(header + "\n\n")
	if len(filtered) == 0 {
		out.WriteString("No sessions match")
		m.overlayOptions = nil
		m.overlayIndex = 0
		m.overlay = out.String()
		return
	}
	end := min(len(filtered), browser.offset+rows)
	visible := filtered[browser.offset:end]
	options := make([]string, 0, len(visible))
	loc := timeZone()
	lines := make([]string, 0, len(visible))
	for _, entry := range visible {
		options = append(options, entry.ID)
		title := entry.Title
		if len(title) > 60 {
			title = title[:57] + "..."
		}
		line := fmt.Sprintf("%s  %s  %s  %s", entry.ID, entry.CreatedAt.In(loc).Format("2006-01-02 15:04:05"), entry.WorkDir, title)
		if entry.Preview != "" {
			line += "  — " + entry.Preview
		}
		if lineWidth > 0 {
			// Keep every session on one terminal row. Long IDs, paths and
			// previews must not wrap and push the header or controls off
			// screen.
			line = ansi.Truncate(line, lineWidth, "…")
		}
		lines = append(lines, line)
	}
	text := out.String() + strings.Join(lines, "\n")
	m.overlayOptions = options
	m.overlayIndex = browser.index - browser.offset
	m.overlay = sessionsOverlayLines(text, m.overlayOptions, m.overlayIndex)
	// The footer keeps the resume and close controls on screen even at narrow
	// widths; scrolling hints are added when there is room.
	footer := fmt.Sprintf("%d/%d sessions · ↑/↓ select · PgUp/PgDn scroll · Enter resume · Esc close", browser.index+1, len(filtered))
	if lineWidth > 0 && lineWidth >= 70 {
		footer = ansi.Truncate(footer, lineWidth, "…")
	} else if lineWidth > 0 && lineWidth >= 42 {
		footer = fmt.Sprintf("%d/%d · ↑/↓ · Enter resume · Esc", browser.index+1, len(filtered))
	} else if lineWidth > 0 {
		footer = fmt.Sprintf("%d/%d · Enter resume · Esc", browser.index+1, len(filtered))
	}
	m.overlay += "\n\n" + footer
	if browser.notice != "" {
		notice := browser.notice
		if lineWidth > 0 {
			notice = ansi.Truncate(notice, lineWidth, "…")
		}
		m.overlay += "\n" + notice
	}
}

func (m *Model) closeSessionsBrowser() {
	m.browser = nil
	m.overlay = ""
	m.overlayOptions = nil
	m.overlayIndex = 0
	m.overlayTitle = ""
}

// handleSessionsKey searches, scrolls and resumes from the session browser.
func (m *Model) handleSessionsKey(msg tea.KeyMsg) tea.Cmd {
	browser := m.browser
	if browser == nil {
		return nil
	}
	key := msg.String()
	queryChanged := false
	switch key {
	case "esc":
		m.closeSessionsBrowser()
		return nil
	case "enter":
		filtered := browser.filtered()
		if len(filtered) == 0 {
			return nil
		}
		if blocked := m.sessionSwitchBlocked(); blocked != "" {
			browser.notice = blocked
			m.status = blocked
			m.renderSessionsBrowser()
			return nil
		}
		id := filtered[browser.index].ID
		m.closeSessionsBrowser()
		previous := m.attachment
		m.resumeSession(id)
		if m.attachment != nil && m.attachment != previous {
			return m.waitClientEvent()
		}
		return nil
	case "up", "shift+tab":
		browser.index--
		browser.notice = ""
	case "down", "tab":
		browser.index++
		browser.notice = ""
	case "pgup":
		browser.index -= m.sessionVisibleRows()
		browser.notice = ""
	case "pgdown":
		browser.index += m.sessionVisibleRows()
		browser.notice = ""
	case "home":
		browser.index = 0
		browser.notice = ""
	case "end":
		browser.index = len(browser.filtered()) - 1
		browser.notice = ""
	case "backspace", "ctrl+h":
		if browser.query != "" {
			runes := []rune(browser.query)
			browser.query = string(runes[:len(runes)-1])
			queryChanged = true
		}
	default:
		if len(msg.Runes) > 0 {
			browser.query += string(msg.Runes)
			queryChanged = true
		}
	}
	if queryChanged {
		browser.index, browser.offset = 0, 0
		browser.notice = ""
	}
	m.renderSessionsBrowser()
	return nil
}
