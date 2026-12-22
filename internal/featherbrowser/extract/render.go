package extract

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"strconv"
	"strings"
)

// RenderInput is the final stage input passed to a Renderer.
type RenderInput struct {
	Document   *Document
	Blocks     []Block
	Sections   []Section
	Omissions  []Omission
	Page       int
	TotalPages int
}

// Renderer converts optimized blocks into one output format.
type Renderer interface {
	Format() string
	Render(ctx context.Context, input RenderInput) (string, error)
}

// DefaultRenderers returns the built-in output renderers.
func DefaultRenderers() map[string]Renderer {
	return map[string]Renderer{
		FormatMarkdown: MarkdownRenderer{},
		FormatPlain:    PlainRenderer{},
		FormatHTML:     HTMLRenderer{},
		FormatJSON:     JSONRenderer{},
	}
}

// MarkdownRenderer renders blocks as Markdown.
type MarkdownRenderer struct{}

func (MarkdownRenderer) Format() string { return FormatMarkdown }

func (MarkdownRenderer) Render(ctx context.Context, input RenderInput) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return renderBlocksMarkdown(input.Blocks), nil
}

// PlainRenderer renders blocks as plain text without Markdown markup.
type PlainRenderer struct{}

func (PlainRenderer) Format() string { return FormatPlain }

func (PlainRenderer) Render(ctx context.Context, input RenderInput) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	parts := make([]string, 0, len(input.Blocks))
	for _, block := range input.Blocks {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if rendered := renderBlockPlain(block); rendered != "" {
			parts = append(parts, rendered)
		}
	}
	return strings.Join(parts, "\n\n"), nil
}

// HTMLRenderer renders blocks as a clean semantic HTML article fragment.
type HTMLRenderer struct{}

func (HTMLRenderer) Format() string { return FormatHTML }

func (HTMLRenderer) Render(ctx context.Context, input RenderInput) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var b strings.Builder
	doc := input.Document
	id := ""
	revision := ""
	if doc != nil {
		id = doc.ID
		revision = doc.Revision
	}
	b.WriteString("<article")
	if id != "" {
		b.WriteString(` data-document-id="`)
		b.WriteString(html.EscapeString(id))
		b.WriteString(`"`)
	}
	if revision != "" {
		b.WriteString(` data-revision="`)
		b.WriteString(html.EscapeString(revision))
		b.WriteString(`"`)
	}
	b.WriteString(">\n")
	for _, block := range input.Blocks {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		rendered, err := renderBlockHTML(block)
		if err != nil {
			return "", err
		}
		if rendered != "" {
			b.WriteString(rendered)
			b.WriteByte('\n')
		}
	}
	b.WriteString("</article>")
	return b.String(), nil
}

// JSONRenderer renders a compact JSON document whose "content" field holds
// the Markdown rendering of the extracted blocks.
type JSONRenderer struct{}

func (JSONRenderer) Format() string { return FormatJSON }

type jsonRenderedDocument struct {
	DocumentID   string `json:"document_id,omitempty"`
	Revision     string `json:"revision,omitempty"`
	URL          string `json:"url,omitempty"`
	Title        string `json:"title,omitempty"`
	Author       string `json:"author,omitempty"`
	PublishedAt  string `json:"published_at,omitempty"`
	SourceFormat string `json:"source_format,omitempty"`
	Content      string `json:"content"`
	Omitted      bool   `json:"omitted,omitempty"`
}

func (JSONRenderer) Render(ctx context.Context, input RenderInput) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	document := input.Document
	if document == nil {
		document = &Document{}
	}
	omitted := false
	for _, block := range input.Blocks {
		if block.Type == BlockOmission {
			omitted = true
			break
		}
	}
	payload := jsonRenderedDocument{
		DocumentID:   document.ID,
		Revision:     document.Revision,
		URL:          firstNonEmpty(document.URL, document.SourceURL),
		Title:        document.Title,
		Author:       document.Author,
		PublishedAt:  document.PublishedAt,
		SourceFormat: document.SourceFormat,
		Content:      renderBlocksMarkdown(input.Blocks),
		Omitted:      omitted,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("serialize extraction JSON: %w", err)
	}
	return string(data), nil
}

func renderBlocksMarkdown(blocks []Block) string {
	parts := make([]string, 0, len(blocks))
	for _, block := range blocks {
		if rendered := renderBlockMarkdown(block); rendered != "" {
			parts = append(parts, rendered)
		}
	}
	return strings.Join(parts, "\n\n")
}

func renderBlockMarkdown(block Block) string {
	switch block.Type {
	case BlockHeading:
		level := clampLevel(block.Level)
		if strings.TrimSpace(block.Text) == "" {
			return ""
		}
		return strings.Repeat("#", level) + " " + block.Text
	case BlockParagraph:
		return block.Text
	case BlockList:
		return renderListMarkdown(block.Items, block.Ordered, 0)
	case BlockTable:
		return renderTableMarkdown(block.Rows, block.Header)
	case BlockCode:
		code := strings.TrimRight(block.Text, "\n")
		if code == "" {
			return ""
		}
		fence := strings.Repeat("`", maxInt(3, longestBacktickRun(code)+1))
		language := strings.TrimSpace(block.Language)
		var b strings.Builder
		b.WriteString(fence)
		b.WriteString(language)
		b.WriteByte('\n')
		b.WriteString(code)
		b.WriteByte('\n')
		b.WriteString(fence)
		return b.String()
	case BlockQuote:
		text := strings.TrimSpace(block.Text)
		if text == "" {
			return ""
		}
		lines := strings.Split(text, "\n")
		for i, line := range lines {
			lines[i] = "> " + line
		}
		return strings.Join(lines, "\n")
	case BlockImage:
		return renderImageMarkdown(block)
	case BlockOmission:
		return strings.TrimSpace(block.Text)
	default:
		if strings.TrimSpace(block.Text) != "" {
			return block.Text
		}
		return ""
	}
}

func renderListMarkdown(items []ListItem, ordered bool, depth int) string {
	if len(items) == 0 {
		return ""
	}
	indent := strings.Repeat("  ", depth)
	var lines []string
	for index, item := range items {
		marker := "- "
		if ordered {
			marker = strconv.Itoa(index+1) + ". "
		}
		text := strings.TrimSpace(item.Text)
		text = strings.ReplaceAll(text, "\n", " ")
		lines = append(lines, indent+marker+text)
		if len(item.Children) > 0 {
			if nested := renderListMarkdown(item.Children, ordered, depth+1); nested != "" {
				lines = append(lines, nested)
			}
		}
	}
	return strings.Join(lines, "\n")
}

func renderTableMarkdown(rows [][]string, header bool) string {
	if len(rows) == 0 {
		return ""
	}
	columns := 0
	for _, row := range rows {
		if len(row) > columns {
			columns = len(row)
		}
	}
	if columns == 0 {
		return ""
	}
	normalizeRow := func(row []string) []string {
		normalized := make([]string, columns)
		for i := 0; i < columns; i++ {
			value := ""
			if i < len(row) {
				value = row[i]
			}
			value = strings.ReplaceAll(value, "\n", " ")
			value = strings.ReplaceAll(value, "|", `\|`)
			normalized[i] = strings.TrimSpace(value)
		}
		return normalized
	}
	var lines []string
	first := normalizeRow(rows[0])
	lines = append(lines, "| "+strings.Join(first, " | ")+" |")
	if header || len(rows) > 1 {
		separators := make([]string, columns)
		for i := range separators {
			separators[i] = "---"
		}
		lines = append(lines, "| "+strings.Join(separators, " | ")+" |")
	}
	for _, row := range rows[1:] {
		lines = append(lines, "| "+strings.Join(normalizeRow(row), " | ")+" |")
	}
	return strings.Join(lines, "\n")
}

func renderImageMarkdown(block Block) string {
	alt := strings.TrimSpace(block.Alt)
	title := strings.TrimSpace(block.Title)
	url := strings.TrimSpace(block.URL)
	if url == "" {
		label := alt
		if label == "" {
			label = title
		}
		if label == "" {
			label = "image"
		}
		if title != "" && title != label {
			return "[Image: " + label + " (" + title + ")]"
		}
		return "[Image: " + label + "]"
	}
	if alt == "" {
		alt = title
	}
	markdown := "![" + escapeMarkdownBracket(alt) + "](" + markdownDestination(url)
	if title != "" {
		markdown += ` "` + strings.ReplaceAll(title, `"`, `\"`) + `"`
	}
	markdown += ")"
	return markdown
}

func escapeMarkdownBracket(value string) string {
	value = strings.ReplaceAll(value, "[", `\[`)
	value = strings.ReplaceAll(value, "]", `\]`)
	return value
}

func renderBlockPlain(block Block) string {
	switch block.Type {
	case BlockHeading:
		return strings.TrimSpace(plainInline(block.Text))
	case BlockParagraph:
		return strings.TrimSpace(plainInline(block.Text))
	case BlockList:
		return renderListPlain(block.Items, block.Ordered, 0)
	case BlockTable:
		return renderTablePlain(block.Rows)
	case BlockCode:
		return strings.TrimRight(block.Text, "\n")
	case BlockQuote:
		return strings.TrimSpace(plainInline(block.Text))
	case BlockImage:
		label := strings.TrimSpace(block.Alt)
		if label == "" {
			label = strings.TrimSpace(block.Title)
		}
		if label == "" {
			label = "image"
		}
		if strings.TrimSpace(block.URL) != "" {
			return "[Image: " + label + " (" + strings.TrimSpace(block.URL) + ")]"
		}
		if block.Title != "" && block.Title != label {
			return "[Image: " + label + " (" + strings.TrimSpace(block.Title) + ")]"
		}
		return "[Image: " + label + "]"
	case BlockOmission:
		return strings.TrimSpace(block.Text)
	default:
		return strings.TrimSpace(plainInline(block.Text))
	}
}

func renderListPlain(items []ListItem, ordered bool, depth int) string {
	if len(items) == 0 {
		return ""
	}
	indent := strings.Repeat("  ", depth)
	var lines []string
	for index, item := range items {
		marker := "- "
		if ordered {
			marker = strconv.Itoa(index+1) + ". "
		}
		lines = append(lines, indent+marker+strings.TrimSpace(plainInline(item.Text)))
		if len(item.Children) > 0 {
			if nested := renderListPlain(item.Children, ordered, depth+1); nested != "" {
				lines = append(lines, nested)
			}
		}
	}
	return strings.Join(lines, "\n")
}

func renderTablePlain(rows [][]string) string {
	var lines []string
	for _, row := range rows {
		cells := make([]string, len(row))
		for i, cell := range row {
			cells[i] = strings.Join(strings.Fields(plainInline(cell)), " ")
		}
		lines = append(lines, strings.Join(cells, " | "))
	}
	return strings.Join(lines, "\n")
}

func renderBlockHTML(block Block) (string, error) {
	switch block.Type {
	case BlockHeading:
		level := clampLevel(block.Level)
		inner := inlineMarkdownToHTML(block.Text)
		if inner == "" {
			return "", nil
		}
		return fmt.Sprintf("<h%d>%s</h%d>", level, inner, level), nil
	case BlockParagraph:
		inner := inlineMarkdownToHTML(block.Text)
		if inner == "" {
			return "", nil
		}
		return "<p>" + inner + "</p>", nil
	case BlockList:
		return renderListHTML(block.Items, block.Ordered, 0), nil
	case BlockTable:
		return renderTableHTML(block.Rows, block.Header), nil
	case BlockCode:
		code := strings.TrimRight(block.Text, "\n")
		if code == "" {
			return "", nil
		}
		class := ""
		if language := strings.TrimSpace(block.Language); language != "" {
			class = ` class="language-` + html.EscapeString(language) + `"`
		}
		return "<pre><code" + class + ">" + html.EscapeString(code) + "</code></pre>", nil
	case BlockQuote:
		text := strings.TrimSpace(block.Text)
		if text == "" {
			return "", nil
		}
		lines := strings.Split(text, "\n")
		var parts []string
		for _, line := range lines {
			if rendered := inlineMarkdownToHTML(line); rendered != "" {
				parts = append(parts, rendered)
			}
		}
		return "<blockquote><p>" + strings.Join(parts, "<br>") + "</p></blockquote>", nil
	case BlockImage:
		alt := strings.TrimSpace(block.Alt)
		title := strings.TrimSpace(block.Title)
		url := strings.TrimSpace(block.URL)
		if url == "" {
			label := firstNonEmpty(alt, title, "image")
			return `<figure class="image-description">[Image: ` + html.EscapeString(label) + `]</figure>`, nil
		}
		tag := `<img src="` + html.EscapeString(url) + `" alt="` + html.EscapeString(alt) + `"`
		if title != "" {
			tag += ` title="` + html.EscapeString(title) + `"`
		}
		tag += ">"
		caption := title
		if caption == "" {
			caption = alt
		}
		if caption != "" {
			return "<figure>" + tag + "<figcaption>" + html.EscapeString(caption) + "</figcaption></figure>", nil
		}
		return "<figure>" + tag + "</figure>", nil
	case BlockOmission:
		text := strings.TrimSpace(block.Text)
		if text == "" {
			return "", nil
		}
		return `<div class="omission">` + html.EscapeString(text) + `</div>`, nil
	default:
		inner := inlineMarkdownToHTML(block.Text)
		if inner == "" {
			return "", nil
		}
		return "<p>" + inner + "</p>", nil
	}
}

func renderListHTML(items []ListItem, ordered bool, depth int) string {
	if len(items) == 0 {
		return ""
	}
	tag := "ul"
	if ordered {
		tag = "ol"
	}
	var b strings.Builder
	b.WriteString("<" + tag + ">")
	for _, item := range items {
		b.WriteString("<li>")
		b.WriteString(inlineMarkdownToHTML(item.Text))
		if len(item.Children) > 0 {
			b.WriteString(renderListHTML(item.Children, ordered, depth+1))
		}
		b.WriteString("</li>")
	}
	b.WriteString("</" + tag + ">")
	return b.String()
}

func renderTableHTML(rows [][]string, header bool) string {
	if len(rows) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<table>")
	start := 0
	if header && len(rows) > 0 {
		b.WriteString("<thead><tr>")
		for _, cell := range rows[0] {
			b.WriteString("<th>" + inlineMarkdownToHTML(cell) + "</th>")
		}
		b.WriteString("</tr></thead>")
		start = 1
	}
	if start < len(rows) {
		b.WriteString("<tbody>")
		for _, row := range rows[start:] {
			b.WriteString("<tr>")
			for _, cell := range row {
				b.WriteString("<td>" + inlineMarkdownToHTML(cell) + "</td>")
			}
			b.WriteString("</tr>")
		}
		b.WriteString("</tbody>")
	}
	b.WriteString("</table>")
	return b.String()
}

// inlineMarkdownToHTML converts FeatherBrowser's small inline Markdown subset
// (links, images, emphasis, code spans) into escaped HTML. Unknown constructs
// are escaped as literal text.
func inlineMarkdownToHTML(value string) string {
	var b strings.Builder
	for i := 0; i < len(value); {
		switch {
		case value[i] == '`':
			j := i
			for j < len(value) && value[j] == '`' {
				j++
			}
			fence := value[i:j]
			if end := strings.Index(value[j:], fence); end >= 0 {
				b.WriteString("<code>")
				b.WriteString(html.EscapeString(value[j : j+end]))
				b.WriteString("</code>")
				i = j + end + len(fence)
				continue
			}
		case strings.HasPrefix(value[i:], "!["):
			if alt, dest, next, ok := parseMarkdownLinkAt(value, i+1); ok {
				if safeDest, safe := safeHTMLURL(dest); safe {
					tag := `<img src="` + html.EscapeString(safeDest) + `" alt="` + html.EscapeString(alt) + `">`
					b.WriteString(tag)
				} else {
					b.WriteString(html.EscapeString(alt))
				}
				i = next
				continue
			}
		case value[i] == '[':
			if label, dest, next, ok := parseMarkdownLinkAt(value, i); ok {
				if safeDest, safe := safeHTMLURL(dest); safe {
					b.WriteString(`<a href="` + html.EscapeString(safeDest) + `">` + inlineMarkdownToHTML(label) + `</a>`)
				} else {
					b.WriteString(inlineMarkdownToHTML(label))
				}
				i = next
				continue
			}
		case i+1 < len(value) && ((value[i] == '*' && value[i+1] == '*') || (value[i] == '_' && value[i+1] == '_') || (value[i] == '~' && value[i+1] == '~')):
			marker := value[i : i+2]
			if end := strings.Index(value[i+2:], marker); end >= 0 {
				tag := "strong"
				if marker == "~~" {
					tag = "del"
				}
				b.WriteString("<" + tag + ">" + inlineMarkdownToHTML(value[i+2:i+2+end]) + "</" + tag + ">")
				i = i + 2 + end + 2
				continue
			}
		case value[i] == '*' || value[i] == '_':
			marker := value[i : i+1]
			if end := strings.Index(value[i+1:], marker); end > 0 {
				b.WriteString("<em>" + inlineMarkdownToHTML(value[i+1:i+1+end]) + "</em>")
				i = i + 1 + end + 1
				continue
			}
		}
		// Emit one rune, escaped.
		_, size := decodeRune(value[i:])
		b.WriteString(html.EscapeString(value[i : i+size]))
		i += size
	}
	return b.String()
}

// safeHTMLURL accepts relative destinations and explicit web/mail schemes only.
// Script, data and other executable/opaque schemes are rejected rather than
// emitted into rendered HTML.
func safeHTMLURL(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return "", false
		}
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", false
	}
	switch strings.ToLower(parsed.Scheme) {
	case "":
		return trimmed, true
	case "http", "https", "mailto":
		return trimmed, true
	default:
		return "", false
	}
}

func longestBacktickRun(value string) int {
	longest := 0
	current := 0
	for _, r := range value {
		if r == '`' {
			current++
			if current > longest {
				longest = current
			}
		} else {
			current = 0
		}
	}
	return longest
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
