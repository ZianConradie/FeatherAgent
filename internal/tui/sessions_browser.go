package tui

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/sessions"
)

type sessionHistoryMsg struct {
	generation uint64
	entries    []sessionEntry
}
type sessionPreviewMsg struct {
	generation uint64
	entry      sessionEntry
}
type sessionSearchMsg struct {
	generation uint64
	query      string
	matches    []client.SearchMatch
	err        error
}
type sessionSearchAroundMsg struct {
	generation          uint64
	sessionID, recordID string
	matches             []client.SearchMatch
	err                 error
}

// sessionEntry is one row in the searchable session browser.
type sessionEntry struct {
	ID        string
	Title     string
	WorkDir   string
	CreatedAt time.Time
	Preview   string
	Match     *client.SearchMatch
}

// sessionBrowser keeps the full session list, the current search query and a
// scrolling window. The overlay options mirror the visible rows so selection
// highlighting reuses the existing overlay renderer.
type sessionBrowser struct {
	entries           []sessionEntry
	query             string
	index             int
	offset            int
	notice            string
	loading           map[string]bool
	generation        uint64
	cancel            context.CancelFunc
	previewCancel     map[string]context.CancelFunc
	previewGeneration uint64
	matches           []client.SearchMatch
	api               client.API
	store             *sessions.Store
}

func (b *sessionBrowser) filtered() []sessionEntry {
	query := strings.ToLower(strings.TrimSpace(b.query))
	if query == "" {
		return b.entries
	}
	out := make([]sessionEntry, 0, len(b.matches)+len(b.entries))
	transcriptSessions := map[string]bool{}
	for _, match := range b.matches {
		if match.RecordID == "" || transcriptSessions[match.SessionID] {
			continue
		}
		for _, entry := range b.entries {
			if entry.ID == match.SessionID {
				copy := entry
				x := match
				copy.Match = &x
				out = append(out, copy)
				transcriptSessions[entry.ID] = true
				break
			}
		}
	}
	for _, entry := range b.entries {
		if transcriptSessions[entry.ID] {
			continue
		}
		if strings.Contains(strings.ToLower(strings.Join([]string{entry.Title, entry.WorkDir, entry.ID, entry.Preview}, " ")), query) {
			out = append(out, entry)
		}
	}
	return out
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
func (m *Model) openSessionsOverlay() tea.Cmd {
	if m.browserAPI != nil {
		api := m.browserAPI
		entries, err := clientSessionEntries(api)
		if err != nil {
			m.overlay = "Sessions: " + err.Error()
			return nil
		}
		m.openSessionEntries(entries)
		if m.browser == nil {
			return nil
		}
		m.browser.api = api
		return nil
	}
	store := m.sessionStore()
	if store == nil {
		m.overlay = "No session store is available"
		return nil
	}
	metas, err := store.List()
	if err != nil {
		m.overlay = "Sessions: " + err.Error()
		return nil
	}
	entries := make([]sessionEntry, 0, len(metas))
	for _, meta := range metas {
		entries = append(entries, sessionEntry{ID: meta.ID, Title: meta.Title, WorkDir: meta.WorkingDir, CreatedAt: meta.CreatedAt})
	}
	m.openSessionEntries(entries)
	if m.browser == nil {
		return nil
	}
	m.browser.store = store
	return nil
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
		// Listing is metadata-only: history retrieval is intentionally deferred
		// until a selected session is resumed or a transcript search is requested.
		entries = append(entries, sessionEntry{ID: session.ID, Title: session.Title, WorkDir: session.WorkingDir, CreatedAt: session.CreatedAt})
	}
	return entries, nil
}

var browserGeneration atomic.Uint64

func (m *Model) loadSelectedPreview(id string) tea.Cmd {
	b := m.browser
	if b == nil || id == "" {
		return nil
	}
	if b.previewCancel == nil {
		b.previewCancel = map[string]context.CancelFunc{}
	}
	for key, cancel := range b.previewCancel {
		cancel()
		delete(b.previewCancel, key)
	}
	ctx, cancel := context.WithCancel(context.Background())
	b.previewCancel[id] = cancel
	b.previewGeneration++
	gen := b.previewGeneration
	api, store := b.api, b.store
	var entry sessionEntry
	found := false
	for _, e := range b.entries {
		if e.ID == id {
			entry = e
			found = true
			break
		}
	}
	if !found {
		return nil
	}
	return func() tea.Msg {
		var records []client.HistoryRecord
		var err error
		if preview, ok := api.(client.TranscriptPreviewAPI); ok {
			records, err = preview.TranscriptPreview(ctx, id, 24)
		} else if paged, ok := api.(client.PagedHistoryAPI); ok {
			first, e := paged.HistoryPage(ctx, id, 0, 1)
			err = e
			if e == nil {
				off := max(0, first.Total-24)
				page, e := paged.HistoryPage(ctx, id, off, 24)
				err = e
				records = page.Records
			}
		} else if store != nil {
			var stored []sessions.Record
			stored, err = store.Preview(id, 24)
			records = legacyHistoryRecords(stored)
		} else {
			err = fmt.Errorf("bounded preview unavailable")
		}
		if err != nil {
			return sessionPreviewMsg{generation: gen}
		}
		return sessionPreviewMsg{generation: gen, entry: sessionEntryFromHistory(entry.ID, entry.Title, entry.WorkDir, entry.CreatedAt, records)}
	}
}

func sessionEntryFromHistory(id, title, workDir string, created time.Time, history []client.HistoryRecord) sessionEntry {
	var messages []agent.Message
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
		}

	}
	if strings.TrimSpace(title) == "" || title == id {
		title = strings.Join(strings.Fields(firstUserMessage(messages)), " ")
	}
	if title == "" {
		title = id
	}
	return sessionEntry{ID: id, Title: title, WorkDir: workDir, CreatedAt: created, Preview: previewFor(messages)}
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
		if entry.Title == "" {
			entry.Title = entry.ID
		}
		filtered = append(filtered, entry)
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
		if entry.Match != nil {
			line += "  ↳ " + entry.Match.Type + ": " + entry.Match.Snippet
		} else if entry.Preview != "" {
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
	browserGeneration.Add(1)
	if m.browser != nil {
		if m.browser.cancel != nil {
			m.browser.cancel()
		}
		for _, cancel := range m.browser.previewCancel {
			cancel()
		}
	}
	m.browser = nil
	m.overlay = ""
	m.overlayOptions = nil
	m.overlayIndex = 0
	m.overlayTitle = ""
}

func (m *Model) searchBrowser(query string) tea.Cmd {
	b := m.browser
	if b == nil {
		return nil
	}
	if b.cancel != nil {
		b.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	b.cancel = cancel
	b.notice = "Searching transcript…"
	gen := browserGeneration.Add(1)
	b.generation = gen
	query = strings.TrimSpace(query)
	api := b.api
	store := b.store
	entries := append([]sessionEntry(nil), b.entries...)
	return func() tea.Msg {
		var matches []client.SearchMatch
		var err error
		if searchable, ok := api.(client.TranscriptSearchAPI); ok {
			matches, err = searchable.SearchTranscript(ctx, client.SearchOptions{Query: query, Scope: "global", Limit: 20})
		} else if store != nil {
			matches, err = store.SearchContext(ctx, sessions.SearchOptions{Query: query, Scope: "global", Limit: 20})
		}
		if err == nil {
			for _, entry := range entries {
				if strings.Contains(strings.ToLower(strings.Join([]string{entry.ID, entry.Title, entry.WorkDir, entry.Preview}, " ")), strings.ToLower(query)) {
					present := false
					for _, match := range matches {
						if match.SessionID == entry.ID {
							present = true
							break
						}
					}
					if present {
						continue
					}
					matches = append(matches, client.SearchMatch{SessionID: entry.ID, Snippet: entry.Preview})
					if len(matches) >= 20 {
						break
					}
				}
			}
		}
		return sessionSearchMsg{generation: gen, query: query, matches: matches, err: err}
	}
}

func (m *Model) navigateSearchMatch(match client.SearchMatch) tea.Cmd {
	store := m.sessionStore()
	if m.browser != nil && m.browser.cancel != nil {
		m.browser.cancel()
	}
	m.pendingSearchMatch = &match
	current := m.executionSession
	if m.runtime != nil {
		current = m.runtime.Session.ID
	}
	if current != match.SessionID {
		m.resumeSession(match.SessionID)
	}
	api, sessionID := m.executionAPI, match.SessionID
	if api == nil {
		api = m.browserAPI
	}
	gen := browserGeneration.Add(1)
	return func() tea.Msg {
		var items []client.SearchMatch
		var err error
		if searchable, ok := api.(client.TranscriptSearchAPI); ok {
			items, err = searchable.SearchTranscript(context.Background(), client.SearchOptions{Scope: "current", CurrentSession: sessionID, SessionID: sessionID, Around: match.RecordID, Window: 3})
		} else if store != nil {
			items, err = store.SearchContext(context.Background(), sessions.SearchOptions{Scope: "current", CurrentSession: sessionID, SessionID: sessionID, Around: match.RecordID, Window: 3})
		} else {
			err = fmt.Errorf("bounded transcript navigation unavailable")
		}
		return sessionSearchAroundMsg{generation: gen, sessionID: sessionID, recordID: match.RecordID, matches: items, err: err}
	}
}
func (m *Model) jumpToSearchMatch(msg sessionSearchAroundMsg) {
	if msg.err != nil {
		m.status = "search navigation: " + msg.err.Error()
		return
	}
	pane := m.panes.Panes[ChatPaneID]
	if pane == nil {
		return
	}
	target := ""
	for _, item := range msg.matches {
		if item.RecordID == msg.recordID {
			target = item.Snippet
			break
		}
	}
	if target == "" {
		m.status = "matching transcript message no longer exists"
		return
	}
	width, height, _ := m.paneMetrics(pane)
	blockIndex := -1
	for i, block := range pane.Blocks {
		if strings.Contains(strings.Join(strings.Fields(block.Content), " "), strings.Join(strings.Fields(target), " ")) {
			blockIndex = i
			break
		}
	}
	if blockIndex >= 0 {
		prior := *pane
		prior.Blocks = append([]ChatBlock(nil), pane.Blocks[:blockIndex]...)
		rows := len(paneBodySource(&prior, width))
		pane.Scroll = clampInt(rows, 0, max(0, len(paneBodySource(pane, width))-height))
	}
	m.status = fmt.Sprintf("matching message: %s", target)
	m.pendingSearchMatch = nil
}

func (m *Model) handleSessionsKey(msg tea.KeyMsg) tea.Cmd {
	browser := m.browser
	if browser == nil {
		return nil
	}
	key := msg.String()
	queryChanged := false
	selectionChanged := false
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
		selected := filtered[browser.index]
		id := selected.ID
		match := selected.Match
		m.closeSessionsBrowser()
		if match != nil {
			return m.navigateSearchMatch(*match)
		}
		previous := m.attachment
		m.resumeSession(id)
		if m.attachment != nil && m.attachment != previous {
			return m.waitClientEvent()
		}
		return nil
	case "right":
		filtered := browser.filtered()
		if len(filtered) > 0 && filtered[browser.index].Match != nil {
			match := filtered[browser.index].Match
			browser.notice = fmt.Sprintf("Match: %s · Enter opens this conversation", match.Snippet)
		}
	case "up", "shift+tab":
		selectionChanged = true
		browser.index--
		browser.notice = ""
	case "down", "tab":
		selectionChanged = true
		browser.index++
		browser.notice = ""
	case "pgup":
		selectionChanged = true
		browser.index -= m.sessionVisibleRows()
		browser.notice = ""
	case "pgdown":
		selectionChanged = true
		browser.index += m.sessionVisibleRows()
		browser.notice = ""
	case "home":
		selectionChanged = true
		browser.index = 0
		browser.notice = ""
	case "end":
		selectionChanged = true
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
		m.renderSessionsBrowser()
		if strings.TrimSpace(browser.query) != "" {
			return m.searchBrowser(browser.query)
		}
		if browser.cancel != nil {
			browser.cancel()
			browser.cancel = nil
		}
		browser.matches = nil
	}
	m.renderSessionsBrowser()
	if selectionChanged {
		filtered := browser.filtered()
		if len(filtered) > 0 && filtered[browser.index].Preview == "" && filtered[browser.index].Match == nil {
			return m.loadSelectedPreview(filtered[browser.index].ID)
		}
	}
	return nil
}
