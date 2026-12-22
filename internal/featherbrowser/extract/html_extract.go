package extract

import (
	"context"
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/net/html"
)

type blockExtractOptions struct {
	BaseURL         string
	SkipComments    bool
	IncludeComments bool
}

var languageClassPattern = regexp.MustCompile(`(?i)(?:^|\s)(?:language|lang)-([a-z0-9_+#.-]+)`)

func extractBlocksFromRoot(ctx context.Context, root *html.Node, options blockExtractOptions) ([]Block, error) {
	var blocks []Block
	counter := 0
	if err := extractChildren(ctx, root, 0, options, &blocks, &counter); err != nil {
		return nil, err
	}
	return blocks, nil
}

func extractSingleBlockNode(ctx context.Context, node *html.Node, depth int, options blockExtractOptions, blocks *[]Block, counter *int) error {
	*counter++
	if *counter&511 == 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if depth > 512 {
		if text := normalizeParagraphText(collapseWhitespace(iterativeText(node))); text != "" {
			*blocks = append(*blocks, Block{Type: BlockParagraph, Text: text})
		}
		return nil
	}
	tag := strings.ToLower(node.Data)
	if tag == "script" || tag == "style" || tag == "noscript" || tag == "template" || tag == "svg" || tag == "canvas" ||
		tag == "object" || tag == "embed" || tag == "iframe" || tag == "audio" || tag == "video" || tag == "source" ||
		tag == "track" || tag == "button" || tag == "input" || tag == "select" || tag == "textarea" || tag == "option" {
		return nil
	}
	if options.SkipComments && !options.IncludeComments && isCommentNode(node) {
		return nil
	}
	switch tag {
	case "h1", "h2", "h3", "h4", "h5", "h6":
		text := cleanInlineParagraph(inlineMarkdown(node, options.BaseURL, 0))
		if text != "" {
			*blocks = append(*blocks, Block{Type: BlockHeading, Level: int(tag[1] - '0'), Text: text})
		}
		return nil
	case "p":
		text := cleanInlineParagraph(inlineMarkdown(node, options.BaseURL, 0))
		if text != "" {
			*blocks = append(*blocks, Block{Type: BlockParagraph, Text: text})
			return nil
		}
		// Paragraphs containing only images become image blocks.
		images := collectInlineImages(node, options.BaseURL, 0)
		*blocks = append(*blocks, images...)
		return nil
	case "ul", "ol":
		items := extractListItems(node, options.BaseURL, 0)
		if len(items) > 0 {
			*blocks = append(*blocks, Block{Type: BlockList, Ordered: tag == "ol", Items: items})
		}
		return nil
	case "table":
		rows, header := extractTable(node, options.BaseURL)
		if len(rows) > 0 {
			*blocks = append(*blocks, Block{Type: BlockTable, Rows: rows, Header: header})
		}
		return nil
	case "pre":
		code := normalizeCodeText(iterativeText(node))
		if strings.TrimSpace(code) != "" {
			*blocks = append(*blocks, Block{Type: BlockCode, Language: detectCodeLanguage(node), Text: code})
		}
		return nil
	case "blockquote":
		var inner []Block
		if err := extractChildren(ctx, node, depth+1, blockExtractOptions{BaseURL: options.BaseURL, SkipComments: options.SkipComments, IncludeComments: options.IncludeComments}, &inner, counter); err != nil {
			return err
		}
		text := strings.TrimSpace(renderBlocksMarkdown(inner))
		if text == "" {
			text = cleanInlineParagraph(inlineMarkdown(node, options.BaseURL, 0))
		}
		if text != "" {
			*blocks = append(*blocks, Block{Type: BlockQuote, Text: text})
		}
		return nil
	case "figure":
		if img := firstDescendantTag(node, "img"); img != nil {
			alt := strings.TrimSpace(attrValue(img, "alt"))
			title := strings.TrimSpace(attrValue(img, "title"))
			if caption := firstDescendantTag(node, "figcaption"); caption != nil {
				capText := cleanInlineParagraph(inlineMarkdown(caption, options.BaseURL, 0))
				if capText != "" {
					title = capText
				}
			}
			src := imageSource(img)
			if resolved, err := resolveURL(options.BaseURL, src); err == nil && resolved != "" && !isTrackingImage(img) {
				if alt == "" {
					alt = title
				}
				*blocks = append(*blocks, Block{Type: BlockImage, URL: resolved, Alt: alt, Title: title})
				return nil
			}
		}
		return extractChildren(ctx, node, depth+1, options, blocks, counter)
	case "img":
		if block, ok := imageBlockFromNode(node, options.BaseURL); ok {
			*blocks = append(*blocks, block)
		}
		return nil
	case "dl":
		items := extractDefinitionList(node, options.BaseURL)
		if len(items) > 0 {
			*blocks = append(*blocks, Block{Type: BlockList, Items: items})
			return nil
		}
		return extractChildren(ctx, node, depth+1, options, blocks, counter)
	case "br", "hr":
		return nil
	}
	if isBlockTag(tag) {
		if !hasBlockDescendant(node) {
			text := cleanInlineParagraph(inlineMarkdown(node, options.BaseURL, 0))
			if text != "" {
				*blocks = append(*blocks, Block{Type: BlockParagraph, Text: text})
				return nil
			}
			images := collectInlineImages(node, options.BaseURL, 0)
			*blocks = append(*blocks, images...)
			return nil
		}
		return extractChildren(ctx, node, depth+1, options, blocks, counter)
	}
	text := cleanInlineParagraph(inlineMarkdown(node, options.BaseURL, 0))
	if text != "" {
		*blocks = append(*blocks, Block{Type: BlockParagraph, Text: text})
	}
	return nil
}

func extractChildren(ctx context.Context, parent *html.Node, depth int, options blockExtractOptions, blocks *[]Block, counter *int) error {
	var inline strings.Builder
	flushInline := func() {
		text := cleanInlineParagraph(inline.String())
		inline.Reset()
		if text != "" {
			*blocks = append(*blocks, Block{Type: BlockParagraph, Text: text})
		}
	}
	for child := parent.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.TextNode {
			inline.WriteString(normalizeInlineSpace(child.Data))
			continue
		}
		if child.Type == html.CommentNode || child.Type == html.DoctypeNode {
			continue
		}
		if child.Type != html.ElementNode {
			continue
		}
		tag := strings.ToLower(child.Data)
		if isBlockTag(tag) {
			flushInline()
			if err := extractSingleBlockNode(ctx, child, depth+1, options, blocks, counter); err != nil {
				return err
			}
			continue
		}
		if isSkippedInlineTag(tag) {
			continue
		}
		if options.SkipComments && !options.IncludeComments && isCommentNode(child) {
			continue
		}
		inline.WriteString(inlineMarkdown(child, options.BaseURL, 0))
	}
	flushInline()
	return nil
}

func isBlockTag(tag string) bool {
	switch tag {
	case "p", "h1", "h2", "h3", "h4", "h5", "h6", "ul", "ol", "table", "pre", "blockquote", "figure", "div",
		"section", "article", "main", "header", "footer", "aside", "nav", "dl", "details", "summary", "address",
		"center", "fieldset", "form", "hr", "body", "html", "figcaption":
		return true
	default:
		return false
	}
}

func isSkippedInlineTag(tag string) bool {
	switch tag {
	case "script", "style", "noscript", "template", "svg", "canvas", "object", "embed", "iframe",
		"button", "input", "select", "textarea":
		return true
	default:
		return false
	}
}

func hasBlockDescendant(node *html.Node) bool {
	stack := []*html.Node{}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		stack = append(stack, child)
	}
	for len(stack) > 0 {
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if current.Type != html.ElementNode {
			continue
		}
		if isBlockTag(strings.ToLower(current.Data)) {
			return true
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			stack = append(stack, child)
		}
	}
	return false
}

func firstDescendantTag(node *html.Node, tag string) *html.Node {
	stack := []*html.Node{}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		stack = append(stack, child)
	}
	for len(stack) > 0 {
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if current.Type == html.ElementNode && strings.EqualFold(current.Data, tag) {
			return current
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			stack = append(stack, child)
		}
	}
	return nil
}

func inlineMarkdown(node *html.Node, baseURL string, depth int) string {
	if node == nil {
		return ""
	}
	if depth > 64 {
		return collapseWhitespace(iterativeText(node))
	}
	switch node.Type {
	case html.TextNode:
		return normalizeInlineSpace(node.Data)
	case html.CommentNode, html.DoctypeNode:
		return ""
	case html.ElementNode:
		tag := strings.ToLower(node.Data)
		if isHiddenNode(node) || isSkippedInlineTag(tag) {
			return ""
		}
		switch tag {
		case "br":
			return "\n"
		case "img":
			if block, ok := imageBlockFromNode(node, baseURL); ok {
				return blockMarkdown(block)
			}
			return ""
		case "a":
			inner := strings.TrimSpace(inlineChildren(node, baseURL, depth+1))
			href := strings.TrimSpace(attrValue(node, "href"))
			resolved, _ := resolveURL(baseURL, href)
			if resolved == "" || strings.HasPrefix(strings.ToLower(resolved), "javascript:") {
				return inner
			}
			if inner == "" {
				return ""
			}
			return "[" + inner + "](" + markdownDestination(resolved) + ")"
		case "strong", "b":
			inner := strings.TrimSpace(inlineChildren(node, baseURL, depth+1))
			if inner == "" {
				return ""
			}
			return "**" + inner + "**"
		case "em", "i":
			inner := strings.TrimSpace(inlineChildren(node, baseURL, depth+1))
			if inner == "" {
				return ""
			}
			return "*" + inner + "*"
		case "del", "s", "strike":
			inner := strings.TrimSpace(inlineChildren(node, baseURL, depth+1))
			if inner == "" {
				return ""
			}
			return "~~" + inner + "~~"
		case "code", "kbd", "samp":
			text := strings.TrimSpace(collapseWhitespace(iterativeText(node)))
			if text == "" {
				return ""
			}
			fence := "`"
			if strings.Contains(text, "`") {
				fence = "``"
			}
			return fence + text + fence
		default:
			return inlineChildren(node, baseURL, depth+1)
		}
	default:
		return ""
	}
}

func inlineChildren(node *html.Node, baseURL string, depth int) string {
	var b strings.Builder
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		b.WriteString(inlineMarkdown(child, baseURL, depth))
	}
	return b.String()
}

func normalizeInlineSpace(value string) string {
	fields := strings.Fields(value)
	if len(fields) == 0 {
		if value == "" {
			return ""
		}
		return " "
	}
	joined := strings.Join(fields, " ")
	first := strings.IndexFunc(value, func(r rune) bool { return !unicode.IsSpace(r) })
	last := strings.LastIndexFunc(value, func(r rune) bool { return !unicode.IsSpace(r) })
	if first > 0 {
		joined = " " + joined
	}
	if last >= 0 && last < len(value)-1 {
		joined += " "
	}
	return joined
}

func cleanInlineParagraph(value string) string {
	return normalizeParagraphText(value)
}

func normalizeParagraphText(value string) string {
	value = strings.ReplaceAll(value, "\r\n", "\n")
	value = strings.ReplaceAll(value, "\r", "\n")
	lines := strings.Split(value, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.ReplaceAll(line, "\u00a0", " ")
		fields := strings.Fields(line)
		line = strings.Join(fields, " ")
		if line == "" {
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

func markdownDestination(destination string) string {
	if strings.ContainsAny(destination, " ()\t\n") {
		return "<" + strings.ReplaceAll(destination, ">", "%3E") + ">"
	}
	return destination
}

func blockMarkdown(block Block) string {
	return renderBlockMarkdown(block)
}

func imageSource(node *html.Node) string {
	src := strings.TrimSpace(attrValue(node, "src"))
	if src == "" {
		src = strings.TrimSpace(attrValue(node, "data-src"))
	}
	if src == "" {
		src = strings.TrimSpace(attrValue(node, "data-original"))
	}
	return src
}

func isTrackingImage(node *html.Node) bool {
	width := strings.TrimSpace(strings.ToLower(attrValue(node, "width")))
	height := strings.TrimSpace(strings.ToLower(attrValue(node, "height")))
	if (width == "1" || width == "0") && (height == "1" || height == "0") {
		return true
	}
	return false
}

func imageBlockFromNode(node *html.Node, baseURL string) (Block, bool) {
	src := imageSource(node)
	resolved, err := resolveURL(baseURL, src)
	if err != nil || resolved == "" || isTrackingImage(node) {
		return Block{}, false
	}
	alt := strings.TrimSpace(attrValue(node, "alt"))
	title := strings.TrimSpace(attrValue(node, "title"))
	return Block{Type: BlockImage, URL: resolved, Alt: alt, Title: title}, true
}

func collectInlineImages(node *html.Node, baseURL string, depth int) []Block {
	var images []Block
	if depth > 64 {
		return images
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != html.ElementNode {
			continue
		}
		tag := strings.ToLower(child.Data)
		if tag == "img" {
			if block, ok := imageBlockFromNode(child, baseURL); ok {
				images = append(images, block)
			}
			continue
		}
		images = append(images, collectInlineImages(child, baseURL, depth+1)...)
	}
	return images
}

func extractListItems(node *html.Node, baseURL string, depth int) []ListItem {
	var items []ListItem
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != html.ElementNode || !strings.EqualFold(child.Data, "li") {
			continue
		}
		item := buildListItem(child, baseURL, depth+1)
		if item.Text != "" || len(item.Children) > 0 {
			items = append(items, item)
		}
	}
	return items
}

func buildListItem(node *html.Node, baseURL string, depth int) ListItem {
	var text strings.Builder
	var children []ListItem
	if depth > 64 {
		return ListItem{Text: collapseWhitespace(iterativeText(node))}
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode {
			tag := strings.ToLower(child.Data)
			if tag == "ul" || tag == "ol" {
				children = append(children, extractListItems(child, baseURL, depth+1)...)
				continue
			}
			if isBlockTag(tag) {
				part := cleanInlineParagraph(inlineMarkdown(child, baseURL, 0))
				if part != "" {
					if text.Len() > 0 {
						text.WriteByte(' ')
					}
					text.WriteString(part)
				}
				continue
			}
		}
		part := normalizeInlineSpace(inlineMarkdown(child, baseURL, 0))
		if part != "" {
			if text.Len() > 0 && !strings.HasSuffix(text.String(), " ") && !strings.HasPrefix(part, " ") {
				text.WriteByte(' ')
			}
			text.WriteString(part)
		}
	}
	return ListItem{Text: cleanInlineParagraph(text.String()), Children: children}
}

func extractTable(node *html.Node, baseURL string) ([][]string, bool) {
	var rows [][]string
	header := false
	collectTableRows(node, baseURL, &rows, &header, 0)
	return rows, header
}

func collectTableRows(node *html.Node, baseURL string, rows *[][]string, header *bool, depth int) {
	if depth > 32 {
		return
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != html.ElementNode {
			continue
		}
		tag := strings.ToLower(child.Data)
		if tag == "table" {
			continue
		}
		if tag == "thead" {
			*header = true
		}
		if tag == "tr" {
			var row []string
			hasHeaderCell := false
			for cell := child.FirstChild; cell != nil; cell = cell.NextSibling {
				if cell.Type != html.ElementNode {
					continue
				}
				cellTag := strings.ToLower(cell.Data)
				if cellTag != "td" && cellTag != "th" {
					continue
				}
				if cellTag == "th" {
					hasHeaderCell = true
				}
				text := normalizeCellText(inlineMarkdown(cell, baseURL, 0))
				row = append(row, text)
			}
			if len(row) > 0 {
				if len(*rows) == 0 && hasHeaderCell {
					*header = true
				}
				*rows = append(*rows, row)
			}
			continue
		}
		collectTableRows(child, baseURL, rows, header, depth+1)
	}
}

func normalizeCellText(value string) string {
	value = normalizeParagraphText(value)
	value = strings.ReplaceAll(value, "\n", " ")
	return strings.TrimSpace(value)
}

func extractDefinitionList(node *html.Node, baseURL string) []ListItem {
	var items []ListItem
	var term string
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != html.ElementNode {
			continue
		}
		switch strings.ToLower(child.Data) {
		case "dt":
			term = cleanInlineParagraph(inlineMarkdown(child, baseURL, 0))
		case "dd":
			description := cleanInlineParagraph(inlineMarkdown(child, baseURL, 0))
			text := term
			if description != "" {
				if text != "" {
					text += ": " + description
				} else {
					text = description
				}
			}
			if text != "" {
				items = append(items, ListItem{Text: text})
			}
			term = ""
		}
	}
	return items
}

func detectCodeLanguage(node *html.Node) string {
	if match := languageClassPattern.FindStringSubmatch(attrValue(node, "class")); len(match) == 2 {
		return strings.ToLower(match[1])
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode && strings.EqualFold(child.Data, "code") {
			if match := languageClassPattern.FindStringSubmatch(attrValue(child, "class")); len(match) == 2 {
				return strings.ToLower(match[1])
			}
		}
	}
	return ""
}

func normalizeCodeText(value string) string {
	value = strings.ReplaceAll(value, "\r\n", "\n")
	value = strings.ReplaceAll(value, "\r", "\n")
	value = strings.Trim(value, "\n")
	return value
}

// extractHTMLBlocks is shared by strategies after container selection.
func extractHTMLBlocks(ctx context.Context, container *html.Node, options blockExtractOptions) ([]Block, error) {
	if container == nil {
		return nil, nil
	}
	return extractBlocksFromRoot(ctx, container, options)
}
