package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// paneFixture returns a pane of the given kind whose content stresses the
// rendering pipeline: long lines, ANSI styling, Unicode width and tabs.
func paneFixture(kind string) *Pane {
	long := strings.Repeat("long-line-segment-", 30)
	unicode := "界🙂 漢字 Ω→ ünïcödé"
	ansiStyled := "\x1b[31mred\x1b[0m \x1b[1;34mblue\x1b[0m text"
	pane := &Pane{ID: "fixture", Tool: "read_file", Title: "src/main.go", Kind: kind, Status: PaneCompleted, VisibleAt: time.Unix(100, 0)}
	switch kind {
	case "chat":
		pane.Tool, pane.Title = "chat", "Chat"
		pane.Content = "# Heading\n\n" + ansiStyled + "\n\n" + long + "\n\n" + unicode +
			"\n\n- item one\n- item two\n\n\ttab indented block\n"
	case "terminal":
		pane.Tool, pane.Title = "terminal", "terminal"
		pane.Command = "go\ttest ./..."
		pane.Content = ansiStyled + "\n" + long + "\n" + unicode + "\n\ttabbed\tline\n" +
			"windows\r\nline endings\nlast"
	case "code":
		pane.Title = "src/main.go"
		pane.Content = "1 | package main\n2 | func main() {\n3 | \tprintln(\"hello\")\n4 | }\n" +
			"5 | " + long + "\n6 | " + unicode + "\n7 | " + ansiStyled + "\n"
	case "diff":
		pane.Tool, pane.Title = "edit_file", "src/main.go"
		pane.Content = "--- a/src/main.go\n+++ b/src/main.go\n@@ -3,4 +3,5 @@\n context\n" +
			"-\told := 1\n+\tnew := 2\n+" + long + "\n+" + unicode + "\n+" + ansiStyled + "\n"
	default:
		pane.Tool, pane.Title, pane.Kind = "todo", "todo", "generic"
		pane.Content = ansiStyled + "\n" + long + "\n" + unicode + "\n\ttabbed\toutput\n"
	}
	return pane
}

var paneKinds = []string{"chat", "terminal", "code", "diff", "generic"}

var paneSizes = []struct{ width, height int }{
	{4, 3}, {5, 4}, {6, 5}, {7, 6}, {8, 6}, {13, 5}, {14, 4}, {18, 6},
	{19, 9}, {24, 10}, {37, 9}, {50, 20}, {81, 23}, {121, 33},
}

var paneScrolls = []struct{ vertical, horizontal int }{
	{0, 0}, {-1, 0}, {2, 5}, {1000, 1000},
}

// assertExactBlock fails unless the rendered block is exactly height rows of
// exactly width display cells, framed by the pane border characters.
func assertExactBlock(t *testing.T, rendered string, width, height int, context string) {
	t.Helper()
	rows := strings.Split(rendered, "\n")
	if len(rows) != height {
		t.Fatalf("%s: rendered %d rows, want %d: %q", context, len(rows), height, rendered)
	}
	for i, row := range rows {
		if got := ansi.StringWidth(row); got != width {
			t.Errorf("%s: row %d is %d cells, want %d: %q", context, i, got, width, row)
		}
	}
	if top, bottom := ansi.Cut(rows[0], 0, 1), ansi.Cut(rows[height-1], width-1, width); top != "╭" && top != "┏" {
		t.Errorf("%s: top-left border = %q", context, top)
	} else if bottom != "╯" && bottom != "┛" {
		t.Errorf("%s: bottom-right border = %q", context, bottom)
	}
}

func TestEveryPaneTypeFillsItsExactViewport(t *testing.T) {
	for _, kind := range paneKinds {
		for _, size := range paneSizes {
			for _, scroll := range paneScrolls {
				pane := paneFixture(kind)
				pane.Scroll, pane.ScrollX = scroll.vertical, scroll.horizontal
				rendered := renderPaneAt(pane, size.width, size.height, false, time.Unix(200, 0), 5*time.Minute)
				context := fmt.Sprintf("%s pane %dx%d", kind, size.width, size.height)
				if rendered == "" {
					t.Fatalf("%s: %dx%d rendered nothing", context, size.width, size.height)
				}
				assertExactBlock(t, rendered, size.width, size.height, context)
				focused := renderPaneAt(pane, size.width, size.height, true, time.Unix(200, 0), 5*time.Minute)
				assertExactBlock(t, focused, size.width, size.height, context+" (focused)")
			}
		}
	}
}

func TestPaneContentStaysInsideItsViewportWhenScrolled(t *testing.T) {
	pane := paneFixture("diff")
	pane.ScrollX = 3
	rows := strings.Split(renderPaneAt(pane, 40, 12, false, time.Unix(200, 0), 5*time.Minute), "\n")
	assertExactBlock(t, strings.Join(rows, "\n"), 40, 12, "scrolled diff")
	plain := ansi.Strip(strings.Join(rows, "\n"))
	if strings.Contains(plain, "\t") {
		t.Errorf("tab survived rendering and would expand in the terminal: %q", plain)
	}
	for _, line := range strings.Split(plain, "\n") {
		if strings.Contains(line, longLineMarker) {
			t.Errorf("unclipped long line leaked into the pane: %q", line)
		}
	}
}

const longLineMarker = "long-line-segment-long-line-segment-long-line-segment"

func TestViewKeepsEveryPaneInsideItsExactRectangle(t *testing.T) {
	model := New(nil)
	model.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	for _, pane := range []Pane{
		{ID: "term", Tool: "terminal", Kind: "terminal", Status: PaneCompleted, Content: paneFixture("terminal").Content},
		{ID: "code", Tool: "read_file", Kind: "code", Title: "src/main.go", Status: PaneCompleted, Content: paneFixture("code").Content},
		{ID: "diff", Tool: "edit_file", Kind: "diff", Title: "src/main.go", Status: PaneCompleted, Content: paneFixture("diff").Content},
		{ID: "gen", Tool: "todo", Kind: "generic", Status: PaneCompleted, Content: paneFixture("generic").Content},
	} {
		if _, queued := model.panes.Add(pane); queued {
			t.Fatalf("pane %s unexpectedly queued", pane.ID)
		}
	}
	model.focus = "diff"

	// Keep both renders on one deterministic clock tick. A real-time clock
	// can cross a second boundary between View and the reference render.
	fixedNow := time.Unix(1_700_000_000, 0)
	model.panes.Now = func() time.Time { return fixedNow }
	for id, pane := range model.panes.Panes {
		if id != ChatPaneID {
			pane.VisibleAt = fixedNow.Add(-time.Minute)
		}
	}
	screen := strings.Split(model.View(), "\n")
	leaves := model.panes.Tree.Leaves(model.panes.Width, model.panes.Height)
	if len(leaves) != 5 {
		t.Fatalf("leaves = %d, want chat plus four tool panes", len(leaves))
	}
	checked := 0
	for _, leaf := range leaves {
		if leaf.Rect.Width < 4 || leaf.Rect.Height < 3 {
			continue
		}
		pane := model.panes.Panes[leaf.ID]
		want := strings.Split(renderPaneAt(pane, leaf.Rect.Width, leaf.Rect.Height, leaf.ID == model.focus, model.panes.now(), model.panes.Timeout), "\n")
		for row := 0; row < leaf.Rect.Height; row++ {
			y := leaf.Rect.Y + row
			if y >= len(screen) {
				t.Fatalf("screen has %d rows, pane %s needs row %d", len(screen), leaf.ID, y)
			}
			got := ansi.Cut(screen[y], leaf.Rect.X, leaf.Rect.X+leaf.Rect.Width)
			if ansi.StringWidth(got) != leaf.Rect.Width || ansi.Strip(got) != ansi.Strip(want[row]) {
				t.Errorf("pane %s row %d at x=%d: screen %q, want %q", leaf.ID, row, leaf.Rect.X, got, want[row])
			}
		}
		checked++
	}
	if checked < 5 {
		t.Fatalf("checked %d panes, want every leaf to be renderable", checked)
	}
}
