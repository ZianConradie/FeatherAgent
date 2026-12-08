package tui

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/alecthomas/chroma/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestPaneRenderers(t *testing.T) {
	codeScrolled := renderCode("1 | package main\n2 | func main() {}", ".go", 24, 8, 0, 7)
	if !strings.Contains(codeScrolled, "1 │ ") || strings.Contains(codeScrolled, "package") {
		t.Fatalf("horizontal code scroll clipped line numbers or ignored offset: %q", codeScrolled)
	}
	markdown := renderPane(&Pane{Tool: "chat", Kind: "chat", Title: "Chat", Content: "# Heading\n\n**streamed** text"}, 50, 10, false)
	if !strings.Contains(markdown, "Heading") || !strings.Contains(markdown, "streamed") {
		t.Fatalf("Markdown renderer lost content: %q", markdown)
	}
	code := renderCode("1 | package main\n2 | func main() {}", ".go", 50, 8, 0, 0)
	if !strings.Contains(code, "package") || !strings.Contains(code, "1") {
		t.Fatalf("code renderer lost lines or line numbers: %q", code)
	}
	pane := &Pane{Tool: "custom", Kind: "generic", Content: "generic output", Status: PaneCompleted}
	if rendered := renderPane(pane, 50, 10, true); !strings.Contains(rendered, "generic output") || !strings.Contains(rendered, "COMPLETED") {
		t.Fatalf("generic renderer = %q", rendered)
	}
}

func TestPaneHeaderStatusTargetAndTimeout(t *testing.T) {
	now := time.Unix(100, 0)
	pane := &Pane{Tool: "read_file", Title: "src/long/path/components/component.go", Kind: "code", Status: PaneCompleted, Content: "package component", VisibleAt: now.Add(-time.Minute)}
	rendered := renderPaneAt(pane, 30, 10, false, now, 5*time.Minute)
	for _, want := range []string{"READ FILE", "COMPLETED", "…", "4:00 left"} {
		if !strings.Contains(rendered, want) {
			t.Errorf("pane render missing %q: %q", want, rendered)
		}
	}
	if strings.Contains(rendered, pane.Title) {
		t.Errorf("pane target was not truncated: %q", rendered)
	}
	pane.Status = PaneFailed
	if rendered := renderPaneAt(pane, 30, 10, false, now, 5*time.Minute); !strings.Contains(rendered, "FAILED") {
		t.Fatalf("failed status missing: %q", rendered)
	}
	pane.Status = PaneRunning
	if rendered := renderPaneAt(pane, 30, 10, false, now, 5*time.Minute); !strings.Contains(rendered, "RUNNING") || !strings.Contains(rendered, "4:00 left") {
		t.Fatalf("running status or remaining timeout missing: %q", rendered)
	}
}

func TestNarrowPaneKeepsToolIdentityAndTruncatesTarget(t *testing.T) {
	pane := &Pane{Tool: "terminal", Title: "terminal", Kind: "terminal", Command: "go test ./internal/tui/...", Status: PaneRunning}
	rendered := renderPaneAt(pane, 18, 6, false, time.Now(), DefaultTimeout)
	if !strings.Contains(rendered, "TERMINAL") {
		t.Fatalf("narrow pane lost tool identity: %q", rendered)
	}
	if strings.Contains(rendered, "go test ./internal/tui/...") {
		t.Fatalf("narrow target was not truncated: %q", rendered)
	}
	if renderPane(pane, 3, 8, false) != "" || renderPane(pane, 8, 2, false) != "" {
		t.Fatal("renderer did not reject dimensions too small for a pane")
	}
}

func TestDiffRendererNumbersHighlightsAndCounts(t *testing.T) {
	content := "--- a/main.go\n+++ b/main.go\n@@ -3,2 +3,3 @@\n package main\n-fmt.Println(\"old\")\n+fmt.Println(\"new\")\n+fmt.Println(\"extra\")\n"
	rendered := renderDiffForFile(content, ".go", 100, 20, 0, 0)
	plain := ansi.Strip(rendered)
	for _, want := range []string{"3", "4", "fmt.Println", "old", "new", "extra"} {
		if !strings.Contains(plain, want) {
			t.Errorf("diff lost %q: %q", want, plain)
		}
	}
	if added, removed := diffCounts(content); added != 2 || removed != 1 {
		t.Fatalf("diff counts = +%d/-%d, want +2/-1", added, removed)
	}
	if !strings.Contains(rendered, "\x1b[") {
		t.Fatal("diff renderer lost syntax or background ANSI styling")
	}
	footer := paneFooter(&Pane{Kind: "diff", Content: content}, time.Now(), 0, 40)
	if !strings.Contains(ansi.Strip(footer), "+2/-1") {
		t.Fatalf("diff count footer = %q", ansi.Strip(footer))
	}
}

func TestDiffRowsFillWidthAndScrollTextBehindStationaryGutters(t *testing.T) {
	content := "--- a/main.go\n+++ b/main.go\n@@ -12 +12 @@\n-fmt.Println(\"old-value-that-is-long\")\n+fmt.Println(\"new-value-that-is-long\")\n"
	const width = 36
	plain := ansi.Strip(renderDiffForFile(content, ".go", width, 20, 0, 0))
	shifted := ansi.Strip(renderDiffForFile(content, ".go", width, 20, 0, 5))
	plainRows := strings.Split(plain, "\n")
	shiftedRows := strings.Split(shifted, "\n")
	if len(plainRows) != len(shiftedRows) || len(plainRows) < 5 {
		t.Fatalf("diff row count changed on horizontal scroll: %d vs %d", len(plainRows), len(shiftedRows))
	}
	for _, rowIndex := range []int{3, 4} {
		if ansi.StringWidth(plainRows[rowIndex]) != width || ansi.StringWidth(shiftedRows[rowIndex]) != width {
			t.Errorf("diff row width = %d/%d, want %d: %q / %q", ansi.StringWidth(plainRows[rowIndex]), ansi.StringWidth(shiftedRows[rowIndex]), width, plainRows[rowIndex], shiftedRows[rowIndex])
		}
		if plainRows[rowIndex][:12] != shiftedRows[rowIndex][:12] {
			t.Errorf("line number gutter scrolled: %q vs %q", plainRows[rowIndex][:12], shiftedRows[rowIndex][:12])
		}
		if plainRows[rowIndex][12:13] != shiftedRows[rowIndex][12:13] {
			t.Errorf("diff marker scrolled: %q vs %q", plainRows[rowIndex][12:13], shiftedRows[rowIndex][12:13])
		}
		if plainRows[rowIndex][13:] == shiftedRows[rowIndex][13:] {
			t.Errorf("source text did not scroll: %q", plainRows[rowIndex])
		}
	}
}

func TestDiffRowsHaveOneConsistentBackgroundAndSyntaxForeground(t *testing.T) {
	content := "@@ -1 +1 @@\n-fmt.Println(\"old\")\n+fmt.Println(\"new\")\n"
	rendered := renderDiffForFile(content, ".go", 48, 10, 0, 0)
	rows := strings.Split(rendered, "\n")
	for i, wantBG := range map[int]string{1: "\x1b[48;2;64;36;43m", 2: "\x1b[48;2;23;58;43m"} {
		row := rows[i]
		if !strings.HasPrefix(row, wantBG) {
			t.Errorf("row %d missing full-width diff background: %q", i, row)
		}
		if ansi.StringWidth(row) != 48 {
			t.Errorf("styled row width = %d, want 48", ansi.StringWidth(row))
		}
		withoutBackground := strings.ReplaceAll(row, wantBG, "")
		if strings.Contains(withoutBackground, "\x1b[48;") {
			t.Errorf("syntax highlighting introduced conflicting background: %q", row)
		}
	}
	if !strings.Contains(rows[1], "\x1b[38;") || !strings.Contains(rows[2], "\x1b[38;") {
		t.Fatal("syntax foreground colors missing from diff rows")
	}
}

func TestFixedRowsClipANSIUnicodeWithoutWrapping(t *testing.T) {
	content := "before\n\x1b[31m界🙂abcdef\x1b[0m\nafter"
	first := renderPlainViewport(content, 5, 10, 0, 0)
	rows := strings.Split(first, "\n")
	if len(rows) != 3 {
		t.Fatalf("fixed-row renderer wrapped content into %d rows: %q", len(rows), first)
	}
	if got := ansi.StringWidth(rows[1]); got > 5 {
		t.Fatalf("clipped wide-character row width = %d, want at most 5: %q", got, rows[1])
	}
	shifted := strings.Split(ansi.Strip(renderPlainViewport(content, 5, 10, 0, 4)), "\n")
	if len(shifted) != 3 || !strings.Contains(shifted[1], "abcde") || ansi.StringWidth(shifted[1]) > 5 {
		t.Fatalf("horizontal clip mishandled ANSI text: %q", shifted)
	}
}

func TestDiffNarrowUnicodeAndANSIStayOneLogicalRow(t *testing.T) {
	content := "@@ -2 +2 @@\n-\x1b[31m界🙂old\x1b[0m\n+\x1b[32m界🙂new\x1b[0m"
	for _, width := range []int{1, 2, 8, 13, 20} {
		for _, offset := range []int{0, 1, 4} {
			rendered := renderDiffForFile(content, ".go", width, 20, 0, offset)
			rows := strings.Split(rendered, "\n")
			if len(rows) != 3 {
				t.Fatalf("width %d offset %d wrapped logical diff rows: %q", width, offset, rendered)
			}
			for _, row := range rows {
				if got := ansi.StringWidth(row); got > width {
					t.Errorf("width %d offset %d emitted %d cells: %q", width, offset, got, row)
				}
			}
		}
	}
	plain := ansi.Strip(renderDiffForFile(content, ".go", 20, 20, 0, 0))
	if !strings.Contains(plain, "+") || !strings.Contains(plain, "-") {
		t.Fatalf("diff markers disappeared: %q", plain)
	}
}

func TestDiffSyntaxUsesBrightAccessiblePalette(t *testing.T) {
	allowed := map[chroma.Colour]bool{
		chroma.MustParseColour("#D7DCE5"): true,
		chroma.MustParseColour("#5EEAD4"): true,
		chroma.MustParseColour("#F2CC60"): true,
		chroma.MustParseColour("#8BD5FF"): true,
		chroma.MustParseColour("#C0C8D2"): true,
	}
	for token := range chroma.StandardTypes {
		if token < chroma.Keyword {
			continue
		}
		color := accessibleSyntaxStyle.Get(token).Colour
		if !color.IsSet() || !allowed[color] {
			t.Errorf("token %s has unexpected or unset foreground %s", token, color)
		}
	}
	for token, want := range map[chroma.TokenType]string{
		chroma.Keyword: "#5EEAD4", chroma.NameFunction: "#F2CC60",
		chroma.NameClass: "#8BD5FF", chroma.LiteralString: "#F2CC60",
	} {
		if got := accessibleSyntaxStyle.Get(token).Colour; got != chroma.MustParseColour(want) {
			t.Errorf("token %s foreground = %s, want %s", token, got, want)
		}
	}
}

func TestSyntaxPaletteContrastsWithDiffBackgrounds(t *testing.T) {
	backgrounds := []chroma.Colour{chroma.MustParseColour("#173A2B"), chroma.MustParseColour("#40242B")}
	foregrounds := []chroma.Colour{
		chroma.MustParseColour("#D7DCE5"), chroma.MustParseColour("#5EEAD4"),
		chroma.MustParseColour("#F2CC60"), chroma.MustParseColour("#8BD5FF"),
		chroma.MustParseColour("#C0C8D2"),
	}
	for _, foreground := range foregrounds {
		for _, background := range backgrounds {
			if contrastRatio(foreground, background) < 4.5 {
				t.Errorf("foreground %s has insufficient contrast against %s", foreground, background)
			}
		}
	}
}

func contrastRatio(foreground, background chroma.Colour) float64 {
	luminance := func(color chroma.Colour) float64 {
		channel := func(value uint8) float64 {
			v := float64(value) / 255
			if v <= 0.04045 {
				return v / 12.92
			}
			return math.Pow((v+0.055)/1.055, 2.4)
		}
		return 0.2126*channel(color.Red()) + 0.7152*channel(color.Green()) + 0.0722*channel(color.Blue())
	}
	lighter, darker := luminance(foreground), luminance(background)
	if darker > lighter {
		lighter, darker = darker, lighter
	}
	return (lighter + 0.05) / (darker + 0.05)
}

func TestPaneScrollKeepsGuttersFixedAndClipsTerminalRows(t *testing.T) {
	terminal := &Pane{Tool: "terminal", Kind: "terminal", Content: "αβγδεζηθ\nsecond\nthird", Status: PaneCompleted}
	for _, offset := range []int{0, 2, 5} {
		rows := strings.Split(ansi.Strip(renderPlainViewport(terminal.Content, 5, 2, 0, offset)), "\n")
		if len(rows) != 2 {
			t.Fatalf("horizontal offset %d changed terminal row count: %q", offset, rows)
		}
		for _, row := range rows {
			if ansi.StringWidth(row) > 5 {
				t.Errorf("horizontal offset %d emitted over-width row: %q", offset, row)
			}
		}
	}
	code := renderCode("1 |     indentedCodeThatIsLong\n2 | next", ".go", 18, 2, 0, 5)
	plain := ansi.Strip(code)
	rows := strings.Split(plain, "\n")
	if len(rows) != 2 || !strings.HasPrefix(rows[0], "   1 │ ") || !strings.Contains(rows[0], "Code") {
		t.Fatalf("code horizontal scroll moved gutter or lost source: %q", plain)
	}
	vertical := renderPlainViewport("one\ntwo\nthree\nfour", 8, 2, 1, 0)
	if got := ansi.Strip(vertical); got != "two\nthree" {
		t.Fatalf("vertical scroll = %q, want two visible logical rows", got)
	}
}

func TestDiffScrollsVerticallyWithoutMovingHeaderOrFooter(t *testing.T) {
	content := "@@ -1 +1 @@\n-old\n+new\n context\n"
	first := renderDiffForFile(content, ".go", 24, 2, 0, 0)
	second := renderDiffForFile(content, ".go", 24, 2, 1, 0)
	if strings.Count(first, "\n") != 1 || strings.Count(second, "\n") != 1 || first == second {
		t.Fatalf("diff vertical viewport did not scroll in fixed rows: %q / %q", first, second)
	}
}

func TestNormalAndDiffRowsClipInDisplayCells(t *testing.T) {
	for _, content := range []string{"123456789", "界界界界", "\x1b[31mred-wide界\x1b[0m"} {
		for _, width := range []int{1, 2, 5, 8} {
			for _, offset := range []int{0, 1, 4} {
				for _, rendered := range []string{
					renderPlainViewport(content, width, 1, 0, offset),
					renderDiffForFile("+"+content, ".go", width, 1, 0, offset),
				} {
					if rows := strings.Split(rendered, "\n"); len(rows) != 1 || ansi.StringWidth(rows[0]) > width {
						t.Errorf("content %q width %d offset %d emitted invalid viewport row: %q", content, width, offset, rendered)
					}
				}
			}
		}
	}
}

func TestPaneFooterRemainsBottomAnchoredWhileBodyScrolls(t *testing.T) {
	now := time.Unix(500, 0)
	pane := &Pane{Tool: "terminal", Title: "cmd", Kind: "terminal", Content: "one\ntwo\nthree\nfour\nfive\nsix", Status: PaneCompleted, VisibleAt: now}
	first := ansi.Strip(renderPaneAt(pane, 30, 10, false, now, time.Minute))
	pane.Scroll = 2
	second := ansi.Strip(renderPaneAt(pane, 30, 10, false, now, time.Minute))
	firstLines, secondLines := strings.Split(strings.TrimRight(first, "\n"), "\n"), strings.Split(strings.TrimRight(second, "\n"), "\n")
	if len(firstLines) != len(secondLines) || len(firstLines) < 2 || firstLines[len(firstLines)-1] != secondLines[len(secondLines)-1] {
		t.Fatalf("footer moved during body scroll: %q / %q", first, second)
	}
	if strings.Contains(first, "one") == strings.Contains(second, "one") {
		t.Fatalf("body did not scroll independently: %q / %q", first, second)
	}
}

func TestCodeRowsKeepSourceLineNumbersAndLeaveMetadataUnnumbered(t *testing.T) {
	content := "path: main.go\nlines: 1-2\nfile_bytes: 42\ntruncated: false\n\n1 | package main\n2 | func main() {}\n"
	rows := codeRows(content, ".go", 60)
	if len(rows) < 7 {
		t.Fatalf("rows = %d, want the metadata header plus source lines", len(rows))
	}
	for i := 0; i < 4; i++ {
		if rows[i].chrome != "" {
			t.Fatalf("metadata row %d got a fabricated gutter: %q", i, ansi.Strip(rows[i].chrome))
		}
	}
	if !strings.Contains(ansi.Strip(rows[0].text), "path: main.go") {
		t.Fatalf("metadata text = %q", ansi.Strip(rows[0].text))
	}
	if gutter := ansi.Strip(rows[5].chrome); !strings.Contains(gutter, "1 │") {
		t.Fatalf("first source line gutter = %q, want real line 1", gutter)
	}
	if !strings.Contains(ansi.Strip(rows[5].text), "package main") {
		t.Fatalf("first source line text = %q", ansi.Strip(rows[5].text))
	}
	if gutter := ansi.Strip(rows[6].chrome); !strings.Contains(gutter, "2 │") {
		t.Fatalf("second source line gutter = %q, want real line 2", gutter)
	}
}

func TestRenderMarkdownWrapsAtPaneWidthWithoutDocumentMargin(t *testing.T) {
	content := "# Heading\n\n" + strings.Repeat("alpha beta gamma delta ", 12)
	narrow := renderMarkdown(content, 40)
	wide := renderMarkdown(content, 120)
	narrowLines := strings.Split(strings.TrimRight(narrow, "\n"), "\n")
	wideLines := strings.Split(strings.TrimRight(wide, "\n"), "\n")
	for i, line := range narrowLines {
		if width := ansi.StringWidth(line); width > 42 {
			t.Fatalf("narrow line %d width = %d, want wrapping near 40: %q", i, width, ansi.Strip(line))
		}
	}
	if len(narrowLines) <= len(wideLines) {
		t.Fatalf("narrow render (%d lines) did not wrap more than wide render (%d lines)", len(narrowLines), len(wideLines))
	}
	first := ""
	for _, line := range wideLines {
		if stripped := ansi.Strip(line); strings.TrimSpace(stripped) != "" {
			first = stripped
			break
		}
	}
	// The dark style's h1 prefix is a single space; the removed document margin
	// used to add two more to every line.
	if !strings.HasPrefix(first, " Heading") || strings.HasPrefix(first, "  ") {
		t.Fatalf("markdown document margin still indents the first line: %q", first)
	}
}

func TestDiffCountsIgnoreHeadersAndHunks(t *testing.T) {
	added, removed := diffCounts("--- a/a.go\n+++ b/a.go\n@@ -1 +1,2 @@\n-old\n+new\n+more\n")
	if added != 2 || removed != 1 {
		t.Fatalf("diff counts = +%d/-%d, want +2/-1", added, removed)
	}
}
