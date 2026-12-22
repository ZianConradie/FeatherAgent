package extract

import (
	"context"
	"fmt"
	"strings"
)

// TextParser extracts plain-text documents into paragraphs.
type TextParser struct{}

func (TextParser) Formats() []string { return []string{InputText} }

func (TextParser) Parse(ctx context.Context, input ParseInput) (*Parsed, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	text, err := decodeSourceText(input.Body, input.MediaType)
	if err != nil {
		return nil, err
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = strings.TrimPrefix(text, "\uFEFF")
	text = strings.ReplaceAll(text, "\x00", "")
	blocks := splitPlainParagraphs(text)
	title := ""
	if len(blocks) > 0 {
		first := strings.TrimSpace(blocks[0].Text)
		if runeLen(first) <= 120 && first != "" && !strings.ContainsAny(first, "。！？.!?") {
			title = first
		}
	}
	if title == "" {
		title = titleFromURL(input.FinalURL, input.SourceURL, "Document")
	}
	return &Parsed{
		Format:       InputText,
		Blocks:       blocks,
		Title:        title,
		OriginalSize: len(input.Body),
	}, nil
}

func splitPlainParagraphs(text string) []Block {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	var blocks []Block
	var current []string
	flush := func() {
		if len(current) == 0 {
			return
		}
		paragraph := strings.TrimSpace(strings.Join(current, "\n"))
		if paragraph != "" {
			blocks = append(blocks, Block{Type: BlockParagraph, Text: paragraph})
		}
		current = nil
	}
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		current = append(current, strings.TrimRight(line, " \t"))
	}
	flush()
	return blocks
}

func titleFromURL(finalURL, sourceURL, fallback string) string {
	candidate := finalURL
	if candidate == "" {
		candidate = sourceURL
	}
	path := urlPath(candidate)
	path = strings.TrimSuffix(path, "/")
	if idx := strings.LastIndex(path, "/"); idx >= 0 {
		path = path[idx+1:]
	}
	if dot := strings.LastIndex(path, "."); dot > 0 {
		path = path[:dot]
	}
	if path == "" {
		return fallback
	}
	return path
}

// MarkdownParser extracts Markdown source into normalized blocks.
type MarkdownParser struct{}

func (MarkdownParser) Formats() []string { return []string{InputMarkdown} }

func (MarkdownParser) Parse(ctx context.Context, input ParseInput) (*Parsed, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	text, err := decodeSourceText(input.Body, input.MediaType)
	if err != nil {
		return nil, err
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = strings.TrimPrefix(text, "\uFEFF")
	metadata, body := splitMarkdownFrontMatter(text)
	blocks, warnings := parseMarkdownBlocks(body)
	title := metadata["title"]
	if title == "" {
		for _, block := range blocks {
			if block.Type == BlockHeading && block.Level == 1 {
				title = plainInline(block.Text)
				break
			}
		}
	}
	return &Parsed{
		Format:       InputMarkdown,
		Blocks:       blocks,
		Title:        title,
		Author:       metadata["author"],
		PublishedAt:  firstNonEmpty(metadata["date"], metadata["published"]),
		Metadata:     metadata,
		Warnings:     warnings,
		OriginalSize: len(input.Body),
	}, nil
}

func splitMarkdownFrontMatter(text string) (map[string]string, string) {
	metadata := map[string]string{}
	if !strings.HasPrefix(text, "---\n") && text != "---" {
		return metadata, text
	}
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return metadata, text
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			end = i
			break
		}
	}
	if end < 0 {
		return metadata, text
	}
	for _, line := range lines[1:end] {
		if idx := strings.IndexByte(line, ':'); idx > 0 {
			key := strings.ToLower(strings.TrimSpace(line[:idx]))
			value := strings.Trim(strings.TrimSpace(line[idx+1:]), `"'`)
			if key != "" && value != "" {
				metadata[key] = value
			}
		}
	}
	return metadata, strings.Join(lines[end+1:], "\n")
}

func parseMarkdownBlocks(text string) ([]Block, []string) {
	lines := strings.Split(text, "\n")
	var blocks []Block
	var warnings []string
	i := 0
	for i < len(lines) {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			i++
			continue
		}
		if fenceChar, fenceLen, language, ok := markdownFence(line); ok {
			i++
			var codeLines []string
			closed := false
			for i < len(lines) {
				if closeChar, closeLen, _, closeOK := markdownFence(lines[i]); closeOK && closeChar == fenceChar && closeLen >= fenceLen && strings.TrimSpace(strings.TrimLeft(lines[i], " \t")) == strings.Repeat(string(fenceChar), closeLen) {
					closed = true
					i++
					break
				}
				codeLines = append(codeLines, lines[i])
				i++
			}
			if !closed {
				warnings = append(warnings, "unclosed fenced code block")
			}
			code := strings.Join(codeLines, "\n")
			if strings.TrimSpace(code) != "" {
				blocks = append(blocks, Block{Type: BlockCode, Language: language, Text: code})
			}
			continue
		}
		if level, heading, ok := markdownATXHeading(line); ok {
			if heading != "" {
				blocks = append(blocks, Block{Type: BlockHeading, Level: level, Text: heading})
			}
			i++
			continue
		}
		if i+1 < len(lines) && trimmed != "" && !startsMarkdownBlock(lines, i) {
			if level, ok := markdownSetextUnderline(lines[i+1]); ok {
				heading := strings.TrimSpace(line)
				if heading != "" {
					blocks = append(blocks, Block{Type: BlockHeading, Level: level, Text: heading})
				}
				i += 2
				continue
			}
		}
		if isHorizontalRule(line) {
			i++
			continue
		}
		if strings.HasPrefix(strings.TrimLeft(line, " \t"), ">") {
			var quoteLines []string
			quoteStart := i
			for i < len(lines) {
				current := lines[i]
				if strings.HasPrefix(strings.TrimLeft(current, " \t"), ">") {
					stripped := strings.TrimLeft(current, " \t")
					stripped = strings.TrimPrefix(stripped, ">")
					stripped = strings.TrimPrefix(stripped, " ")
					quoteLines = append(quoteLines, stripped)
					i++
					continue
				}
				if strings.TrimSpace(current) != "" && i > quoteStart && !startsMarkdownBlock(lines, i) {
					quoteLines = append(quoteLines, current)
					i++
					continue
				}
				break
			}
			quote := strings.TrimSpace(strings.Join(quoteLines, "\n"))
			if quote != "" {
				blocks = append(blocks, Block{Type: BlockQuote, Text: quote})
			}
			continue
		}
		if i+1 < len(lines) && strings.Contains(line, "|") && isMarkdownTableSeparator(lines[i+1]) {
			header := splitMarkdownTableRow(line)
			i += 2
			var rows [][]string
			if len(header) > 0 {
				rows = append(rows, header)
			}
			for i < len(lines) {
				if strings.TrimSpace(lines[i]) == "" || !strings.Contains(lines[i], "|") {
					break
				}
				rows = append(rows, splitMarkdownTableRow(lines[i]))
				i++
			}
			if len(rows) > 0 {
				blocks = append(blocks, Block{Type: BlockTable, Rows: rows, Header: true})
			}
			continue
		}
		if _, _, _, ok := markdownListMarker(line); ok {
			list, next := parseMarkdownList(lines, i)
			if len(list.Items) > 0 {
				blocks = append(blocks, list)
			}
			i = next
			continue
		}
		// Paragraph: collect lines until a blank line or a block starter.
		var paragraphLines []string
		for i < len(lines) {
			if strings.TrimSpace(lines[i]) == "" {
				break
			}
			if len(paragraphLines) > 0 && startsMarkdownBlock(lines, i) {
				break
			}
			paragraphLines = append(paragraphLines, strings.TrimRight(lines[i], " \t"))
			i++
		}
		paragraph := strings.TrimSpace(strings.Join(paragraphLines, "\n"))
		if paragraph != "" {
			blocks = append(blocks, Block{Type: BlockParagraph, Text: paragraph})
		}
	}
	return blocks, warnings
}

func markdownFence(line string) (byte, int, string, bool) {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 {
		return 0, 0, "", false
	}
	if len(trimmed) < 3 || (trimmed[0] != '`' && trimmed[0] != '~') {
		return 0, 0, "", false
	}
	ch := trimmed[0]
	count := 0
	for count < len(trimmed) && trimmed[count] == ch {
		count++
	}
	if count < 3 {
		return 0, 0, "", false
	}
	rest := strings.TrimSpace(trimmed[count:])
	language := ""
	if rest != "" {
		fields := strings.Fields(rest)
		if len(fields) > 0 {
			language = strings.ToLower(fields[0])
		}
	}
	return ch, count, language, true
}

func markdownATXHeading(line string) (int, string, bool) {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 {
		return 0, "", false
	}
	if !strings.HasPrefix(trimmed, "#") {
		return 0, "", false
	}
	level := 0
	for level < len(trimmed) && trimmed[level] == '#' {
		level++
	}
	if level < 1 || level > 6 {
		return 0, "", false
	}
	if level < len(trimmed) && trimmed[level] != ' ' && trimmed[level] != '\t' {
		return 0, "", false
	}
	content := strings.TrimSpace(trimmed[level:])
	// Optional closing hash sequence.
	trimmedRight := strings.TrimRight(content, " \t")
	hashes := 0
	for hashes < len(trimmedRight) && trimmedRight[len(trimmedRight)-1-hashes] == '#' {
		hashes++
	}
	if hashes > 0 {
		before := len(trimmedRight) - hashes
		if before == 0 || trimmedRight[before-1] == ' ' || trimmedRight[before-1] == '\t' {
			content = strings.TrimSpace(trimmedRight[:before])
		}
	}
	return level, content, true
}

func markdownSetextUnderline(line string) (int, bool) {
	trimmed := strings.TrimSpace(line)
	if len(trimmed) == 0 {
		return 0, false
	}
	if strings.Trim(trimmed, "=") == "" && len(trimmed) >= 1 {
		return 1, true
	}
	if strings.Trim(trimmed, "-") == "" && len(trimmed) >= 3 {
		return 2, true
	}
	return 0, false
}

func isHorizontalRule(line string) bool {
	trimmed := strings.ReplaceAll(strings.TrimSpace(line), " ", "")
	if len(trimmed) < 3 {
		return false
	}
	ch := trimmed[0]
	if ch != '-' && ch != '*' && ch != '_' {
		return false
	}
	for i := 1; i < len(trimmed); i++ {
		if trimmed[i] != ch {
			return false
		}
	}
	return true
}

func isMarkdownTableSeparator(line string) bool {
	if !strings.Contains(line, "|") {
		return false
	}
	cells := splitMarkdownTableRow(line)
	if len(cells) == 0 {
		return false
	}
	for _, cell := range cells {
		cell = strings.TrimSpace(cell)
		cell = strings.TrimPrefix(cell, ":")
		cell = strings.TrimSuffix(cell, ":")
		if len(cell) < 3 || strings.Trim(cell, "-") != "" {
			return false
		}
	}
	return true
}

func splitMarkdownTableRow(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	line = strings.TrimSuffix(line, "|")
	var cells []string
	var current strings.Builder
	escaped := false
	for _, r := range line {
		if escaped {
			current.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' {
			escaped = true
			continue
		}
		if r == '|' {
			cells = append(cells, strings.TrimSpace(current.String()))
			current.Reset()
			continue
		}
		current.WriteRune(r)
	}
	cells = append(cells, strings.TrimSpace(current.String()))
	return cells
}

func markdownListMarker(line string) (indent int, ordered bool, text string, ok bool) {
	spaces := 0
	for spaces < len(line) {
		if line[spaces] == ' ' {
			spaces++
		} else if line[spaces] == '\t' {
			spaces += 4
		} else {
			break
		}
	}
	rest := strings.TrimLeft(line, " \t")
	if rest == "" {
		return 0, false, "", false
	}
	if (rest[0] == '-' || rest[0] == '*' || rest[0] == '+') && len(rest) > 1 && (rest[1] == ' ' || rest[1] == '\t') {
		return spaces, false, strings.TrimSpace(rest[2:]), true
	}
	digits := 0
	for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
		digits++
	}
	if digits > 0 && digits < len(rest) && (rest[digits] == '.' || rest[digits] == ')') && digits+1 < len(rest) && (rest[digits+1] == ' ' || rest[digits+1] == '\t') {
		return spaces, true, strings.TrimSpace(rest[digits+2:]), true
	}
	return 0, false, "", false
}

type markdownListFrame struct {
	indent int
	items  *[]ListItem
}

func parseMarkdownList(lines []string, start int) (Block, int) {
	ordered := false
	first := true
	var root []ListItem
	frames := []markdownListFrame{{indent: -1, items: &root}}
	i := start
	for i < len(lines) {
		line := lines[i]
		if strings.TrimSpace(line) == "" {
			break
		}
		indent, isOrdered, text, ok := markdownListMarker(line)
		if !ok {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
				if len(frames) > 0 && len(*frames[len(frames)-1].items) > 0 {
					items := *frames[len(frames)-1].items
					last := &items[len(items)-1]
					if last.Text != "" {
						last.Text += " "
					}
					last.Text += trimmed
					i++
					continue
				}
			}
			break
		}
		if first {
			ordered = isOrdered
			first = false
			frames[0].indent = indent
		}
		for len(frames) > 1 && indent < frames[len(frames)-1].indent {
			frames = frames[:len(frames)-1]
		}
		top := &frames[len(frames)-1]
		if indent > top.indent && len(*top.items) > 0 {
			items := *top.items
			parent := &items[len(items)-1]
			frames = append(frames, markdownListFrame{indent: indent, items: &parent.Children})
			top = &frames[len(frames)-1]
		}
		*top.items = append(*top.items, ListItem{Text: strings.TrimSpace(text)})
		i++
	}
	return Block{Type: BlockList, Ordered: ordered, Items: root}, i
}

func startsMarkdownBlock(lines []string, index int) bool {
	if index >= len(lines) {
		return false
	}
	line := lines[index]
	if strings.TrimSpace(line) == "" {
		return true
	}
	if _, _, _, ok := markdownFence(line); ok {
		return true
	}
	if _, _, ok := markdownATXHeading(line); ok {
		return true
	}
	if isHorizontalRule(line) {
		return true
	}
	if strings.HasPrefix(strings.TrimLeft(line, " \t"), ">") {
		return true
	}
	if _, _, _, ok := markdownListMarker(line); ok {
		return true
	}
	if index+1 < len(lines) && strings.Contains(line, "|") && isMarkdownTableSeparator(lines[index+1]) {
		return true
	}
	return false
}

// plainInline converts common inline Markdown markup to readable plain text
// without paraphrasing the source wording.
func plainInline(value string) string {
	var b strings.Builder
	for i := 0; i < len(value); {
		if value[i] == '`' {
			j := i
			for j < len(value) && value[j] == '`' {
				j++
			}
			fence := value[i:j]
			if end := strings.Index(value[j:], fence); end >= 0 {
				b.WriteString(value[j : j+end])
				i = j + end + len(fence)
				continue
			}
		}
		if strings.HasPrefix(value[i:], "![") {
			if alt, dest, next, ok := parseMarkdownLinkAt(value, i+1); ok {
				label := strings.TrimSpace(alt)
				if label == "" {
					label = "image"
				}
				b.WriteString("[Image: ")
				b.WriteString(plainInline(label))
				if dest != "" {
					b.WriteString(" (")
					b.WriteString(dest)
					b.WriteString(")")
				}
				b.WriteString("]")
				i = next
				continue
			}
		}
		if value[i] == '[' {
			if text, dest, next, ok := parseMarkdownLinkAt(value, i); ok {
				plainText := plainInline(strings.TrimSpace(text))
				if dest != "" && dest != plainText {
					if plainText == "" {
						b.WriteString(dest)
					} else {
						b.WriteString(plainText)
						b.WriteString(" (")
						b.WriteString(dest)
						b.WriteString(")")
					}
				} else {
					b.WriteString(plainText)
				}
				i = next
				continue
			}
		}
		if i+1 < len(value) && (value[i] == '*' && value[i+1] == '*' || value[i] == '_' && value[i+1] == '_' || value[i] == '~' && value[i+1] == '~') {
			marker := value[i : i+2]
			if end := strings.Index(value[i+2:], marker); end >= 0 {
				b.WriteString(plainInline(value[i+2 : i+2+end]))
				i = i + 2 + end + 2
				continue
			}
		}
		if i < len(value) && (value[i] == '*' || value[i] == '_') {
			marker := value[i : i+1]
			if end := strings.Index(value[i+1:], marker); end > 0 {
				b.WriteString(plainInline(value[i+1 : i+1+end]))
				i = i + 1 + end + 1
				continue
			}
		}
		b.WriteByte(value[i])
		i++
	}
	return b.String()
}

func parseMarkdownLinkAt(value string, start int) (text, dest string, next int, ok bool) {
	if start >= len(value) || value[start] != '[' {
		return "", "", 0, false
	}
	depth := 0
	closeBracket := -1
	for i := start; i < len(value); i++ {
		if value[i] == '\\' {
			i++
			continue
		}
		if value[i] == '[' {
			depth++
		} else if value[i] == ']' {
			depth--
			if depth == 0 {
				closeBracket = i
				break
			}
		}
	}
	if closeBracket < 0 || closeBracket+1 >= len(value) || value[closeBracket+1] != '(' {
		return "", "", 0, false
	}
	closeParen := strings.IndexByte(value[closeBracket+2:], ')')
	if closeParen < 0 {
		return "", "", 0, false
	}
	dest = strings.TrimSpace(value[closeBracket+2 : closeBracket+2+closeParen])
	if strings.HasPrefix(dest, "<") && strings.HasSuffix(dest, ">") {
		dest = strings.TrimSuffix(strings.TrimPrefix(dest, "<"), ">")
	}
	return value[start+1 : closeBracket], dest, closeBracket + 2 + closeParen + 1, true
}

func (p MarkdownParser) String() string { return fmt.Sprintf("MarkdownParser") }
