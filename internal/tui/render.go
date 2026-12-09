package tui

import (
	"bytes"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/formatters"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
	"github.com/charmbracelet/glamour"
	glamouransi "github.com/charmbracelet/glamour/ansi"
	glamourstyles "github.com/charmbracelet/glamour/styles"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var (
	linePrefix  = regexp.MustCompile(`^(\d+)\s+\|\s?(.*)$`)
	hunkHeader  = regexp.MustCompile(`^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@`)
	sgrSequence = regexp.MustCompile(`\x1b\[[0-9;]*m`)
)

func renderPane(p *Pane, width, height int, focused bool) string {
	return renderPaneAt(p, width, height, focused, time.Now(), 0)
}

func renderPaneAt(p *Pane, width, height int, focused bool, now time.Time, timeout time.Duration) string {
	if p == nil || width < 4 || height < 3 {
		return ""
	}
	// 1. The viewport decides the content dimensions; renderers only fill it.
	viewport := paneViewportFor(p, width, height, now, timeout)
	label := fitToolLabel(p.Tool, viewport.contentWidth)
	identity := toolStyle.Render(label)
	if p.Kind != "chat" {
		state := statusIndicator(p.Status)
		if viewport.contentWidth >= ansi.StringWidth(label)+2+ansi.StringWidth(state) {
			identity += "  " + state
		} else if viewport.contentWidth >= ansi.StringWidth(label)+2 {
			identity += " " + statusDot(p.Status)
		}
	}
	// 2/3. Header, target, scrolled body and footer are each clipped and
	// padded to the viewport so no renderer can exceed its allocation.
	rows := make([]string, 0, viewport.innerHeight)
	rows = append(rows, fitCells(headerStyle.Width(viewport.contentWidth).Render(identity), viewport.contentWidth))
	if viewport.showTarget {
		rows = append(rows, fitCells(dimStyle.Render(ansi.Truncate(viewport.target, viewport.contentWidth, "…")), viewport.contentWidth))
	}
	body := paneBodyAt(p, viewport.contentWidth, viewport.bodyHeight, p.Scroll, p.ScrollX)
	bodyLines := []string{}
	if body != "" {
		bodyLines = strings.Split(body, "\n")
	}
	// A selection is mapped through the un-scrolled body source so the
	// highlight follows horizontal scrolling and never covers padding.
	var sourceRows []bodyRow
	sourceScroll := 0
	if !p.Sel.empty() {
		sourceRows = paneBodySource(p, viewport.contentWidth)
		sourceScroll = resolveScroll(p.Scroll, len(sourceRows), viewport.bodyHeight)
	}
	for i := 0; i < viewport.bodyHeight; i++ {
		line := ""
		if i < len(bodyLines) {
			line = bodyLines[i]
		}
		if sourceRows != nil {
			if source := sourceScroll + i; source >= 0 && source < len(sourceRows) {
				line = applySelection(line, source, sourceRows[source], p.Sel, p.ScrollX)
			}
		}
		rows = append(rows, fitCells(line, viewport.contentWidth))
	}
	if viewport.showFooter {
		rows = append(rows, fitCells(viewport.footer, viewport.contentWidth))
	}
	// 4. The assembled block is forced to the exact viewport dimensions.
	rows = fitBlock(rows, viewport.contentWidth, viewport.innerHeight)
	// 5. Compose the fixed-size content, inset and borders around it.
	content := strings.Join(rows, "\n")
	if viewport.inset > 0 {
		content = paneContentStyle.Render(content)
	}
	style := borderStyle
	if focused {
		style = focusBorder
	}
	return renderBorder(strings.Split(content, "\n"), viewport.innerWidth, style)
}

// renderBorder frames an exact-size content block with the pane border style.
// The rows are already exactly innerWidth cells, so the result is always
// len(rows)+2 rows of innerWidth+2 cells; no sizing is delegated to the style.
func renderBorder(rows []string, innerWidth int, style lipgloss.Style) string {
	border := style.GetBorderStyle()
	edge := lipgloss.NewStyle().Foreground(style.GetBorderTopForeground())
	top := edge.Render(border.TopLeft + strings.Repeat(border.Top, innerWidth) + border.TopRight)
	bottom := edge.Render(border.BottomLeft + strings.Repeat(border.Bottom, innerWidth) + border.BottomRight)
	left, right := edge.Render(border.Left), edge.Render(border.Right)
	lines := make([]string, 0, len(rows)+2)
	lines = append(lines, top)
	for _, row := range rows {
		lines = append(lines, left+row+right)
	}
	lines = append(lines, bottom)
	return strings.Join(lines, "\n")
}

// tabWidth is the terminal tab stop interval used when normalising tabs.
const tabWidth = 8

var rowSanitizer = strings.NewReplacer("\r\n", " ", "\n", " ")

// expandTabs replaces tabs with spaces up to the next tab stop on every line,
// so display-width measurement matches what the terminal actually draws.
func expandTabs(content string) string {
	if !strings.Contains(content, "\t") {
		return content
	}
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		lines[i] = expandTabsInLine(line)
	}
	return strings.Join(lines, "\n")
}

func expandTabsInLine(line string) string {
	if !strings.Contains(line, "\t") {
		return line
	}
	var out strings.Builder
	out.Grow(len(line) + tabWidth)
	column := 0
	for _, r := range line {
		if r != '\t' {
			out.WriteRune(r)
			column += ansi.StringWidth(string(r))
			continue
		}
		spaces := tabWidth - column%tabWidth
		out.WriteString(strings.Repeat(" ", spaces))
		column += spaces
	}
	return out.String()
}

// fitCells clips or pads a single rendered row to exactly width display cells.
// Embedded newlines are flattened so a row can never become extra rows.
func fitCells(row string, width int) string {
	if width < 1 {
		return ""
	}
	if strings.Contains(row, "\n") {
		row = rowSanitizer.Replace(row)
	}
	row = expandTabsInLine(row)
	row = clipCells(row, 0, width)
	if pad := width - ansi.StringWidth(row); pad > 0 {
		row += strings.Repeat(" ", pad)
	}
	return row
}

// fitBlock forces a block to exactly height rows of exactly width cells.
func fitBlock(rows []string, width, height int) []string {
	if height < 0 {
		height = 0
	}
	fitted := make([]string, height)
	for i := 0; i < height; i++ {
		row := ""
		if i < len(rows) {
			row = rows[i]
		}
		fitted[i] = fitCells(row, width)
	}
	return fitted
}

type paneViewport struct {
	innerWidth, innerHeight int
	contentWidth            int
	inset                   int
	showTarget, showFooter  bool
	target, footer          string
	bodyHeight              int
}

func paneViewportFor(p *Pane, width, height int, now time.Time, timeout time.Duration) paneViewport {
	innerWidth, innerHeight := width-2, height-2
	inset := 1
	if innerWidth < 12 {
		inset = 0
	}
	contentWidth := max(1, innerWidth-2*inset)
	target := strings.TrimSpace(paneTarget(p))
	showTarget := target != "" && innerHeight >= 4
	footer := paneFooter(p, now, timeout, contentWidth)
	showFooter := footer != "" && innerHeight >= 4
	bodyHeight := max(0, innerHeight-1-boolInt(showTarget)-boolInt(showFooter))
	return paneViewport{innerWidth: innerWidth, innerHeight: innerHeight, contentWidth: contentWidth, inset: inset, showTarget: showTarget, showFooter: showFooter, target: target, footer: footer, bodyHeight: bodyHeight}
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func toolLabel(tool string) string {
	labels := map[string]string{
		"read_file": "READ FILE", "edit_file": "EDIT FILE", "write_file": "WRITE FILE",
		"ask_user": "ASK USER", "todo": "TODO", "web_search": "WEB SEARCH",
		"web_fetch": "WEB FETCH", "memory": "MEMORY", "skill": "SKILL",
	}
	if label, ok := labels[tool]; ok {
		return label
	}
	return strings.ToUpper(strings.ReplaceAll(tool, "_", " "))
}

func fitToolLabel(tool string, width int) string {
	label := toolLabel(tool)
	if ansi.StringWidth(label) <= width {
		return label
	}
	if width <= 1 {
		return ansi.Cut(label, 0, max(0, width))
	}
	return ansi.Truncate(label, width, "…")
}

func statusDot(status PaneStatus) string {
	switch status {
	case PaneFailed:
		return failedStyle.Render("●")
	case PaneCompleted:
		return completedStyle.Render("●")
	default:
		return runningStyle.Render("●")
	}
}

func statusIndicator(status PaneStatus) string {
	switch status {
	case PaneFailed:
		return failedStyle.Render("● FAILED")
	case PaneCompleted:
		return completedStyle.Render("● COMPLETED")
	default:
		return runningStyle.Render("● RUNNING")
	}
}

func paneTarget(p *Pane) string {
	if p.Kind == "chat" {
		return ""
	}
	if p.Command != "" {
		return "$ " + p.Command
	}
	if p.Title != "" && p.Title != p.Tool {
		return p.Title
	}
	if p.WorkDir != "" {
		return p.WorkDir
	}
	return p.Target
}

func paneFooter(p *Pane, now time.Time, timeout time.Duration, width int) string {
	var parts []string
	if p.WorkDir != "" && p.Command != "" {
		parts = append(parts, "cwd "+p.WorkDir)
	}
	if p.ExitCode != nil {
		parts = append(parts, fmt.Sprintf("exit %d", *p.ExitCode))
	}
	if p.Kind == "diff" {
		added, removed := diffCounts(p.Content)
		parts = append(parts, fmt.Sprintf("+%d/-%d", added, removed))
	}
	remainingText := ""
	if !p.Persistent && timeout > 0 && !p.VisibleAt.IsZero() {
		remaining := p.VisibleAt.Add(timeout).Sub(now)
		if remaining < 0 {
			remaining = 0
		}
		remainingText = formatRemaining(remaining) + " left"
	}
	if remainingText == "" && len(parts) == 0 {
		return ""
	}
	meta := strings.Join(parts, "  ")
	if remainingText != "" {
		if meta == "" || width <= ansi.StringWidth(remainingText) {
			meta = remainingText
		} else {
			meta = ansi.Truncate(meta, width-ansi.StringWidth(remainingText)-2, "…") + "  " + remainingText
		}
	}
	return dimStyle.Render(ansi.Truncate(meta, width, ""))
}

func formatRemaining(remaining time.Duration) string {
	seconds := int(remaining.Round(time.Second).Seconds())
	return fmt.Sprintf("%d:%02d", seconds/60, seconds%60)
}

func paneBody(p *Pane, width, height, offset int) string {
	return paneBodyAt(p, width, height, offset, p.ScrollX)
}

func paneBodyAt(p *Pane, width, height, offset, horizontalOffset int) string {
	content := expandTabs(p.Content)
	switch p.Kind {
	case "chat":
		return windowLines(strings.TrimRight(renderChatPane(p, width), "\n"), width, height, offset)
	case "markdown":
		return windowLines(strings.TrimRight(renderMarkdown(content, width), "\n"), width, height, offset)
	case "terminal":
		return renderPlainViewport(content, width, height, offset, horizontalOffset)
	case "code":
		return renderCode(content, filepath.Ext(p.Title), width, height, offset, horizontalOffset)
	case "diff":
		return renderDiffForFile(content, filepath.Ext(p.Title), width, height, offset, horizontalOffset)
	default:
		return renderPlainViewport(content, width, height, offset, horizontalOffset)
	}
}

func renderChatMessages(messages []ChatMessage, width int) string {
	var blocks []string
	for _, message := range messages {
		rendered := renderMarkdown(expandTabs(message.Content), width)
		if message.Role == "user" {
			label := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(paneMutedColor)).Render("You")
			bg := lipgloss.NewStyle().Width(width).Background(lipgloss.Color("#202A36"))
			rows := []string{label}
			for _, line := range strings.Split(strings.TrimRight(rendered, "\n"), "\n") {
				rows = append(rows, bg.Render(ansi.Strip(line)))
			}
			blocks = append(blocks, strings.Join(rows, "\n"))
		} else {
			blocks = append(blocks, strings.TrimRight(rendered, "\n"))
		}
	}
	return strings.Join(blocks, "\n")
}

func renderChatMarkdown(content string, width int) string {
	return renderChatMessages([]ChatMessage{{Role: "assistant", Content: content}}, width)
}

func chatBodyRows(p *Pane, width int) []bodyRow {
	var rows []bodyRow
	if len(p.Blocks) == 0 && p.Content != "" {
		lines := wrapDisplayLines(strings.TrimRight(renderChatMarkdown(p.Content, width), "\n"), width)
		for _, line := range lines {
			rows = append(rows, bodyRow{text: line, thoughtIndex: -1})
		}
		return rows
	}
	for i, b := range p.Blocks {
		if b.Kind == "message" {
			lines := wrapDisplayLines(strings.TrimRight(renderChatMessages([]ChatMessage{{Role: b.Role, Content: b.Content}}, width), "\n"), width)
			for _, line := range lines {
				rows = append(rows, bodyRow{text: line, thoughtIndex: -1})
			}
			continue
		}
		title := "Reasoning"
		if b.Finished {
			title = fmt.Sprintf("Thought for %.1fs", b.Duration.Seconds())
		}
		style := lipgloss.NewStyle().Foreground(lipgloss.Color("#888888"))
		rows = append(rows, bodyRow{text: style.Render(title), thoughtIndex: i})
		if b.Expanded {
			lines := wrapDisplayLines(strings.TrimRight(renderMarkdown(b.Content, width), "\n"), width)
			for _, line := range lines {
				rows = append(rows, bodyRow{text: style.Render(line), thoughtIndex: -1})
			}
		}
	}
	return rows
}

func renderChatPane(p *Pane, width int) string {
	rows := chatBodyRows(p, width)
	lines := make([]string, len(rows))
	for i, r := range rows {
		lines[i] = r.full()
	}
	return strings.Join(lines, "\n")
}

// paneBodySource builds the un-scrolled body of a pane as rows of stationary
// chrome plus full line content. It mirrors paneBodyAt exactly — same wrapping,
// same line order — so screen coordinates, rendered output and selection
// extraction all agree on one coordinate space.
func paneBodySource(p *Pane, width int) []bodyRow {
	content := expandTabs(p.Content)
	switch p.Kind {
	case "chat":
		return chatBodyRows(p, width)
	case "markdown":
		lines := wrapDisplayLines(strings.TrimRight(renderMarkdown(content, width), "\n"), width)
		rows := make([]bodyRow, len(lines))
		for i, line := range lines {
			rows[i] = bodyRow{text: line}
		}
		return rows
	case "code":
		return codeRows(content, filepath.Ext(p.Title), width)
	case "diff":
		return diffRows(content, filepath.Ext(p.Title), width)
	default:
		lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
		rows := make([]bodyRow, len(lines))
		for i, line := range lines {
			rows[i] = bodyRow{text: line}
		}
		return rows
	}
}

func renderPlainViewport(content string, width, height, offset, horizontalOffset int) string {
	return renderFixedRows(strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n"), width, height, offset, horizontalOffset)
}

func clipCells(content string, horizontalOffset, width int) string {
	if width < 1 {
		return ""
	}
	right := horizontalOffset + width
	clipped := ansi.Cut(content, horizontalOffset, right)
	for right > horizontalOffset && ansi.StringWidth(clipped) > width {
		right--
		clipped = ansi.Cut(content, horizontalOffset, right)
	}
	return clipped
}

func renderFixedRows(lines []string, width, height, offset, horizontalOffset int) string {
	if width < 1 || height < 1 {
		return ""
	}
	offset = resolveScroll(offset, len(lines), height)
	if offset >= len(lines) {
		return ""
	}
	end := min(len(lines), offset+height)
	visible := make([]string, 0, end-offset)
	for _, line := range lines[offset:end] {
		visible = append(visible, clipCells(line, horizontalOffset, width))
	}
	return strings.Join(visible, "\n")
}

// resolveScroll turns a scroll offset into the concrete first visible line.
// A negative offset means "follow the bottom", which is how the chat pane
// tracks new messages.
func resolveScroll(offset, lineCount, height int) int {
	if offset < 0 {
		return max(0, lineCount-height)
	}
	return offset
}

// codeGutterWidth is the fixed width of the line-number gutter in code panes.
func codeGutterWidth(width int) int { return min(7, max(0, width-1)) }

// diffGutterWidth is the fixed width of the line-number gutter in diff panes.
func diffGutterWidth(width int) int { return min(12, max(0, width-1)) }

// diffMarkerWidth is the fixed width of the +/- marker column in diff panes.
func diffMarkerWidth(width, gutterWidth int) int { return min(1, width-gutterWidth) }

// markdownStyleConfig is the standard dark style without the document margin:
// the margin is presentation padding, not content, and must never leak into a
// copied selection.
var markdownStyleConfig = func() glamouransi.StyleConfig {
	style := glamourstyles.DarkStyleConfig
	margin := uint(0)
	style.Document.Margin = &margin
	return style
}()

// renderMarkdown renders chat and markdown panes at the pane's own width.
// glamour's package-level helper hard-codes an 80-column wrap, which made wide
// panes wrap early and narrow panes wrap too late.
func renderMarkdown(content string, width int) string {
	if width < 1 {
		width = 1
	}
	renderer, err := glamour.NewTermRenderer(
		glamour.WithStyles(markdownStyleConfig),
		glamour.WithWordWrap(width),
	)
	if err != nil {
		return content
	}
	rendered, err := renderer.Render(content)
	if err != nil {
		return content
	}
	return rendered
}

// codeRows builds the body of a code pane: a stationary line-number gutter in
// front of the full, syntax highlighted source line. Tool output may carry a
// metadata header (path, byte counts, pagination) before the numbered source
// lines; metadata stays plain text and never gets a fabricated line number.
func codeRows(content, extension string, width int) []bodyRow {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	gutterWidth := codeGutterWidth(width)
	numbered := false
	for _, line := range lines {
		if linePrefix.MatchString(line) {
			numbered = true
			break
		}
	}
	rows := make([]bodyRow, len(lines))
	for i, line := range lines {
		if match := linePrefix.FindStringSubmatch(line); match != nil {
			number, err := strconv.Atoi(match[1])
			if err != nil {
				number = i + 1
			}
			gutter := ansi.Cut(dimStyle.Render(fmt.Sprintf("%4d │ ", number)), 0, gutterWidth)
			rows[i] = bodyRow{chrome: gutter, text: highlightSourceLine(match[2], extension)}
			continue
		}
		if numbered {
			// Metadata or a warning around an otherwise numbered read.
			rows[i] = bodyRow{text: dimStyle.Render(line)}
			continue
		}
		gutter := ansi.Cut(dimStyle.Render(fmt.Sprintf("%4d │ ", i+1)), 0, gutterWidth)
		rows[i] = bodyRow{chrome: gutter, text: highlightSourceLine(line, extension)}
	}
	return rows
}

func renderCode(content, extension string, width, height, offset, horizontalOffset int) string {
	rows := codeRows(content, extension, width)
	rendered := make([]string, len(rows))
	for i, row := range rows {
		rendered[i] = renderBodyRow(row, width, horizontalOffset)
	}
	return renderFixedRows(rendered, width, height, offset, 0)
}

var accessibleSyntaxStyle = makeAccessibleSyntaxStyle()

func makeAccessibleSyntaxStyle() *chroma.Style {
	neutral := chroma.MustParseColour("#D7DCE5")
	builder := chroma.NewStyleBuilder("feather-accessible")
	for token := range chroma.StandardTypes {
		builder.Add(token, neutral.String())
	}
	for token, color := range map[chroma.TokenType]string{
		chroma.Keyword: "#5EEAD4", chroma.KeywordType: "#5EEAD4", chroma.NameFunction: "#F2CC60",
		chroma.NameClass: "#8BD5FF", chroma.NameBuiltin: "#8BD5FF", chroma.LiteralString: "#F2CC60",
		chroma.LiteralNumber: "#8BD5FF", chroma.Comment: "#C0C8D2", chroma.Operator: "#D7DCE5",
		chroma.Punctuation: "#D7DCE5", chroma.Name: "#D7DCE5", chroma.Text: "#D7DCE5",
	} {
		builder.Add(token, color)
	}
	style, err := builder.Build()
	if err != nil {
		return styles.Fallback
	}
	return style
}

func highlightSourceLine(source, extension string) string {
	if strings.Contains(source, "\x1b[") {
		source = ansi.Strip(source)
	}
	lexer := lexers.Get(languageForExtension(extension))
	if lexer == nil {
		lexer = lexers.Fallback
	}
	iterator, err := chroma.Coalesce(lexer).Tokenise(nil, source)
	if err != nil {
		return source
	}
	formatter := formatters.Get("terminal256")
	if formatter == nil {
		return source
	}
	var highlighted bytes.Buffer
	if err := formatter.Format(&highlighted, accessibleSyntaxStyle, iterator); err != nil {
		return source
	}
	return strings.TrimSuffix(highlighted.String(), "\n")
}

func languageForExtension(ext string) string {
	switch strings.ToLower(ext) {
	case ".go":
		return "go"
	case ".py":
		return "python"
	case ".js", ".jsx", ".mjs":
		return "javascript"
	case ".ts", ".tsx":
		return "typescript"
	case ".rs":
		return "rust"
	case ".json":
		return "json"
	case ".yaml", ".yml":
		return "yaml"
	case ".sh", ".bash":
		return "bash"
	case ".html", ".xml":
		return "html"
	case ".css":
		return "css"
	case ".md":
		return "markdown"
	default:
		return "text"
	}
}

func renderDiff(content string, width, height, offset int) string {
	return renderDiffForFile(content, "", width, height, offset, 0)
}

// diffRows classifies diff content into body rows: a stationary line-number
// gutter and marker in front of the full source line, or a plain row for
// headers and file markers.
func diffRows(content, extension string, width int) []bodyRow {
	var rows []bodyRow
	oldLine, newLine := 0, 0
	for _, line := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		if match := hunkHeader.FindStringSubmatch(line); match != nil {
			oldLine, _ = strconv.Atoi(match[1])
			newLine, _ = strconv.Atoi(match[2])
			rows = append(rows, bodyRow{text: headStyle.Render(line)})
			continue
		}
		switch {
		case strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---") || strings.HasPrefix(line, "\\"):
			rows = append(rows, bodyRow{text: dimStyle.Render(line)})
		case strings.HasPrefix(line, "+"):
			rows = append(rows, diffSourceRow("", lineNumber(newLine), line[1:], "+", extension, width))
			newLine++
		case strings.HasPrefix(line, "-"):
			rows = append(rows, diffSourceRow(lineNumber(oldLine), "", line[1:], "-", extension, width))
			oldLine++
		default:
			if oldLine > 0 && newLine > 0 {
				rows = append(rows, diffSourceRow(lineNumber(oldLine), lineNumber(newLine), line, " ", extension, width))
				oldLine++
				newLine++
			} else {
				rows = append(rows, bodyRow{text: line})
			}
		}
	}
	return rows
}

// diffSourceRow builds one diff line: gutter and marker stay fixed while the
// source line behind them scrolls horizontally.
func diffSourceRow(oldNumber, newNumber, source, marker, extension string, width int) bodyRow {
	gutterWidth := diffGutterWidth(width)
	markerWidth := diffMarkerWidth(width, gutterWidth)
	gutter := ansi.Cut(lineNumberStyle.Render(fmt.Sprintf("%4s %4s │ ", oldNumber, newNumber)), 0, gutterWidth)
	markerText, background := "", ""
	switch marker {
	case "+":
		if markerWidth > 0 {
			markerText = addMarkerStyle.Render(marker)
		}
		background = "\x1b[48;2;23;58;43m"
	case "-":
		if markerWidth > 0 {
			markerText = delMarkerStyle.Render(marker)
		}
		background = "\x1b[48;2;64;36;43m"
	default:
		if markerWidth > 0 {
			markerText = marker
		}
	}
	return bodyRow{
		chrome:     gutter + markerText,
		text:       highlightSourceLine(source, extension),
		background: background,
		fill:       true,
	}
}

// renderBodyRow draws one body row at the given width: the stationary chrome
// first, then the content clipped to what is left of the row.
func renderBodyRow(row bodyRow, width, horizontalOffset int) string {
	out := row.chrome + clipCells(row.text, horizontalOffset, max(0, width-row.chromeWidth()))
	if row.fill {
		out += strings.Repeat(" ", max(0, width-ansi.StringWidth(out)))
	}
	if row.background == "" {
		return out
	}
	out = sgrSequence.ReplaceAllStringFunc(out, func(sequence string) string {
		if isResetSequence(sequence) {
			return sequence + row.background
		}
		return sequence
	})
	return row.background + out + "\x1b[0m"
}

func renderDiffForFile(content, extension string, width, height, offset, horizontalOffset int) string {
	if width < 1 || height < 1 {
		return ""
	}
	rows := diffRows(content, extension, width)
	rendered := make([]string, len(rows))
	for i, row := range rows {
		rendered[i] = renderBodyRow(row, width, horizontalOffset)
	}
	return renderFixedRows(rendered, width, height, offset, 0)
}

func lineNumber(n int) string {
	if n == 0 {
		return " "
	}
	return strconv.Itoa(n)
}

func diffCounts(content string) (added, removed int) {
	for _, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
			added++
		} else if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---") {
			removed++
		}
	}
	return added, removed
}

func windowLines(content string, width, height, offset int) string {
	if width < 1 || height < 1 {
		return ""
	}
	wrapped := wrapDisplayLines(content, width)
	offset = resolveScroll(offset, len(wrapped), height)
	if offset >= len(wrapped) {
		return ""
	}
	end := min(len(wrapped), offset+height)
	return strings.Join(wrapped[offset:end], "\n")
}

// wrapDisplayLines soft-wraps every line of content to width display cells,
// flattening embedded newlines. Both the chat renderer and the selection
// source use it so their line indexes always match.
func wrapDisplayLines(content string, width int) []string {
	var wrapped []string
	for _, line := range strings.Split(content, "\n") {
		wrapped = append(wrapped, strings.Split(ansi.Wrap(line, width, " \t"), "\n")...)
	}
	return wrapped
}
