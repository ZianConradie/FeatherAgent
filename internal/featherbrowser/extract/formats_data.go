package extract

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"sort"
	"strings"

	"golang.org/x/net/html/charset"
)

// JSONParser converts JSON documents into deterministic structured blocks.
type JSONParser struct{}

func (JSONParser) Formats() []string { return []string{InputJSON} }

func (JSONParser) Parse(ctx context.Context, input ParseInput) (*Parsed, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	text, err := decodeSourceText(input.Body, input.MediaType)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, fmt.Errorf("%w: JSON: %v", ErrParse, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return nil, fmt.Errorf("%w: JSON contains trailing data", ErrParse)
	}
	blocks := make([]Block, 0)
	counter := 0
	warnings := make([]string, 0)
	walkJSONValue(value, "", 0, &blocks, &counter, &warnings)
	var omissions []Omission
	if len(warnings) > 0 {
		blocks = append(blocks, Block{Type: BlockOmission, Text: "[... content omitted: JSON parser limit reached ...]"})
		omissions = append(omissions, Omission{Reason: OmitParserBound, Partial: true, Chars: counter, Marker: true})
	}
	title, author, published := jsonMetadata(value)
	return &Parsed{
		Format:       InputJSON,
		Blocks:       blocks,
		Title:        title,
		Author:       author,
		PublishedAt:  published,
		Warnings:     warnings,
		Omissions:    omissions,
		OriginalSize: len(input.Body),
	}, nil
}

func orderedJSONKeys(object map[string]any, depth int) []string {
	keys := make([]string, 0, len(object))
	if depth == 0 {
		// Keep common document metadata near the start while remaining
		// deterministic for arbitrary objects.
		priority := []string{"title", "name", "headline", "author", "datePublished", "publishedAt", "date", "updated", "summary", "description"}
		seen := make(map[string]bool, len(priority))
		for _, key := range priority {
			if _, ok := object[key]; ok {
				keys = append(keys, key)
				seen[key] = true
			}
		}
		var rest []string
		for key := range object {
			if !seen[key] {
				rest = append(rest, key)
			}
		}
		sort.Strings(rest)
		return append(keys, rest...)
	}
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func walkJSONValue(value any, key string, depth int, blocks *[]Block, counter *int, warnings *[]string) {
	const maxJSONDepth = 64
	const maxJSONBlocks = 20000
	if depth > maxJSONDepth {
		if len(*warnings) < 8 {
			*warnings = append(*warnings, "JSON nesting depth limit reached")
		}
		appendBlockLimited(blocks, counter, warnings, Block{Type: BlockParagraph, Text: "[... content omitted: depth limit ...]"})
		return
	}
	switch typed := value.(type) {
	case map[string]any:
		if len(typed) == 0 {
			appendKeyValue(blocks, counter, warnings, key, "{}")
			return
		}
		if key != "" {
			appendBlockLimited(blocks, counter, warnings, Block{Type: BlockHeading, Level: clampLevel(depth + 1), Text: key})
		}
		keys := orderedJSONKeys(typed, depth)
		for _, k := range keys {
			walkJSONValue(typed[k], k, depth+1, blocks, counter, warnings)
			if *counter > maxJSONBlocks {
				return
			}
		}
	case []any:
		if len(typed) == 0 {
			appendKeyValue(blocks, counter, warnings, key, "[]")
			return
		}
		allScalars := true
		for _, item := range typed {
			switch item.(type) {
			case map[string]any, []any:
				allScalars = false
			}
			if !allScalars {
				break
			}
		}
		if allScalars {
			if key != "" {
				appendBlockLimited(blocks, counter, warnings, Block{Type: BlockHeading, Level: clampLevel(depth + 1), Text: key})
			}
			var items []ListItem
			for _, item := range typed {
				items = append(items, ListItem{Text: jsonScalarText(item)})
			}
			appendBlockLimited(blocks, counter, warnings, Block{Type: BlockList, Items: items})
			return
		}
		if key != "" {
			appendBlockLimited(blocks, counter, warnings, Block{Type: BlockHeading, Level: clampLevel(depth + 1), Text: key})
		}
		for i, item := range typed {
			label := fmt.Sprintf("[%d]", i+1)
			if key != "" {
				label = fmt.Sprintf("%s[%d]", key, i+1)
			}
			walkJSONValue(item, label, depth+1, blocks, counter, warnings)
			if *counter > maxJSONBlocks {
				return
			}
		}
	case string:
		appendKeyValue(blocks, counter, warnings, key, typed)
	case json.Number:
		appendKeyValue(blocks, counter, warnings, key, typed.String())
	case bool:
		if typed {
			appendKeyValue(blocks, counter, warnings, key, "true")
		} else {
			appendKeyValue(blocks, counter, warnings, key, "false")
		}
	case nil:
		appendKeyValue(blocks, counter, warnings, key, "null")
	default:
		appendKeyValue(blocks, counter, warnings, key, fmt.Sprint(typed))
	}
}

func appendKeyValue(blocks *[]Block, counter *int, warnings *[]string, key, value string) {
	text := value
	if key != "" {
		text = "**" + key + "**: " + value
	}
	appendBlockLimited(blocks, counter, warnings, Block{Type: BlockParagraph, Text: text})
}

func appendBlockLimited(blocks *[]Block, counter *int, warnings *[]string, block Block) {
	const maxJSONBlocks = 20000
	if *counter >= maxJSONBlocks {
		if len(*warnings) < 8 {
			*warnings = append(*warnings, "block limit reached; remaining content omitted")
		}
		return
	}
	*counter++
	*blocks = append(*blocks, block)
}

func jsonScalarText(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case json.Number:
		return typed.String()
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case nil:
		return "null"
	default:
		return fmt.Sprint(typed)
	}
}

func clampLevel(level int) int {
	if level < 1 {
		return 1
	}
	if level > 6 {
		return 6
	}
	return level
}

func jsonMetadata(value any) (title, author, published string) {
	object, ok := value.(map[string]any)
	if !ok {
		return "", "", ""
	}
	for _, key := range []string{"title", "name", "headline"} {
		if s, ok := object[key].(string); ok && strings.TrimSpace(s) != "" {
			title = s
			break
		}
	}
	switch a := object["author"].(type) {
	case string:
		author = a
	case map[string]any:
		if s, ok := a["name"].(string); ok {
			author = s
		}
	case []any:
		for _, item := range a {
			if m, ok := item.(map[string]any); ok {
				if s, ok := m["name"].(string); ok {
					author = s
					break
				}
			} else if s, ok := item.(string); ok {
				author = s
				break
			}
		}
	}
	for _, key := range []string{"datePublished", "publishedAt", "published", "date", "created", "updated"} {
		if s, ok := object[key].(string); ok && strings.TrimSpace(s) != "" {
			published = s
			break
		}
	}
	return strings.TrimSpace(title), strings.TrimSpace(author), strings.TrimSpace(published)
}

// XMLParser converts XML, RSS and Atom documents into structured blocks.
type XMLParser struct{}

func (XMLParser) Formats() []string { return []string{InputXML} }

type xmlTreeNode struct {
	Name     string
	Attrs    []xml.Attr
	Children []*xmlTreeNode
	Content  []xmlTreeContent
}

// Keep character data interleaved with children in source order.
type xmlTreeContent struct {
	Text  string
	Child *xmlTreeNode
}

func (XMLParser) Parse(ctx context.Context, input ParseInput) (*Parsed, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	decoder := xml.NewDecoder(bytes.NewReader(input.Body))
	decoder.Strict = true
	decoder.CharsetReader = func(label string, reader io.Reader) (io.Reader, error) {
		return charset.NewReaderLabel(label, reader)
	}
	const maxXMLNodes = 50000
	const maxXMLDepth = 128
	root := &xmlTreeNode{Name: "#document"}
	stack := []*xmlTreeNode{root}
	nodes := 0
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: XML: %v", ErrParse, err)
		}
		switch typed := token.(type) {
		case xml.StartElement:
			if len(stack) == 1 && len(root.Children) > 0 {
				return nil, fmt.Errorf("%w: XML has multiple root elements", ErrParse)
			}
			nodes++
			if nodes > maxXMLNodes {
				return nil, fmt.Errorf("%w: XML node limit %d exceeded", ErrParse, maxXMLNodes)
			}
			if len(stack) > maxXMLDepth {
				return nil, fmt.Errorf("%w: XML depth limit %d exceeded", ErrParse, maxXMLDepth)
			}
			node := &xmlTreeNode{Name: strings.ToLower(typed.Name.Local), Attrs: append([]xml.Attr(nil), typed.Attr...)}
			parent := stack[len(stack)-1]
			parent.Children = append(parent.Children, node)
			parent.Content = append(parent.Content, xmlTreeContent{Child: node})
			stack = append(stack, node)
		case xml.EndElement:
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			if len(stack) == 1 && strings.TrimSpace(string(typed)) != "" {
				return nil, fmt.Errorf("%w: XML has text outside the root element", ErrParse)
			}
			if len(stack) > 0 {
				node := stack[len(stack)-1]
				node.Content = append(node.Content, xmlTreeContent{Text: string(typed)})
			}
		}
	}
	if len(root.Children) == 0 {
		return nil, fmt.Errorf("%w: XML document has no root element", ErrParse)
	}
	document := root.Children[0]
	blocks := make([]Block, 0)
	counter := 0
	warnings := make([]string, 0)
	title := ""
	author := ""
	published := ""
	if document.Name == "rss" || document.Name == "feed" || findXMLChild(document, "channel") != nil {
		title, author, published, blocks = convertFeedXML(ctx, document, input.SourceURL, input.FinalURL, &counter, &warnings)
	} else {
		title = firstXMLDescendantText(document, "title")
		published = firstNonEmpty(firstXMLDescendantText(document, "pubdate"), firstXMLDescendantText(document, "updated"), firstXMLDescendantText(document, "date"))
		author = firstNonEmpty(firstXMLDescendantText(document, "author"), firstXMLDescendantText(document, "creator"))
		convertGenericXML(document, 0, &blocks, &counter, &warnings)
	}
	var omissions []Omission
	for _, warning := range warnings {
		if strings.Contains(warning, "limit reached") {
			blocks = append(blocks, Block{Type: BlockOmission, Text: "[... content omitted: XML parser limit reached ...]"})
			omissions = append(omissions, Omission{Reason: OmitParserBound, Partial: true, Chars: counter, Marker: true})
			break
		}
	}
	return &Parsed{
		Format:       InputXML,
		Blocks:       blocks,
		Title:        collapseWhitespace(title),
		Author:       collapseWhitespace(author),
		PublishedAt:  strings.TrimSpace(published),
		Warnings:     warnings,
		Omissions:    omissions,
		OriginalSize: len(input.Body),
	}, nil
}

func findXMLChild(node *xmlTreeNode, name string) *xmlTreeNode {
	if node == nil {
		return nil
	}
	for _, child := range node.Children {
		if child.Name == name {
			return child
		}
	}
	return nil
}

func findXMLChildren(node *xmlTreeNode, name string) []*xmlTreeNode {
	var result []*xmlTreeNode
	if node == nil {
		return result
	}
	for _, child := range node.Children {
		if child.Name == name {
			result = append(result, child)
		}
	}
	return result
}

func xmlNodeText(node *xmlTreeNode) string {
	if node == nil {
		return ""
	}
	var b strings.Builder
	for _, part := range node.Content {
		if part.Child != nil {
			b.WriteString(xmlNodeText(part.Child))
		} else {
			b.WriteString(part.Text)
		}
	}
	return b.String()
}

func firstXMLDescendantText(node *xmlTreeNode, name string) string {
	if node == nil {
		return ""
	}
	for _, child := range node.Children {
		if child.Name == name {
			if text := strings.TrimSpace(collapseWhitespace(xmlNodeText(child))); text != "" {
				return text
			}
		}
	}
	for _, child := range node.Children {
		if text := firstXMLDescendantText(child, name); text != "" {
			return text
		}
	}
	return ""
}

func xmlAttr(node *xmlTreeNode, name string) string {
	for _, attr := range node.Attrs {
		if strings.EqualFold(attr.Name.Local, name) {
			return attr.Value
		}
	}
	return ""
}

func convertFeedXML(ctx context.Context, document *xmlTreeNode, sourceURL, finalURL string, counter *int, warnings *[]string) (title, author, published string, blocks []Block) {
	container := document
	if channel := findXMLChild(document, "channel"); channel != nil {
		container = channel
	}
	title = firstXMLChildText(container, "title")
	author = firstNonEmpty(firstXMLChildText(container, "managingeditor"), firstXMLChildText(container, "author"), firstXMLChildText(container, "creator"))
	published = firstNonEmpty(firstXMLChildText(container, "pubdate"), firstXMLChildText(container, "updated"), firstXMLChildText(container, "lastbuilddate"))
	if strings.TrimSpace(title) != "" {
		appendBlockLimited(&blocks, counter, warnings, Block{Type: BlockHeading, Level: 1, Text: collapseWhitespace(title)})
	}
	items := findXMLChildren(container, "item")
	if document.Name == "feed" {
		items = findXMLChildren(document, "entry")
	}
	baseURL := finalURL
	if baseURL == "" {
		baseURL = sourceURL
	}
	for _, item := range items {
		itemTitle := firstNonEmpty(firstXMLChildText(item, "title"), firstXMLChildText(item, "name"))
		if strings.TrimSpace(itemTitle) != "" {
			appendBlockLimited(&blocks, counter, warnings, Block{Type: BlockHeading, Level: 2, Text: collapseWhitespace(itemTitle)})
		}
		link := firstXMLChildText(item, "link")
		if link == "" {
			for _, child := range findXMLChildren(item, "link") {
				if href := xmlAttr(child, "href"); href != "" {
					link = href
					if strings.EqualFold(xmlAttr(child, "rel"), "alternate") || xmlAttr(child, "rel") == "" {
						break
					}
				}
			}
		}
		if strings.TrimSpace(link) != "" {
			appendBlockLimited(&blocks, counter, warnings, Block{Type: BlockParagraph, Text: "Link: " + strings.TrimSpace(link)})
		}
		if itemAuthor := firstNonEmpty(firstXMLChildText(item, "author"), firstXMLChildText(item, "creator")); strings.TrimSpace(itemAuthor) != "" {
			appendBlockLimited(&blocks, counter, warnings, Block{Type: BlockParagraph, Text: "Author: " + collapseWhitespace(itemAuthor)})
		}
		if itemDate := firstNonEmpty(firstXMLChildText(item, "pubdate"), firstXMLChildText(item, "updated"), firstXMLChildText(item, "published"), firstXMLChildText(item, "date")); strings.TrimSpace(itemDate) != "" {
			appendBlockLimited(&blocks, counter, warnings, Block{Type: BlockParagraph, Text: "Published: " + collapseWhitespace(itemDate)})
		}
		contentText := firstNonEmpty(
			firstXMLChildText(item, "encoded"),
			firstXMLChildText(item, "content"),
			firstXMLChildText(item, "description"),
			firstXMLChildText(item, "summary"),
		)
		if strings.TrimSpace(contentText) != "" {
			if strings.Contains(contentText, "<") && strings.Contains(contentText, ">") {
				fragmentBlocks, err := htmlFragmentBlocks(ctx, contentText, baseURL)
				if err == nil && len(fragmentBlocks) > 0 {
					for _, block := range fragmentBlocks {
						appendBlockLimited(&blocks, counter, warnings, block)
					}
				} else {
					appendBlockLimited(&blocks, counter, warnings, Block{Type: BlockParagraph, Text: collapseWhitespace(contentText)})
				}
			} else {
				appendBlockLimited(&blocks, counter, warnings, Block{Type: BlockParagraph, Text: collapseWhitespace(contentText)})
			}
		}
		for _, category := range findXMLChildren(item, "category") {
			if value := strings.TrimSpace(collapseWhitespace(xmlNodeText(category))); value != "" {
				appendBlockLimited(&blocks, counter, warnings, Block{Type: BlockParagraph, Text: "Category: " + value})
			}
		}
	}
	return collapseWhitespace(title), collapseWhitespace(author), strings.TrimSpace(published), blocks
}

func firstXMLChildText(node *xmlTreeNode, name string) string {
	for _, child := range node.Children {
		if child.Name == name {
			if text := strings.TrimSpace(collapseWhitespace(xmlNodeText(child))); text != "" {
				return text
			}
		}
	}
	return ""
}

func htmlFragmentBlocks(ctx context.Context, markup, baseURL string) ([]Block, error) {
	parsed, err := HTMLParser{}.Parse(ctx, ParseInput{SourceURL: baseURL, FinalURL: baseURL, MediaType: "text/html", Body: []byte(markup)})
	if err != nil {
		return nil, err
	}
	if err := (DefaultCleaner{}).Clean(ctx, parsed, CleanOptions{Mode: ModeMain}); err != nil {
		return nil, err
	}
	return GenericStrategy{}.Extract(ctx, parsed, ExtractOptions{Mode: ModeMain})
}

func convertGenericXML(node *xmlTreeNode, depth int, blocks *[]Block, counter *int, warnings *[]string) {
	const maxXMLBlocks = 20000
	if *counter >= maxXMLBlocks {
		return
	}
	attrs := xmlAttrSummary(node)
	children := node.Children
	var direct strings.Builder
	for _, part := range node.Content {
		if part.Child == nil {
			direct.WriteString(part.Text)
		}
	}
	text := collapseWhitespace(direct.String())
	if len(children) == 0 {
		label := node.Name
		content := text
		if attrs != "" {
			if content != "" {
				content = attrs + " " + content
			} else {
				content = attrs
			}
		}
		if label != "" {
			if content != "" {
				content = label + ": " + content
			} else {
				content = label
			}
		}
		if content != "" {
			*counter++
			*blocks = append(*blocks, Block{Type: BlockParagraph, Text: content})
		}
		return
	}
	if depth > 0 && node.Name != "" {
		*counter++
		*blocks = append(*blocks, Block{Type: BlockHeading, Level: clampLevel(depth + 1), Text: node.Name + attrSuffix(node)})
	}
	if attrs != "" && depth > 0 {
		*counter++
		*blocks = append(*blocks, Block{Type: BlockParagraph, Text: attrs})
	}
	for _, part := range node.Content {
		if *counter >= maxXMLBlocks {
			if len(*warnings) < 8 {
				*warnings = append(*warnings, "block limit reached; remaining content omitted")
			}
			return
		}
		if part.Child != nil {
			convertGenericXML(part.Child, depth+1, blocks, counter, warnings)
		} else if value := collapseWhitespace(part.Text); value != "" {
			*counter++
			*blocks = append(*blocks, Block{Type: BlockParagraph, Text: value})
		}
	}
}

func xmlAttrSummary(node *xmlTreeNode) string {
	if len(node.Attrs) == 0 {
		return ""
	}
	parts := make([]string, 0, len(node.Attrs))
	for _, attr := range node.Attrs {
		parts = append(parts, fmt.Sprintf("%s=%q", attr.Name.Local, attr.Value))
	}
	return strings.Join(parts, " ")
}

func attrSuffix(node *xmlTreeNode) string {
	if len(node.Attrs) == 0 {
		return ""
	}
	return " (" + xmlAttrSummary(node) + ")"
}

// CSVParser converts CSV documents into a structured table block.
type CSVParser struct{}

func (CSVParser) Formats() []string { return []string{InputCSV} }

func (CSVParser) Parse(ctx context.Context, input ParseInput) (*Parsed, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	text, err := decodeSourceText(input.Body, input.MediaType)
	if err != nil {
		return nil, err
	}
	text = strings.TrimPrefix(text, "\uFEFF")
	reader := csv.NewReader(strings.NewReader(text))
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = false
	const maxCSVRows = 20000
	const maxCSVFields = 512
	var rows [][]string
	for rowIndex := 0; ; rowIndex++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		record, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: CSV: %v", ErrParse, err)
		}
		if rowIndex >= maxCSVRows {
			return nil, fmt.Errorf("%w: CSV row limit %d exceeded", ErrParse, maxCSVRows)
		}
		if len(record) > maxCSVFields {
			return nil, fmt.Errorf("%w: CSV column limit %d exceeded", ErrParse, maxCSVFields)
		}
		rows = append(rows, record)
	}
	var blocks []Block
	if len(rows) > 0 {
		blocks = append(blocks, Block{Type: BlockTable, Rows: rows, Header: true})
	}
	return &Parsed{
		Format:       InputCSV,
		Blocks:       blocks,
		OriginalSize: len(input.Body),
	}, nil
}
