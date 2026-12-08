package tui

import (
	"strings"
	"unicode"

	"github.com/atotto/clipboard"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// inputRepositionMsg asks the textarea to re-run its viewport follow logic.
// The textarea repositions its viewport for any message it receives, which is
// how the model makes it re-follow a cursor it moved programmatically.
type inputRepositionMsg struct{}

// inputPasteMsg carries clipboard text back into the update loop.
type inputPasteMsg struct {
	text string
	err  error
}

// clipboardResultMsg reports the outcome of a clipboard write.
type clipboardResultMsg struct {
	note string
	err  error
}

// Clipboard access is indirected through variables so tests can substitute a
// fake without touching the system clipboard.
var (
	clipboardWrite = func(text string) error { return clipboard.WriteAll(text) }
	clipboardRead  = func() (string, error) { return clipboard.ReadAll() }
)

// inputDrag captures the chat input's text rectangle at press time so a drag
// keeps mapping into the same region even if the layout shifts underneath it.
type inputDrag struct {
	x0, y0, width, height int
}

// clamp keeps a point inside the captured rectangle.
func (d inputDrag) clamp(x, y int) (int, int) {
	return clampInt(x, d.x0, d.x0+d.width-1), clampInt(y, d.y0, d.y0+d.height-1)
}

// inputTextX is the screen column where chat input text starts: one border
// cell plus the textarea prompt.
func (m *Model) inputTextX() int {
	return 1 + ansi.StringWidth(m.input.Prompt)
}

// inputTextW is the width of the textarea's text area in cells.
func (m *Model) inputTextW() int {
	return max(1, m.input.Width())
}

// inputTextRect returns the chat input's text rectangle on screen. It is only
// valid after the first View has recorded where the input block landed.
func (m *Model) inputTextRect() (inputDrag, bool) {
	rows := m.input.Height()
	if m.inputBlockY <= 0 || rows < 1 || m.width < 1 {
		return inputDrag{}, false
	}
	return inputDrag{x0: m.inputTextX(), y0: m.inputBlockY + 1, width: m.inputTextW(), height: rows}, true
}

// inputHit reports whether a point lands inside the chat input's content
// area: its rows, prompt included, border excluded.
func (m *Model) inputHit(rect inputDrag, x, y int) bool {
	if y < rect.y0 || y >= rect.y0+rect.height {
		return false
	}
	return x >= 1 && x <= rect.x0+rect.width-1
}

// recordInputBlock remembers where the chat input block landed in the final
// view. The block is always the last component, so its top border is the
// total line count minus the block's own height.
func (m *Model) recordInputBlock(view string) {
	m.inputBlockY = totalLines(view) - (m.input.Height() + 2)
}

// totalLines counts the lines of a rendered view.
func totalLines(view string) int {
	return strings.Count(view, "\n") + 1
}

// inputPosAt maps a screen point inside the input's text rectangle onto a
// position in the input's content space (logical line, rune index).
func (m *Model) inputPosAt(rect inputDrag, x, y int) cellPos {
	x, y = rect.clamp(x, y)
	displayRow := y - rect.y0 + m.inputYOffset
	cell := x - rect.x0
	lineIdx, grid, rowInGrid, rowStart, ok := m.inputRowAt(displayRow)
	if !ok {
		// Past the last wrapped row: the end of the buffer.
		lines := strings.Split(m.input.Value(), "\n")
		last := len(lines) - 1
		return cellPos{Row: last, Col: len([]rune(lines[last]))}
	}
	row := grid[rowInGrid]
	acc := 0
	for i, r := range row {
		width := ansi.StringWidth(string(r))
		if acc+width > cell {
			return cellPos{Row: lineIdx, Col: rowStart + i}
		}
		acc += width
	}
	return cellPos{Row: lineIdx, Col: rowStart + len(row)}
}

// inputRowAt resolves a display row of the wrapped input to its logical line,
// that line's wrap grid, the row inside the grid and the rune offset where
// the grid row starts.
func (m *Model) inputRowAt(displayRow int) (lineIdx int, grid [][]rune, rowInGrid, rowStart int, ok bool) {
	if displayRow < 0 {
		return 0, nil, 0, 0, false
	}
	width := m.input.Width()
	for i, line := range strings.Split(m.input.Value(), "\n") {
		rows := inputWrap([]rune(line), width)
		if displayRow < len(rows) {
			start := 0
			for j := 0; j < displayRow; j++ {
				start += len(rows[j])
			}
			return i, rows, displayRow, start, true
		}
		displayRow -= len(rows)
	}
	return 0, nil, 0, 0, false
}

// inputWrap mirrors bubbles/textarea's wrap exactly so click mapping, cursor
// placement and viewport tracking agree with what the textarea renders.
func inputWrap(runes []rune, width int) [][]rune {
	var (
		lines  = [][]rune{{}}
		word   = []rune{}
		row    int
		spaces int
	)
	if width < 1 {
		width = 1
	}

	// Word wrap the runes
	for _, r := range runes {
		if unicode.IsSpace(r) {
			spaces++
		} else {
			word = append(word, r)
		}

		if spaces > 0 {
			if ansi.StringWidth(string(lines[row]))+ansi.StringWidth(string(word))+spaces > width {
				row++
				lines = append(lines, []rune{})
				lines[row] = append(lines[row], word...)
				lines[row] = append(lines[row], inputRepeatSpaces(spaces)...)
				spaces = 0
				word = nil
			} else {
				lines[row] = append(lines[row], word...)
				lines[row] = append(lines[row], inputRepeatSpaces(spaces)...)
				spaces = 0
				word = nil
			}
		} else {
			// If the last character is a double-width rune, then we may not
			// be able to add it to this line as it might go past the width.
			lastCharLen := ansi.StringWidth(string(word[len(word)-1]))
			if ansi.StringWidth(string(word))+lastCharLen > width {
				if len(lines[row]) > 0 {
					row++
					lines = append(lines, []rune{})
				}
				lines[row] = append(lines[row], word...)
				word = nil
			}
		}
	}

	if ansi.StringWidth(string(lines[row]))+ansi.StringWidth(string(word))+spaces >= width {
		lines = append(lines, []rune{})
		lines[row+1] = append(lines[row+1], word...)
		spaces++
		lines[row+1] = append(lines[row+1], inputRepeatSpaces(spaces)...)
	} else {
		lines[row] = append(lines[row], word...)
		spaces++
		lines[row] = append(lines[row], inputRepeatSpaces(spaces)...)
	}

	return lines
}

func inputRepeatSpaces(n int) []rune {
	return []rune(strings.Repeat(" ", n))
}

// inputDisplayRows returns how many wrapped rows the current value occupies
// at the textarea's width.
func (m *Model) inputDisplayRows() int {
	width := m.input.Width()
	total := 0
	for _, line := range strings.Split(m.input.Value(), "\n") {
		total += len(inputWrap([]rune(line), width))
	}
	return total
}

// inputContentLines mirrors the line count of the textarea's viewport
// content: the rendered rows plus the end-of-buffer padding rows.
func (m *Model) inputContentLines() int {
	if m.input.Value() == "" {
		// The textarea shows its placeholder instead of the value.
		return m.input.Height() + 1
	}
	return m.inputDisplayRows() + m.input.Height() + 1
}

// inputCursorRow is the cursor's display row, mirroring the textarea's own
// cursorLineNumber.
func (m *Model) inputCursorRow() int {
	row := m.input.LineInfo().RowOffset
	width := m.input.Width()
	lines := strings.Split(m.input.Value(), "\n")
	for i := 0; i < m.input.Line() && i < len(lines); i++ {
		row += len(inputWrap([]rune(lines[i]), width))
	}
	return row
}

// inputCursorPos is the cursor's position in content space (logical line,
// rune index).
func (m *Model) inputCursorPos() cellPos {
	info := m.input.LineInfo()
	return cellPos{Row: m.input.Line(), Col: info.StartColumn + info.ColumnOffset}
}

// syncInputOffset keeps the model's mirror of the textarea viewport offset.
// It applies exactly the rule textarea.repositionView uses, from the same
// state, so the mirror never drifts from what the textarea is showing.
func (m *Model) syncInputOffset() {
	height := m.input.Height()
	if height < 1 {
		return
	}
	row := m.inputCursorRow()
	maxOffset := max(0, m.inputStaleLines-height)
	if row < m.inputYOffset {
		m.inputYOffset = clampInt(row, 0, maxOffset)
		return
	}
	if row > m.inputYOffset+height-1 && m.inputYOffset < maxOffset {
		m.inputYOffset = clampInt(row-height+1, 0, maxOffset)
	}
}

// updateInput runs one message through the textarea and re-syncs the offset
// mirror.
func (m *Model) updateInput(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	m.syncInputOffset()
	return cmd
}

// repositionInput forces the textarea to re-follow the cursor (its Update
// repositions the viewport for any message) and mirrors the result.
func (m *Model) repositionInput() tea.Cmd {
	return m.updateInput(inputRepositionMsg{})
}

// mutateInput applies a programmatic edit to the textarea and then lets both
// sides reposition together.
func (m *Model) mutateInput(edit func()) tea.Cmd {
	edit()
	return m.repositionInput()
}

// setInputValue replaces the whole input value (history, completion). The
// textarea resets its viewport to the top when the value is set.
func (m *Model) setInputValue(value string) tea.Cmd {
	m.input.SetValue(value)
	m.inputYOffset = 0
	m.inputSel = nil
	return m.repositionInput()
}

// resetInput clears the input after a submit.
func (m *Model) resetInput() {
	m.input.Reset()
	m.inputYOffset = 0
	m.inputSel = nil
}

// moveInputCursorRaw moves the textarea cursor without touching either
// viewport; callers follow up with repositionInput so the textarea and the
// mirror reposition from the same state.
func (m *Model) moveInputCursorRaw(pos cellPos) {
	lines := strings.Split(m.input.Value(), "\n")
	row := clampInt(pos.Row, 0, len(lines)-1)
	col := clampInt(pos.Col, 0, len([]rune(lines[row])))
	// CursorUp/CursorDown walk display rows, so bound the walk by the total
	// number of display rows plus slack.
	bound := m.inputDisplayRows() + len(lines) + 8
	for i := 0; m.input.Line() < row && i < bound; i++ {
		m.input.CursorDown()
	}
	for i := 0; m.input.Line() > row && i < bound; i++ {
		m.input.CursorUp()
	}
	m.input.SetCursor(col)
}

// setInputCursor moves the cursor to a content-space position and keeps the
// viewport following it.
func (m *Model) setInputCursor(pos cellPos) tea.Cmd {
	m.moveInputCursorRaw(pos)
	return m.repositionInput()
}

// insertInputText types text at the cursor, replacing any active selection.
func (m *Model) insertInputText(text string) tea.Cmd {
	if !m.inputSel.empty() {
		// The cursor blink command from the deletion is not interesting;
		// the reposition below re-syncs both sides anyway.
		_, _ = m.deleteInputSelection()
	}
	return m.mutateInput(func() { m.input.InsertString(text) })
}

// inputSelectionBounds returns the ordered, clamped endpoints of the input
// selection against the current value.
func (m *Model) inputSelectionBounds() (cellPos, cellPos, bool) {
	if m.inputSel.empty() {
		return cellPos{}, cellPos{}, false
	}
	lines := strings.Split(m.input.Value(), "\n")
	start, end := clampCellPos(m.inputSel.Anchor, lines), clampCellPos(m.inputSel.Focus, lines)
	if start.Row > end.Row || (start.Row == end.Row && start.Col > end.Col) {
		start, end = end, start
	}
	if end.Row < start.Row || (end.Row == start.Row && end.Col <= start.Col) {
		return cellPos{}, cellPos{}, false
	}
	return start, end, true
}

// clampCellPos keeps a content-space position inside the given lines.
func clampCellPos(pos cellPos, lines []string) cellPos {
	row := clampInt(pos.Row, 0, len(lines)-1)
	return cellPos{Row: row, Col: clampInt(pos.Col, 0, len([]rune(lines[row])))}
}

// extractInputSelection returns the plain text covered by the input selection.
func (m *Model) extractInputSelection() string {
	start, end, ok := m.inputSelectionBounds()
	if !ok {
		return ""
	}
	lines := strings.Split(m.input.Value(), "\n")
	out := make([]string, 0, end.Row-start.Row+1)
	for row := start.Row; row <= end.Row; row++ {
		runes := []rune(lines[row])
		from, to := 0, len(runes)
		if row == start.Row {
			from = start.Col
		}
		if row == end.Row {
			to = end.Col
		}
		out = append(out, string(runes[from:to]))
	}
	return strings.Join(out, "\n")
}

// deleteInputSelection removes the selected text and leaves the cursor where
// the selection began. It reports whether anything was removed.
func (m *Model) deleteInputSelection() (bool, tea.Cmd) {
	start, end, ok := m.inputSelectionBounds()
	if !ok {
		m.inputSel = nil
		return false, nil
	}
	lines := strings.Split(m.input.Value(), "\n")
	head := []rune(lines[start.Row])[:start.Col]
	tail := []rune(lines[end.Row])[end.Col:]
	var rebuilt strings.Builder
	for i := 0; i < start.Row; i++ {
		rebuilt.WriteString(lines[i])
		rebuilt.WriteByte('\n')
	}
	rebuilt.WriteString(string(head))
	rebuilt.WriteString(string(tail))
	for i := end.Row + 1; i < len(lines); i++ {
		rebuilt.WriteByte('\n')
		rebuilt.WriteString(lines[i])
	}
	m.inputSel = nil
	m.input.SetValue(rebuilt.String())
	m.inputYOffset = 0
	m.moveInputCursorRaw(start)
	return true, m.repositionInput()
}

// selectAllInput selects the entire input value.
func (m *Model) selectAllInput() tea.Cmd {
	lines := strings.Split(m.input.Value(), "\n")
	end := cellPos{Row: len(lines) - 1, Col: len([]rune(lines[len(lines)-1]))}
	m.inputSel = &selection{Anchor: cellPos{}, Focus: end}
	return m.setInputCursor(end)
}

// shiftSelectionKeys maps a shift+arrow style binding onto the plain key the
// textarea understands for moving the cursor.
var shiftSelectionKeys = map[string]tea.KeyType{
	"shift+left":  tea.KeyLeft,
	"shift+right": tea.KeyRight,
	"shift+up":    tea.KeyUp,
	"shift+down":  tea.KeyDown,
	"shift+home":  tea.KeyHome,
	"shift+end":   tea.KeyEnd,
}

// extendInputSelection moves the cursor with a plain key and pulls the
// selection's focus along with it, starting a selection at the cursor when
// there is none yet.
func (m *Model) extendInputSelection(binding string) tea.Cmd {
	plain, ok := shiftSelectionKeys[binding]
	if !ok {
		return nil
	}
	cursor := m.inputCursorPos()
	if m.inputSel.empty() {
		m.inputSel = &selection{Anchor: cursor, Focus: cursor}
	}
	cmd := m.updateInput(tea.KeyMsg{Type: plain})
	m.inputSel.Focus = m.inputCursorPos()
	return cmd
}

// inputCursorKeys are the keys that move the input cursor; an active input
// selection is dropped when one of them is handled by the textarea.
var inputCursorKeys = map[string]bool{
	"left": true, "right": true, "up": true, "down": true,
	"home": true, "end": true,
	"ctrl+f": true, "ctrl+b": true, "ctrl+n": true, "ctrl+p": true,
	"ctrl+home": true, "ctrl+end": true,
	"alt+left": true, "alt+right": true, "alt+f": true, "alt+b": true,
	"alt+<": true, "alt+>": true,
}

// inputDeleteKeys remove text; while a selection is active they remove the
// selection instead of the character under the cursor.
var inputDeleteKeys = map[string]bool{
	"backspace": true, "ctrl+h": true,
	"delete": true, "ctrl+d": true,
	"ctrl+k": true, "ctrl+u": true,
	"ctrl+w": true, "alt+backspace": true, "alt+delete": true,
}

// highlightInputView overlays the input selection on the rendered textarea
// view. Only the text columns after the prompt are touched and only visible
// rows are rewritten, so the view keeps its exact size.
func (m *Model) highlightInputView(view string) string {
	if m.inputSel.empty() {
		return view
	}
	start, end, ok := m.inputSelectionBounds()
	if !ok {
		return view
	}
	promptWidth := ansi.StringWidth(m.input.Prompt)
	lines := strings.Split(view, "\n")
	changed := false
	for i := range lines {
		lineIdx, grid, rowInGrid, rowStart, found := m.inputRowAt(m.inputYOffset + i)
		if !found || lineIdx < start.Row || lineIdx > end.Row {
			continue
		}
		row := grid[rowInGrid]
		from, to := 0, len(row)
		if lineIdx == start.Row {
			from = clampInt(start.Col-rowStart, 0, len(row))
		}
		if lineIdx == end.Row {
			to = clampInt(end.Col-rowStart, 0, len(row))
		}
		if to <= from {
			continue
		}
		cellFrom := ansi.StringWidth(string(row[:from]))
		cellTo := ansi.StringWidth(string(row[:to]))
		if cellTo <= cellFrom {
			continue
		}
		if highlighted := highlightCells(lines[i], promptWidth+cellFrom, promptWidth+cellTo); highlighted != lines[i] {
			lines[i] = highlighted
			changed = true
		}
	}
	if !changed {
		return view
	}
	return strings.Join(lines, "\n")
}

// copyToClipboard writes text to the system clipboard asynchronously so the
// UI never blocks on the clipboard helper process.
func (m *Model) copyToClipboard(text, note string) tea.Cmd {
	return func() tea.Msg {
		if err := clipboardWrite(text); err != nil {
			return clipboardResultMsg{err: err}
		}
		return clipboardResultMsg{note: note}
	}
}

// paneBodyWidth returns the content width of a pane's body, the width its
// selection coordinate space is built at.
func (m *Model) paneBodyWidth(pane *Pane) int {
	rect, ok := m.panes.Tree.Find(pane.ID, m.panes.Width, m.panes.Height)
	if !ok {
		return 1
	}
	return paneViewportFor(pane, rect.Width, rect.Height, m.panes.now(), m.panes.Timeout).contentWidth
}

// hasTextSelection reports whether the focused pane body or the chat input
// holds selected text.
func (m *Model) hasTextSelection() bool {
	if pane := m.panes.Panes[m.focus]; pane != nil && !pane.Sel.empty() {
		return true
	}
	return !m.inputSel.empty()
}

// selectionText returns the plain text covered by the focused selection:
// the focused pane body's selection, or the chat input's selection.
func (m *Model) selectionText() string {
	if pane := m.panes.Panes[m.focus]; pane != nil && !pane.Sel.empty() {
		width := m.paneBodyWidth(pane)
		return extractSelection(paneBodySource(pane, width), pane.Sel)
	}
	return m.extractInputSelection()
}

// copySelection copies the focused pane's selection, falling back to the chat
// input's selection.
func (m *Model) copySelection() tea.Cmd {
	if !m.hasTextSelection() {
		m.status = "nothing selected"
		return nil
	}
	return m.copyToClipboard(m.selectionText(), "selection copied")
}

// cutInputSelection cuts the chat input's selection to the clipboard. Pane
// bodies are read-only and are never cut.
func (m *Model) cutInputSelection() tea.Cmd {
	if m.inputSel.empty() {
		m.status = "nothing selected"
		return nil
	}
	text := m.extractInputSelection()
	_, cmd := m.deleteInputSelection()
	return tea.Batch(m.copyToClipboard(text, "selection cut"), cmd)
}

// pasteInputCmd reads the clipboard and feeds the text to the input.
func (m *Model) pasteInputCmd() tea.Cmd {
	return func() tea.Msg {
		text, err := clipboardRead()
		if err != nil {
			return inputPasteMsg{err: err}
		}
		return inputPasteMsg{text: text}
	}
}
