package tui

import (
	tea "github.com/charmbracelet/bubbletea"
	"github.com/featheragent/featheragent/internal/tui/layout"
)

// dragKind says what the press currently in progress is dragging.
type dragKind uint8

const (
	dragNone dragKind = iota
	dragBody
	dragInput
)

// horizontalScrollStep is how many columns one horizontal wheel tick moves.
const horizontalScrollStep = 4

// bodyDrag captures a pane body's geometry at press time: where the body sits
// on screen, how wide it is, and the un-scrolled source rows it was built
// from. Capturing once keeps a drag mapping into the same region even if the
// layout or content changes underneath it.
type bodyDrag struct {
	paneID  layout.ID
	x0, y0  int
	width   int // body content width
	height  int // body height in rows
	scrollX int // horizontal offset at press time
	scroll  int // resolved vertical offset at press time
	rows    []bodyRow
}

// clamp keeps a point inside the captured body rectangle.
func (d bodyDrag) clamp(x, y int) (int, int) {
	return clampInt(x, d.x0, d.x0+d.width-1), clampInt(y, d.y0, d.y0+d.height-1)
}

// dragAutoScrollStep bounds how many source rows one pointer event may scroll,
// so an overshooting drag cannot jump through the whole document at once.
const dragAutoScrollStep = 3

// autoScrollLines returns how many source rows a drag should scroll for the
// given pointer row. The top and bottom body rows keep extending the selection
// while there is more source text above or below them.
func (d bodyDrag) autoScrollLines(y int) int {
	if d.height < 1 {
		return 0
	}
	top, bottom := d.y0, d.y0+d.height-1
	switch {
	case y < top:
		return clampInt(y-top, -dragAutoScrollStep, -1)
	case y > bottom:
		return clampInt(y-bottom, 1, dragAutoScrollStep)
	case y == top && d.scroll > 0:
		return -1
	case y == bottom && d.scroll+d.height < len(d.rows):
		return 1
	}
	return 0
}

// autoScrollBodyDrag advances the captured view and the pane's scroll position
// together, keeping the selection endpoints in document coordinates.
func (m *Model) autoScrollBodyDrag(drag *bodyDrag, pane *Pane, y int) {
	lines := drag.autoScrollLines(y)
	if lines == 0 {
		return
	}
	maxScroll := max(0, len(drag.rows)-drag.height)
	next := clampInt(drag.scroll+lines, 0, maxScroll)
	if next == drag.scroll {
		return
	}
	drag.scroll = next
	pane.Scroll = next
	if pane.ID == ChatPaneID {
		m.chatFollow = next >= maxScroll
		if m.chatFollow {
			pane.Scroll = -1
		}
	}
}

// posAt maps a screen point inside the body onto the source row and column it
// shows: the vertical scroll shifts the row, and columns past the stationary
// chrome are shifted by the horizontal scroll, exactly like renderBodyRow
// draws them.
func (d bodyDrag) posAt(x, y int) (cellPos, bool) {
	if len(d.rows) == 0 || d.width < 1 {
		return cellPos{}, false
	}
	row := clampInt(d.scroll+(y-d.y0), 0, len(d.rows)-1)
	cell := clampInt(x-d.x0, 0, d.width-1)
	col := cell
	if cell >= d.rows[row].chromeWidth() {
		col = cell + d.scrollX
	}
	return cellPos{Row: row, Col: col}, true
}

// paneAt returns the pane whose leaf contains the point, or nil when the point
// is outside every pane (the status bar and the chat input live there).
func (m *Model) paneAt(x, y int) *Pane {
	for _, leaf := range m.panes.Tree.Leaves(m.panes.Width, m.panes.Height) {
		if x >= leaf.Rect.X && x < leaf.Rect.X+leaf.Rect.Width &&
			y >= leaf.Rect.Y && y < leaf.Rect.Y+leaf.Rect.Height {
			return m.panes.Panes[leaf.ID]
		}
	}
	return nil
}

// captureBodyDrag builds the drag geometry for a press that landed inside a
// pane's body. Presses on headers, footers and borders are not body hits: the
// body is the only region that behaves like a read-only editor.
func (m *Model) captureBodyDrag(x, y int) (bodyDrag, bool) {
	for _, leaf := range m.panes.Tree.Leaves(m.panes.Width, m.panes.Height) {
		if x < leaf.Rect.X || x >= leaf.Rect.X+leaf.Rect.Width ||
			y < leaf.Rect.Y || y >= leaf.Rect.Y+leaf.Rect.Height {
			continue
		}
		pane := m.panes.Panes[leaf.ID]
		// Panes too small to render have no body to select from.
		if pane == nil || leaf.Rect.Width < 4 || leaf.Rect.Height < 3 {
			return bodyDrag{}, false
		}
		viewport := paneViewportFor(pane, leaf.Rect.Width, leaf.Rect.Height, m.panes.now(), m.panes.Timeout)
		if viewport.bodyHeight < 1 || viewport.contentWidth < 1 {
			return bodyDrag{}, false
		}
		rows := paneBodySource(pane, viewport.contentWidth)
		if len(rows) == 0 {
			return bodyDrag{}, false
		}
		drag := bodyDrag{
			paneID:  leaf.ID,
			x0:      leaf.Rect.X + 1 + viewport.inset,
			y0:      leaf.Rect.Y + 2 + boolInt(viewport.showTarget),
			width:   viewport.contentWidth,
			height:  viewport.bodyHeight,
			scrollX: pane.ScrollX,
			scroll:  resolveScroll(pane.Scroll, len(rows), viewport.bodyHeight),
			rows:    rows,
		}
		if x < drag.x0 || x >= drag.x0+drag.width || y < drag.y0 || y >= drag.y0+drag.height {
			return bodyDrag{}, false
		}
		return drag, true
	}
	return bodyDrag{}, false
}

// clearPaneSelections drops every pane selection except the one being kept.
func (m *Model) clearPaneSelections(except layout.ID) {
	for id, pane := range m.panes.Panes {
		if id != except {
			pane.Sel = nil
		}
	}
}

// handleMouseEvent routes one normalised mouse event: the wheel scrolls
// whatever pane is under the cursor without touching focus, and buttons
// drive click-drag selection in the input or in a pane body.
func (m *Model) handleMouseEvent(ev mouseEvent) tea.Cmd {
	if m.overlay != "" {
		return nil
	}
	if isWheelButton(ev.Button) {
		return m.handleWheel(ev)
	}
	switch ev.Action {
	case tea.MouseActionPress:
		return m.mousePress(ev)
	case tea.MouseActionMotion:
		return m.mouseMotion(ev)
	case tea.MouseActionRelease:
		return m.mouseRelease(ev)
	}
	return nil
}

// handleWheel scrolls the pane under the cursor. Shift+wheel and the
// horizontal wheel buttons scroll horizontally; everything else scrolls
// vertically. Focus and selections are untouched.
func (m *Model) handleWheel(ev mouseEvent) tea.Cmd {
	pane := m.paneAt(ev.X, ev.Y)
	if pane == nil {
		return nil
	}
	horizontal := ev.Shift || ev.Button == tea.MouseButtonWheelLeft || ev.Button == tea.MouseButtonWheelRight
	if horizontal {
		direction := -1
		if ev.Button == tea.MouseButtonWheelRight {
			direction = 1
		}
		m.scrollPaneX(pane, direction)
		return nil
	}
	direction := 1
	if ev.Button == tea.MouseButtonWheelUp {
		direction = -1
	}
	return m.scrollPane(pane, direction)
}

// scrollPaneX scrolls a pane's content horizontally. The chat body soft-wraps
// and is drawn without a horizontal offset, so it never scrolls sideways.
func (m *Model) scrollPaneX(pane *Pane, direction int) {
	if pane.ID == ChatPaneID {
		return
	}
	pane.ScrollX = max(0, pane.ScrollX+direction*horizontalScrollStep)
}

// mousePress starts a selection in the chat input or in the pane body under
// the cursor, moving keyboard focus only when a pane is clicked.
func (m *Model) mousePress(ev mouseEvent) tea.Cmd {
	m.pendingURL = ""
	if rect, ok := m.inputTextRect(); ok && m.inputHit(rect, ev.X, ev.Y) {
		m.focus = ChatPaneID
		m.clearPaneSelections("")
		pos := m.inputPosAt(rect, ev.X, ev.Y)
		if ev.Shift && !m.inputSel.empty() {
			m.inputSel.Focus = pos
		} else {
			m.inputSel = &selection{Anchor: pos, Focus: pos}
		}
		m.dragKind = dragInput
		m.dragRect = rect
		return m.setInputCursor(pos)
	}
	m.focusAt(ev.X, ev.Y)
	if !ev.Shift && ev.Button == tea.MouseButtonLeft {
		if m.toggleThoughtAt(ev.X, ev.Y) {
			m.inputSel = nil
			m.dragKind = dragNone
			return nil
		}
	}
	m.inputSel = nil
	if drag, ok := m.captureBodyDrag(ev.X, ev.Y); ok {
		pane := m.panes.Panes[drag.paneID]
		pos, ok := drag.posAt(ev.X, ev.Y)
		if pane != nil && ok {
			m.clearPaneSelections(drag.paneID)
			if ev.Shift && !pane.Sel.empty() {
				pane.Sel.Focus = pos
			} else {
				pane.Sel = &selection{Anchor: pos, Focus: pos}
			}
			m.dragKind = dragBody
			m.dragBody = drag
			if pane.Kind == "websearch" {
				if rawURL := pane.URLs[pos.Row]; rawURL != "" {
					m.pendingURL = rawURL
				}
			}
			return nil
		}
	}
	m.clearPaneSelections("")
	m.dragKind = dragNone
	return nil
}

// mouseMotion extends the active selection, clamped to the rectangle that was
// captured when the press started.
func (m *Model) mouseMotion(ev mouseEvent) tea.Cmd {
	switch m.dragKind {
	case dragBody:
		pane := m.panes.Panes[m.dragBody.paneID]
		if pane == nil || pane.Sel == nil {
			return nil
		}
		m.autoScrollBodyDrag(&m.dragBody, pane, ev.Y)
		x, y := m.dragBody.clamp(ev.X, ev.Y)
		if pos, ok := m.dragBody.posAt(x, y); ok {
			pane.Sel.Focus = pos
		}
	case dragInput:
		if m.inputSel == nil {
			return nil
		}
		x, y := m.dragRect.clamp(ev.X, ev.Y)
		m.inputSel.Focus = m.inputPosAt(m.dragRect, x, y)
	}
	return nil
}

// mouseRelease ends the drag. An input drag leaves the caret where the
// selection ended so the next keystroke continues from there.
func (m *Model) mouseRelease(_ mouseEvent) tea.Cmd {
	kind := m.dragKind
	m.dragKind = dragNone
	if kind == dragBody && m.pendingURL != "" {
		pane := m.panes.Panes[m.dragBody.paneID]
		url := m.pendingURL
		m.pendingURL = ""
		if pane == nil || pane.Sel.empty() {
			openExternalURL(url)
			return nil
		}
	}
	m.pendingURL = ""
	if kind == dragInput && !m.inputSel.empty() {
		return m.setInputCursor(m.inputSel.Focus)
	}
	return nil
}

func (m *Model) toggleThoughtAt(x, y int) bool {
	drag, ok := m.captureBodyDrag(x, y)
	if !ok || drag.paneID != ChatPaneID {
		return false
	}
	row := drag.scroll + y - drag.y0
	if row < 0 || row >= len(drag.rows) {
		return false
	}
	idx := drag.rows[row].thoughtIndex
	pane := m.panes.Panes[ChatPaneID]
	if idx < 0 || idx >= len(pane.Blocks) {
		return false
	}
	b := &pane.Blocks[idx]
	b.Manual = true
	m.changeReasoningExpansion(pane, idx, !b.Expanded)
	m.focus = ChatPaneID
	return true
}
