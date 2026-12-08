package tui

import (
	"fmt"
	"strings"
	"testing"
)

func TestExtractSelectionStripsChromeANSIAndViewportPadding(t *testing.T) {
	rows := []bodyRow{
		{chrome: "1 │ ", text: "\x1b[31mhello\x1b[0m"},
		{chrome: "2 │ ", text: "world"},
		{chrome: "", text: "short", fill: true},
	}
	sel := &selection{Anchor: cellPos{Row: 0, Col: 0}, Focus: cellPos{Row: 2, Col: 40}}
	got := extractSelection(rows, sel)
	if got != "hello\nworld\nshort" {
		t.Fatalf("extracted selection = %q, want source text without gutters, ANSI or padding", got)
	}
}

func TestExtractSelectionCoversRowsOutsideViewport(t *testing.T) {
	rows := make([]bodyRow, 30)
	for i := range rows {
		rows[i] = bodyRow{chrome: "1 │ ", text: fmt.Sprintf("row %d", i)}
	}
	sel := &selection{Anchor: cellPos{Row: 2, Col: 0}, Focus: cellPos{Row: 27, Col: 10}}
	got := extractSelection(rows, sel)
	if !strings.Contains(got, "row 2\n") || !strings.Contains(got, "row 20\n") || !strings.HasSuffix(got, "row 27") {
		t.Fatalf("selection outside the viewport was not copied completely: %q", got)
	}
}

func TestBodyDragAutoScrollsAtEdgesAndKeepsDocumentRows(t *testing.T) {
	rows := make([]bodyRow, 10)
	for i := range rows {
		rows[i] = bodyRow{text: fmt.Sprintf("line %d", i)}
	}
	drag := bodyDrag{y0: 5, width: 10, height: 4, scroll: 2, rows: rows}
	if got := drag.autoScrollLines(4); got != -1 {
		t.Fatalf("above-body scroll = %d, want -1", got)
	}
	if got := drag.autoScrollLines(9); got != 1 {
		t.Fatalf("below-body scroll = %d, want 1", got)
	}
	if got := drag.autoScrollLines(6); got != 0 {
		t.Fatalf("interior scroll = %d, want 0", got)
	}
	if got := drag.autoScrollLines(5); got != -1 {
		t.Fatalf("top edge scroll = %d, want -1 while rows remain above", got)
	}
	if got := drag.autoScrollLines(8); got != 1 {
		t.Fatalf("bottom edge scroll = %d, want 1 while rows remain below", got)
	}

	model := &Model{}
	pane := &Pane{ID: "p", Scroll: 2}
	model.autoScrollBodyDrag(&drag, pane, 9)
	if drag.scroll != 3 || pane.Scroll != 3 {
		t.Fatalf("auto-scroll did not advance drag and pane together: drag=%d pane=%d", drag.scroll, pane.Scroll)
	}
	pos, ok := drag.posAt(0, 8)
	if !ok || pos.Row != 6 {
		t.Fatalf("posAt after auto-scroll = %+v, want document row 6", pos)
	}

	drag.scroll = 0
	if got := drag.autoScrollLines(5); got != 0 {
		t.Fatalf("top edge kept scrolling with no rows above: %d", got)
	}
}
