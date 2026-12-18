package tui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// cellPos identifies a cell inside a read-only region: a row index plus a
// column inside that row's un-scoped coordinate space (display cells for pane
// bodies, rune indexes for the chat input).
type cellPos struct {
	Row int
	Col int
}

// selection is the shared selection model used by pane bodies and by the chat
// input. Both endpoints live in content space, so scrolling a region never
// moves a selection that was made inside it.
type selection struct {
	Anchor cellPos
	Focus  cellPos
}

// empty reports whether the selection covers no text.
func (s *selection) empty() bool {
	return s == nil || s.Anchor == s.Focus
}

// ordered returns the selection endpoints with the earlier one first.
func (s *selection) ordered() (cellPos, cellPos) {
	if s.Anchor.Row < s.Focus.Row || (s.Anchor.Row == s.Focus.Row && s.Anchor.Col <= s.Focus.Col) {
		return s.Anchor, s.Focus
	}
	return s.Focus, s.Anchor
}

// covers reports whether the selection spans the given row.
func (s *selection) covers(row int) bool {
	if s.empty() {
		return false
	}
	start, end := s.ordered()
	return row >= start.Row && row <= end.Row
}

// bodyRow is one line of a pane body before horizontal scrolling: the
// stationary chrome (line-number gutter and diff marker) followed by the full
// line content. Keeping the chrome separate is what lets line-number gutters
// stay fixed while the content scrolls underneath them.
type bodyRow struct {
	thoughtIndex int    // -1 for ordinary lines; identifies a clickable collapsible heading
	chrome       string // cells that never scroll horizontally
	text         string // full line content, possibly ANSI styled

	// fill pads the row to the full width with spaces, and background wraps
	// the padded row in a background colour (diff +/- lines).
	fill       bool
	background string
}

// full returns the row as it would be drawn with no horizontal scrolling.
func (r bodyRow) full() string { return r.chrome + r.text }

// width returns the display width of the un-scrolled row.
func (r bodyRow) width() int { return ansi.StringWidth(r.full()) }

// chromeWidth returns the number of stationary cells at the start of the row.
func (r bodyRow) chromeWidth() int { return ansi.StringWidth(r.chrome) }

// clampInt keeps v inside [low, high].
func clampInt(v, low, high int) int {
	if high < low {
		return high
	}
	if v < low {
		return low
	}
	if v > high {
		return high
	}
	return v
}

// highlightCells wraps the display cells [start, end) of an already exact-width
// row in reverse video. Only SGR attributes are added, so the row keeps exactly
// the same display width and can still be measured, padded and bordered by the
// fixed-size rendering pipeline.
func highlightCells(row string, start, end int) string {
	if row == "" || end <= start || start < 0 {
		return row
	}
	var out strings.Builder
	cell := 0
	selected := false
	pos := 0
	for _, loc := range sgrSequence.FindAllStringIndex(row, -1) {
		out.WriteString(highlightSegment(row[pos:loc[0]], &cell, start, end, &selected))
		sequence := row[loc[0]:loc[1]]
		out.WriteString(sequence)
		// An embedded reset (from syntax highlighting or a style boundary)
		// would silently end the highlight, so re-arm it while selected.
		if selected && isResetSequence(sequence) {
			out.WriteString(setReverse)
		}
		pos = loc[1]
	}
	out.WriteString(highlightSegment(row[pos:], &cell, start, end, &selected))
	if selected {
		out.WriteString(resetReverse)
	}
	return out.String()
}

// isResetSequence reports whether an SGR sequence clears all attributes.
func isResetSequence(sequence string) bool {
	return sequence == "\x1b[m" || sequence == "\x1b[0m" || strings.HasPrefix(sequence, "\x1b[0;")
}

const (
	setReverse   = "\x1b[7m"
	resetReverse = "\x1b[27m"
)

// highlightSegment rewrites one run of printable text, turning the selection
// on and off at cell boundaries. Boundaries are rounded to whole runes so a
// double-width character is never split in half.
func highlightSegment(text string, cell *int, start, end int, selected *bool) string {
	if text == "" {
		return ""
	}
	var out strings.Builder
	for _, r := range text {
		width := ansi.StringWidth(string(r))
		if !*selected && *cell >= start && *cell < end {
			out.WriteString(setReverse)
			*selected = true
		}
		out.WriteRune(r)
		*cell += width
		if *selected && *cell >= end {
			out.WriteString(resetReverse)
			*selected = false
		}
	}
	return out.String()
}

// extractSelection returns the plain text covered by sel across the given body
// rows. Stationary chrome (line-number gutters and diff markers), ANSI styling
// and viewport padding are all removed, so the result is exactly the source
// text the user highlighted and nothing else.
func extractSelection(rows []bodyRow, sel *selection) string {
	if sel.empty() {
		return ""
	}
	start, end := sel.ordered()
	if end.Row < 0 {
		return ""
	}
	var lines []string
	for row := max(0, start.Row); row <= end.Row && row < len(rows); row++ {
		source := rows[row]
		chrome := source.chromeWidth()
		width := source.width()
		colStart := 0
		if row == start.Row {
			colStart = clampInt(start.Col, 0, width)
		}
		colEnd := width
		if row == end.Row {
			colEnd = clampInt(end.Col, 0, width)
		}
		// Map from whole-row columns to columns of the scrollable text: the
		// chrome is never part of the copied text.
		textStart := max(colStart-chrome, 0)
		textEnd := min(max(colEnd-chrome, 0), ansi.StringWidth(source.text))
		if colEnd <= chrome || textEnd <= textStart {
			lines = append(lines, "")
			continue
		}
		// Renderers pad rows out to the pane width; that padding is presentation,
		// not source text, and must not end up on the clipboard.
		lines = append(lines, strings.TrimRight(ansi.Strip(ansi.Cut(source.text, textStart, textEnd)), " "))
	}
	return strings.Join(lines, "\n")
}

// selectedRanges returns the display cell ranges that sel occupies on the
// given body row, mapped through the row's horizontal scroll and clamped to the
// row's real content so viewport padding is never highlighted. The chrome and
// the content move independently, which can leave two separate ranges.
func selectedRanges(row bodyRow, sourceRow int, sel *selection, horizontalOffset int) [][2]int {
	if sel.empty() || !sel.covers(sourceRow) {
		return nil
	}
	start, end := sel.ordered()
	rowStart := 0
	if sourceRow == start.Row {
		rowStart = clampInt(start.Col, 0, row.width())
	}
	rowEnd := row.width()
	if sourceRow == end.Row {
		rowEnd = clampInt(end.Col, 0, row.width())
	}
	if rowEnd <= rowStart {
		return nil
	}

	chrome := row.chromeWidth()
	textWidth := ansi.StringWidth(row.text)
	var ranges [][2]int
	// The chrome never scrolls, so its columns map one to one.
	if rowStart < chrome {
		ranges = append(ranges, [2]int{rowStart, min(rowEnd, chrome)})
	}
	// The content behind the chrome shifts left by the horizontal offset and
	// disappears off its left edge when scrolled.
	if rowEnd > chrome {
		screenStart := max(max(rowStart, chrome)-horizontalOffset, chrome)
		screenEnd := min(rowEnd-horizontalOffset, max(chrome, chrome+textWidth-horizontalOffset))
		if screenEnd > screenStart {
			ranges = append(ranges, [2]int{screenStart, screenEnd})
		}
	}
	return mergeRanges(ranges)
}

// mergeRanges joins ranges that touch or overlap so a row is rewritten once.
func mergeRanges(ranges [][2]int) [][2]int {
	if len(ranges) < 2 {
		return ranges
	}
	merged := ranges[:1]
	for _, r := range ranges[1:] {
		last := &merged[len(merged)-1]
		if r[0] <= last[1] {
			last[1] = max(last[1], r[1])
			continue
		}
		merged = append(merged, r)
	}
	return merged
}

// applySelection highlights sel on one already exact-width body row.
func applySelection(row string, sourceRow int, body bodyRow, sel *selection, horizontalOffset int) string {
	for _, cells := range selectedRanges(body, sourceRow, sel, horizontalOffset) {
		row = highlightCells(row, cells[0], cells[1])
	}
	return row
}
