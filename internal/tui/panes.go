package tui

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/featheragent/featheragent/internal/tui/layout"
)

const (
	ChatPaneID      layout.ID = "chat"
	DefaultMaxPanes           = 8
	DefaultTimeout            = 300 * time.Second
)

type PaneStatus uint8

const (
	PaneRunning PaneStatus = iota + 1
	PaneCompleted
	PaneFailed
)

type ChatMessage struct {
	Role    string
	Content string
}

type ChatBlock struct {
	Kind      string        `json:"kind"`
	Role      string        `json:"role,omitempty"`
	Content   string        `json:"content,omitempty"`
	Duration  time.Duration `json:"duration,omitempty"`
	Expanded  bool          `json:"expanded,omitempty"`
	Manual    bool          `json:"manual,omitempty"`
	Finished  bool          `json:"finished,omitempty"`
	StartedAt time.Time     `json:"-"`
	GoalKey   string        `json:"goal_key,omitempty"`
}

type Pane struct {
	ID        layout.ID
	Tool      string
	Title     string
	Target    string
	Kind      string
	Content   string
	Blocks    []ChatBlock // chronological visible chat blocks
	Command   string
	WorkDir   string
	Status    PaneStatus
	ExitCode  *int
	CreatedAt time.Time
	VisibleAt time.Time
	UpdatedAt time.Time
	Scroll    int
	ScrollX   int
	Sel       *selection     // read-only text selection inside the pane body
	URLs      map[int]string // source-row to clickable URL for search panes
	// Persistent panes are app-managed (todo and clarification) and excluded
	// from ordinary capacity, FIFO eviction and visibility timeout.
	Persistent bool

	// renderCache memoizes wrapped Markdown block rows. Width and content are
	// part of each cache entry, so resizing or streaming invalidates only the
	// affected block.
	renderCache *paneRenderCache
}

type PaneRequest struct{ Pane Pane }
type PaneManager struct {
	Tree              *layout.Tree
	Panes             map[layout.ID]*Pane
	Queue             []PaneRequest
	PendingPersistent []Pane
	Max               int
	Timeout           time.Duration
	Width             int
	Height            int
	Now               func() time.Time
}

func NewPaneManager(width, height int) *PaneManager {
	return &PaneManager{Tree: layout.New(ChatPaneID), Panes: map[layout.ID]*Pane{ChatPaneID: {ID: ChatPaneID, Tool: "chat", Title: "Chat", Kind: "chat"}}, Max: DefaultMaxPanes, Timeout: DefaultTimeout, Width: width, Height: height, Now: time.Now}
}

func (m *PaneManager) SetMax(limit int) {
	if limit < 1 || limit > 32 {
		return
	}
	m.Max = limit
	m.rebalance()
	m.drainQueue()
}

func (m *PaneManager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *PaneManager) Add(p Pane) (layout.ID, bool) {
	if !isPaneTool(p.Tool) {
		return "", false
	}
	if p.ID == "" {
		p.ID = layout.ID(fmt.Sprintf("tool-%d", m.now().UnixNano()))
	}
	if p.CreatedAt.IsZero() {
		p.CreatedAt = m.now()
	}
	if p.Status == 0 {
		p.Status = PaneRunning
	}
	if p.Scroll == 0 {
		p.Scroll = -1
	}
	// Running work has no retention start time; completion starts the clock.
	if p.Status == PaneRunning {
		p.VisibleAt = time.Time{}
	}
	limit := m.capacityLimit()
	if m.capacityCount() >= limit {
		if !m.evictOldest() {
			m.Queue = append(m.Queue, PaneRequest{Pane: p})
			return "", true
		}
	}
	if err := m.Tree.AddWithPriority(p.ID, ChatPaneID, m.Width, m.Height, panePriority(p)); err != nil {
		return "", false
	}
	if p.Status != PaneRunning {
		p.VisibleAt = m.now()
	} else {
		p.VisibleAt = time.Time{}
	}
	m.Panes[p.ID] = &p
	return p.ID, false
}

// AddPersistent inserts or replaces an app-managed pane without consuming
// ordinary capacity or entering the waiting queue.
func (m *PaneManager) AddPersistent(p Pane) layout.ID {
	p.Persistent = true
	if p.ID == "" {
		p.ID = layout.ID(fmt.Sprintf("persistent-%d", m.now().UnixNano()))
	}
	if existing := m.Panes[p.ID]; existing != nil {
		p.CreatedAt, p.VisibleAt, p.Scroll, p.ScrollX = existing.CreatedAt, existing.VisibleAt, existing.Scroll, existing.ScrollX
		m.Panes[p.ID] = &p
		return p.ID
	}
	for i := range m.PendingPersistent {
		if m.PendingPersistent[i].ID == p.ID {
			m.PendingPersistent[i] = p
			return p.ID
		}
	}
	if m.capacityCount() >= m.capacityLimit() && !m.evictOldest() {
		m.PendingPersistent = append(m.PendingPersistent, p)
		return p.ID
	}
	if err := m.Tree.Add(p.ID, ChatPaneID, m.Width, m.Height); err != nil {
		return ""
	}
	p.VisibleAt, p.CreatedAt = m.now(), m.now()
	m.Panes[p.ID] = &p
	return p.ID
}

// Remove deletes an app-managed or ordinary pane.
func (m *PaneManager) Remove(id layout.ID) {
	if id == ChatPaneID {
		return
	}
	m.remove(id)
	m.drainQueue()
}

func (m *PaneManager) Complete(id layout.ID, content string, failed bool, exitCode *int) {
	p := m.Panes[id]
	if p == nil {
		for i := range m.Queue {
			if m.Queue[i].Pane.ID == id {
				p = &m.Queue[i].Pane
				break
			}
		}
	}
	if p == nil {
		return
	}
	if content != "" {
		p.Content = content
		if p.Kind == "websearch" {
			p.URLs = paneURLs(content)
		}
	}
	p.ExitCode = exitCode
	p.UpdatedAt = m.now()
	p.VisibleAt = m.now()
	p.Status = PaneCompleted
	if failed {
		p.Status = PaneFailed
	}
	m.drainQueue()
}

func (m *PaneManager) Append(id layout.ID, content string) {
	if p := m.Panes[id]; p != nil {
		p.Content += content
		p.UpdatedAt = m.now()
		return
	}
	for i := range m.Queue {
		if m.Queue[i].Pane.ID == id {
			m.Queue[i].Pane.Content += content
			m.Queue[i].Pane.UpdatedAt = m.now()
			return
		}
	}
}

// FailRunning finalizes ordinary tool panes whose owning turn was cancelled
// or failed before the tool could report completion. Persistent panes and
// subagent clients keep their own lifecycle; background processes are managed
// by the process tool and never represented by these panes.
func (m *PaneManager) FailRunning(reason string) []layout.ID {
	var changed []layout.ID
	now := m.now()
	for id, pane := range m.Panes {
		if id == ChatPaneID || pane == nil || pane.Persistent || pane.Kind == "subagent" || pane.Status != PaneRunning {
			continue
		}
		pane.Status = PaneFailed
		pane.UpdatedAt = now
		pane.VisibleAt = now
		if strings.TrimSpace(pane.Content) == "" {
			pane.Content = reason
		} else {
			pane.Content = strings.TrimRight(pane.Content, "\n") + "\n\n" + reason
		}
		changed = append(changed, id)
	}
	for i := range m.Queue {
		pane := &m.Queue[i].Pane
		if pane.Persistent || pane.Kind == "subagent" || pane.Status != PaneRunning {
			continue
		}
		pane.Status = PaneFailed
		pane.UpdatedAt = now
		pane.VisibleAt = now
		if strings.TrimSpace(pane.Content) == "" {
			pane.Content = reason
		} else {
			pane.Content = strings.TrimRight(pane.Content, "\n") + "\n\n" + reason
		}
	}
	return changed
}

// ClearCompleted removes ordinary panes left over from a previous turn while
// preserving the chat pane, persistent panes (todos and clarifications),
// subagent clients and panes that are still running. Queued completed or
// failed panes are dropped; queued running work keeps waiting for a slot.
func (m *PaneManager) ClearCompleted() []layout.ID {
	var removed []layout.ID
	for id, pane := range m.Panes {
		if id == ChatPaneID || pane == nil || pane.Persistent || pane.Kind == "subagent" || pane.Status == PaneRunning {
			continue
		}
		m.remove(id)
		removed = append(removed, id)
	}
	if len(m.Queue) > 0 {
		kept := m.Queue[:0]
		for _, request := range m.Queue {
			if request.Pane.Persistent || request.Pane.Kind == "subagent" || request.Pane.Status == PaneRunning {
				kept = append(kept, request)
			}
		}
		m.Queue = kept
	}
	m.drainQueue()
	return removed
}

func (m *PaneManager) Resize(width, height int) {
	oldLimit := m.capacityLimit()
	hadQueued := len(m.Queue) > 0
	if width > 0 {
		m.Width = width
	}
	if height > 0 {
		m.Height = height
	}
	// Resize hides excess completed panes in the FIFO queue so content and
	// active work remain available when terminal dimensions recover. Panes queued
	// by this resize wait for capacity to grow, while existing
	// queued work may immediately replace eligible completed panes.
	m.rebalanceForResize()
	if hadQueued || m.capacityLimit() > oldLimit {
		m.drainQueue()
	}
}

// rebalance queues visible panes until the layout fits its adaptive capacity.
// Only completed ordinary panes are candidates; running and protected panes
// remain visible even if that temporarily exceeds capacity.
func (m *PaneManager) rebalance() {
	for m.capacityCount() > m.capacityLimit() {
		victim := m.shrinkCandidate()
		if victim == nil {
			return
		}
		m.remove(victim.ID)
	}
}

func (m *PaneManager) rebalanceForResize() {
	for m.capacityCount() > m.capacityLimit() {
		victim := m.shrinkCandidate()
		if victim == nil {
			// Running, persistent and subagent panes are never hidden by a
			// resize; they may temporarily exceed adaptive capacity until they
			// complete or the terminal grows again.
			return
		}
		pane := *victim
		m.remove(victim.ID)
		m.Queue = append(m.Queue, PaneRequest{Pane: pane})
	}
}

func (m *PaneManager) shrinkCandidate() *Pane {
	var oldest *Pane
	for id, pane := range m.Panes {
		if id == ChatPaneID || pane == nil || pane.Persistent || pane.Kind == "subagent" || pane.Status == PaneRunning {
			continue
		}
		if oldest == nil || pane.CreatedAt.Before(oldest.CreatedAt) {
			oldest = pane
		}
	}
	return oldest
}

func (m *PaneManager) Expire(now time.Time) []layout.ID {
	var expired []layout.ID
	for id, pane := range m.Panes {
		if id == ChatPaneID || pane.Persistent || pane.Status == PaneRunning || pane.VisibleAt.IsZero() || now.Sub(pane.VisibleAt) < m.Timeout {
			continue
		}
		expired = append(expired, id)
	}
	for _, id := range expired {
		m.remove(id)
	}
	m.drainQueue()
	return expired
}

func (m *PaneManager) remove(id layout.ID) {
	if m.Tree.Remove(id, ChatPaneID) {
		delete(m.Panes, id)
	}
}

func (m *PaneManager) toolCount() int {
	count := 0
	for id, pane := range m.Panes {
		if id != ChatPaneID && !pane.Persistent {
			count++
		}
	}
	return count
}

func (m *PaneManager) capacityCount() int {
	count := 0
	for range m.Panes {
		count++
	}
	return count
}

// capacityLimit returns the number of visible panes that actually fit in the
// client at its current width and height. The two constraints keep a very
// short terminal from accepting eight one-line panes and a narrow terminal
// from accepting eight unreadably thin columns. Chat counts as one visible
// pane, matching the existing hard limit.
func (m *PaneManager) capacityLimit() int {
	limit := m.Max
	if limit < 1 || limit > 32 {
		limit = DefaultMaxPanes
	}
	if m.Width < 1 || m.Height < 1 {
		return 1
	}
	// 240 cells is a conservative average pane budget once borders, headers
	// and a few body rows are accounted for. Height/3 prevents a wide, short
	// client from splitting into panes too shallow to render a body line.
	byArea := (m.Width * m.Height) / 240
	byHeight := m.Height / 3
	return max(1, min(limit, byArea, byHeight))
}

func (m *PaneManager) evictOldest() bool {
	items := make([]*Pane, 0, m.toolCount())
	for id, pane := range m.Panes {
		if id != ChatPaneID && !pane.Persistent && pane.Kind != "subagent" && pane.Status != PaneRunning {
			items = append(items, pane)
		}
	}
	if len(items) == 0 {
		return false
	}
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.Before(items[j].CreatedAt) })
	m.remove(items[0].ID)
	return true
}

func (m *PaneManager) drainQueue() {
	for len(m.Queue) > 0 {
		limit := m.capacityLimit()
		if m.capacityCount() >= limit && !m.evictOldest() {
			return
		}
		request := m.Queue[0]
		m.Queue = m.Queue[1:]
		request.Pane.VisibleAt = m.now()
		if err := m.Tree.AddWithPriority(request.Pane.ID, ChatPaneID, m.Width, m.Height, panePriority(request.Pane)); err != nil {
			continue
		}
		m.Panes[request.Pane.ID] = &request.Pane
	}
	if len(m.Queue) > 0 && m.capacityCount() >= m.capacityLimit() {
		return
	}
	for len(m.PendingPersistent) > 0 {
		if m.capacityCount() >= m.capacityLimit() && !m.evictOldest() {
			return
		}
		p := m.PendingPersistent[0]
		m.PendingPersistent = m.PendingPersistent[1:]
		if err := m.Tree.Add(p.ID, ChatPaneID, m.Width, m.Height); err != nil {
			continue
		}
		p.VisibleAt = m.now()
		m.Panes[p.ID] = &p
	}
}

func isPaneTool(name string) bool {
	return name != "" && name != "process"
}

func panePriority(p Pane) int {
	if p.Kind == "subagent" {
		return layout.PrioritySubagent
	}
	return layout.PriorityTool
}

func paneCreatesNormalPane(tool string, args json.RawMessage) bool {
	switch tool {
	case "process", "session_search", "todo", "ask_user", "load_tool":
		return false
	case "skill":
		var input struct {
			Action string `json:"action"`
		}
		_ = json.Unmarshal(args, &input)
		return input.Action != "read"
	}
	return true
}

func paneURLs(content string) map[int]string {
	urls := map[int]string{}
	for i, line := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "https://") || strings.HasPrefix(trimmed, "http://") {
			urls[i] = strings.Fields(trimmed)[0]
		}
	}
	return urls
}

func paneForTool(id layout.ID, tool string, args json.RawMessage, now time.Time) Pane {
	p := Pane{ID: id, Tool: tool, Title: tool, Kind: "generic", Status: PaneRunning, CreatedAt: now}
	switch tool {
	case "terminal":
		p.Kind = "terminal"
		var input struct {
			Command string `json:"command"`
			WorkDir string `json:"workdir"`
		}
		_ = json.Unmarshal(args, &input)
		p.Command, p.WorkDir = input.Command, input.WorkDir
		p.Title = strings.TrimSpace(input.Command)
		if p.Title == "" {
			p.Title = "terminal"
		}
	case "read_file":
		p.Kind = "code"
		var input struct {
			Path string `json:"path"`
		}
		_ = json.Unmarshal(args, &input)
		p.Title = input.Path
	case "edit_file", "write_file":
		p.Kind = "diff"
		var input struct {
			Path string `json:"path"`
		}
		_ = json.Unmarshal(args, &input)
		p.Title = input.Path
	case "todo":
		p.Title = "TODO"
	case "web_search":
		p.Kind = "websearch"
		var input struct {
			Query string `json:"query"`
		}
		_ = json.Unmarshal(args, &input)
		p.Title = input.Query
	case "web_fetch", "web_extract":
		p.Kind = "markdown"
		var input struct {
			URL string `json:"url"`
		}
		_ = json.Unmarshal(args, &input)
		p.Title = input.URL
	case "web_browse":
		p.Kind = "markdown"
		var input struct {
			URL     string `json:"url"`
			Session string `json:"session"`
		}
		_ = json.Unmarshal(args, &input)
		p.Title = input.URL
		if p.Title == "" {
			p.Title = input.Session
		}
		if p.Title == "" {
			p.Title = "web_browse"
		}
	case "web_crawl":
		p.Kind = "markdown"
		var input struct {
			URL    string `json:"url"`
			JobID  string `json:"job_id"`
			Action string `json:"action"`
		}
		_ = json.Unmarshal(args, &input)
		p.Title = input.URL
		if p.Title == "" {
			p.Title = input.JobID
		}
		if p.Title == "" {
			p.Title = "web_crawl"
		}
	case "web_recall":
		var input struct {
			Action     string `json:"action"`
			Query      string `json:"query"`
			DocumentID string `json:"document_id"`
		}
		_ = json.Unmarshal(args, &input)
		p.Title = input.Action
		if p.Title == "" {
			p.Title = "search"
		}
		if input.Query != "" {
			p.Title += ": " + input.Query
		} else if input.DocumentID != "" {
			p.Title += ": " + input.DocumentID
		}
	case "web_capabilities":
		p.Title = "web capabilities"
	case "memory":
		var input struct {
			Action string `json:"action"`
		}
		_ = json.Unmarshal(args, &input)
		p.Title = "MEMORY.md"
		if input.Action == "read" {
			p.Kind = "markdown"
		} else {
			p.Kind = "diff"
		}
	case "skill":
		var input struct {
			Name   string `json:"name"`
			Action string `json:"action"`
		}
		_ = json.Unmarshal(args, &input)
		p.Kind = "diff"
		p.Title = input.Name
	}
	return p
}

func (m *PaneManager) Sorted() []*Pane {
	leaves := m.Tree.Leaves(m.Width, m.Height)
	out := make([]*Pane, 0, len(leaves))
	for _, leaf := range leaves {
		if pane := m.Panes[leaf.ID]; pane != nil {
			out = append(out, pane)
		}
	}
	return out
}

func (p Pane) StateText() string {
	switch p.Status {
	case PaneRunning:
		return "running"
	case PaneFailed:
		if p.ExitCode != nil {
			return fmt.Sprintf("failed · exit %d", *p.ExitCode)
		}
		return "failed"
	default:
		if p.ExitCode != nil && *p.ExitCode != 0 {
			return fmt.Sprintf("completed · exit %d", *p.ExitCode)
		}
		return "completed"
	}
}
