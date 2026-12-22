package extract

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
)

const (
	maxOfficeEntryBytes  = 16 << 20  // 16 MiB per XML entry
	maxOfficeTotalChars  = 2_000_000 // extracted text character bound
	maxOfficeXMLDepth    = 128
	maxOfficeXMLTokens   = 300_000
	maxOfficeRows        = 20_000
	maxOfficeCells       = 512
	maxOfficeSlides      = 2000
	maxPPTXExpandedBytes = 64 << 20
)

// officeNode is a bounded, namespace-agnostic XML tree node used by the
// DOCX/PPTX converters. Names are local names; attributes are indexed by both
// local name and prefix:local.
type officeNode struct {
	Name     string
	Attrs    map[string]string
	Text     string
	Children []*officeNode
	text     strings.Builder
}

func newOfficeNode(name string, attrs []xml.Attr) *officeNode {
	node := &officeNode{Name: name, Attrs: make(map[string]string, len(attrs)*2)}
	for _, attr := range attrs {
		local := strings.ToLower(attr.Name.Local)
		node.Attrs[local] = attr.Value
		if attr.Name.Space != "" {
			node.Attrs[strings.ToLower(attr.Name.Space)+":"+local] = attr.Value
		}
	}
	return node
}

func (n *officeNode) attr(key string) string {
	if n == nil {
		return ""
	}
	return n.Attrs[strings.ToLower(key)]
}

func (n *officeNode) childrenNamed(name string) []*officeNode {
	if n == nil {
		return nil
	}
	var result []*officeNode
	for _, child := range n.Children {
		if child.Name == name {
			result = append(result, child)
		}
	}
	return result
}

func (n *officeNode) firstChild(name string) *officeNode {
	if n == nil {
		return nil
	}
	for _, child := range n.Children {
		if child.Name == name {
			return child
		}
	}
	return nil
}

func (n *officeNode) firstDescendant(name string) *officeNode {
	if n == nil {
		return nil
	}
	stack := []*officeNode{n}
	for len(stack) > 0 {
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if current.Name == name {
			return current
		}
		for i := len(current.Children) - 1; i >= 0; i-- {
			stack = append(stack, current.Children[i])
		}
	}
	return nil
}

// parseOfficeXML builds a bounded tree from one XML entry and rejects
// oversized nesting/token counts. Context cancellation is checked
// periodically.
func parseOfficeXML(ctx context.Context, data []byte) (*officeNode, error) {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	decoder.Strict = false
	root := &officeNode{Name: "#root", Attrs: map[string]string{}}
	stack := []*officeNode{root}
	tokens := 0
	for {
		tokens++
		if tokens&255 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		if tokens > maxOfficeXMLTokens {
			return nil, fmt.Errorf("%w: XML token limit %d exceeded", ErrParse, maxOfficeXMLTokens)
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
			if len(stack) >= maxOfficeXMLDepth {
				return nil, fmt.Errorf("%w: XML depth limit %d exceeded", ErrParse, maxOfficeXMLDepth)
			}
			node := newOfficeNode(typed.Name.Local, typed.Attr)
			parent := stack[len(stack)-1]
			parent.Children = append(parent.Children, node)
			stack = append(stack, node)
		case xml.EndElement:
			if len(stack) > 1 {
				node := stack[len(stack)-1]
				node.Text = node.text.String()
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].text.Write(typed)
			}
		}
	}
	return root, nil
}

func mapZipFiles(archive *zip.Reader) map[string]*zip.File {
	files := make(map[string]*zip.File, len(archive.File))
	for _, file := range archive.File {
		files[file.Name] = file
	}
	return files
}

func readZipEntryBounded(file *zip.File, limit int64) ([]byte, error) {
	if file == nil {
		return nil, fmt.Errorf("missing archive entry")
	}
	if file.UncompressedSize64 > uint64(limit) {
		return nil, fmt.Errorf("archive entry %q exceeds uncompressed limit %d", file.Name, limit)
	}
	reader, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("archive entry %q exceeds uncompressed limit %d", file.Name, limit)
	}
	return data, nil
}

// parseCoreProperties reads docProps/core.xml metadata.
func parseCoreProperties(data []byte, metadata map[string]string) {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	decoder.Strict = false
	var current string
	for {
		token, err := decoder.Token()
		if err != nil {
			return
		}
		switch typed := token.(type) {
		case xml.StartElement:
			current = strings.ToLower(typed.Name.Local)
		case xml.CharData:
			text := strings.TrimSpace(string(typed))
			if text == "" || current == "" {
				continue
			}
			switch current {
			case "title", "creator", "created", "modified", "subject", "description", "lastmodifiedby":
				if _, exists := metadata[current]; !exists {
					metadata[current] = collapseWhitespace(text)
				}
			}
		case xml.EndElement:
			current = ""
		}
	}
}

// parseRelationships reads OOXML relationship targets keyed by relationship ID.
func parseRelationships(data []byte) map[string]string {
	relationships := map[string]string{}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	decoder.Strict = false
	for {
		token, err := decoder.Token()
		if err != nil {
			return relationships
		}
		start, ok := token.(xml.StartElement)
		if !ok || !strings.EqualFold(start.Name.Local, "Relationship") {
			continue
		}
		var id, target, targetMode string
		for _, attr := range start.Attr {
			switch strings.ToLower(attr.Name.Local) {
			case "id":
				id = attr.Value
			case "target":
				target = attr.Value
			case "targetmode":
				targetMode = strings.ToLower(attr.Value)
			}
		}
		if id == "" || target == "" {
			continue
		}
		if strings.EqualFold(targetMode, "external") || strings.HasPrefix(strings.ToLower(target), "http://") || strings.HasPrefix(strings.ToLower(target), "https://") || strings.HasPrefix(strings.ToLower(target), "mailto:") {
			relationships[id] = target
		}
	}
}

// parseNumbering maps numId to ordered numbering using word/numbering.xml.
func parseNumbering(data []byte) map[string]bool {
	result := map[string]bool{}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	decoder.Strict = false
	numToAbstract := map[string]string{}
	abstractFormats := map[string]string{}
	currentAbstract := ""
	currentNum := ""
	for {
		token, err := decoder.Token()
		if err != nil {
			break
		}
		switch typed := token.(type) {
		case xml.StartElement:
			switch typed.Name.Local {
			case "abstractNum":
				currentAbstract = ""
				for _, attr := range typed.Attr {
					if strings.EqualFold(attr.Name.Local, "abstractNumId") {
						currentAbstract = attr.Value
					}
				}
			case "num":
				currentNum = ""
				for _, attr := range typed.Attr {
					if strings.EqualFold(attr.Name.Local, "numId") {
						currentNum = attr.Value
					}
				}
			case "numFmt":
				value := ""
				for _, attr := range typed.Attr {
					if strings.EqualFold(attr.Name.Local, "val") {
						value = strings.ToLower(attr.Value)
					}
				}
				if currentAbstract != "" && value != "" {
					if _, exists := abstractFormats[currentAbstract]; !exists {
						abstractFormats[currentAbstract] = value
					}
				}
			case "abstractNumId":
				value := ""
				for _, attr := range typed.Attr {
					if strings.EqualFold(attr.Name.Local, "val") {
						value = attr.Value
					}
				}
				if currentNum != "" && value != "" {
					numToAbstract[currentNum] = value
				}
			}
		case xml.EndElement:
			switch typed.Name.Local {
			case "abstractNum":
				currentAbstract = ""
			case "num":
				currentNum = ""
			}
		}
	}
	for num, abstract := range numToAbstract {
		format := abstractFormats[abstract]
		result[num] = format != "bullet" && format != "none" && format != ""
	}
	return result
}

// DOCXParser converts WordprocessingML documents into structured blocks
// (headings, paragraphs, lists, tables, links and image metadata) using the
// standard library only.
type DOCXParser struct{}

func (DOCXParser) Formats() []string { return []string{InputDOCX} }

func (DOCXParser) Parse(ctx context.Context, input ParseInput) (parsed *Parsed, err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			parsed = nil
			err = fmt.Errorf("%w: DOCX parser rejected malformed document: %v", ErrParse, recovered)
		}
	}()
	archive, err := zip.NewReader(bytes.NewReader(input.Body), int64(len(input.Body)))
	if err != nil {
		return nil, fmt.Errorf("%w: DOCX is not a valid ZIP archive: %v", ErrParse, err)
	}
	files := mapZipFiles(archive)
	documentFile := files["word/document.xml"]
	if documentFile == nil {
		return nil, fmt.Errorf("%w: DOCX is missing word/document.xml", ErrParse)
	}
	metadata := map[string]string{}
	if coreFile := files["docProps/core.xml"]; coreFile != nil {
		if data, readErr := readZipEntryBounded(coreFile, maxOfficeEntryBytes); readErr == nil {
			parseCoreProperties(data, metadata)
		}
	}
	relationships := map[string]string{}
	if relsFile := files["word/_rels/document.xml.rels"]; relsFile != nil {
		if data, readErr := readZipEntryBounded(relsFile, maxOfficeEntryBytes); readErr == nil {
			relationships = parseRelationships(data)
		}
	}
	numbering := map[string]bool{}
	if numberingFile := files["word/numbering.xml"]; numberingFile != nil {
		if data, readErr := readZipEntryBounded(numberingFile, maxOfficeEntryBytes); readErr == nil {
			numbering = parseNumbering(data)
		}
	}
	data, err := readZipEntryBounded(documentFile, maxOfficeEntryBytes)
	if err != nil {
		return nil, fmt.Errorf("%w: DOCX document: %v", ErrParse, err)
	}
	tree, err := parseOfficeXML(ctx, data)
	if err != nil {
		return nil, err
	}
	converter := &docxConverter{
		relationships: relationships,
		numbering:     numbering,
	}
	document := tree.firstDescendant("document")
	body := document.firstDescendant("body")
	if body == nil {
		return nil, fmt.Errorf("%w: DOCX has no document body", ErrParse)
	}
	if err := converter.processBlocks(ctx, body); err != nil {
		return nil, err
	}
	converter.flushList()
	var omissions []Omission
	if converter.totalChars >= maxOfficeTotalChars {
		converter.blocks = append(converter.blocks, Block{Type: BlockOmission, Text: fmt.Sprintf("[... content omitted: DOCX parser limit reached after %d characters ...]", converter.totalChars)})
		converter.warnings = append(converter.warnings, "DOCX parser limit reached; remaining content omitted")
		omissions = append(omissions, Omission{Reason: OmitParserBound, Partial: true, Chars: converter.totalChars, Marker: true})
	}
	title := strings.TrimSpace(metadata["title"])
	if title == "" {
		title = firstHeadingTitle(converter.blocks)
	}
	if title == "" {
		title = titleFromURL(input.FinalURL, input.SourceURL, "DOCX Document")
	}
	return &Parsed{
		Format:       InputDOCX,
		Blocks:       converter.blocks,
		Title:        title,
		Author:       strings.TrimSpace(metadata["creator"]),
		PublishedAt:  strings.TrimSpace(firstNonEmpty(metadata["created"], metadata["modified"])),
		Metadata:     metadata,
		Warnings:     converter.warnings,
		Omissions:    omissions,
		OriginalSize: len(input.Body),
	}, nil
}

type docxConverter struct {
	relationships map[string]string
	numbering     map[string]bool
	blocks        []Block
	warnings      []string
	totalChars    int
	listItems     []ListItem
	listOrdered   bool
	listActive    bool
}

func (c *docxConverter) processBlocks(ctx context.Context, container *officeNode) error {
	if container == nil {
		return nil
	}
	for _, child := range container.Children {
		if err := ctx.Err(); err != nil {
			return err
		}
		switch child.Name {
		case "p":
			c.processParagraph(child)
		case "tbl":
			c.flushList()
			c.processTable(child)
		case "sdt":
			if content := child.firstDescendant("sdtContent"); content != nil {
				if err := c.processBlocks(ctx, content); err != nil {
					return err
				}
			}
		}
		if c.totalChars >= maxOfficeTotalChars {
			return nil
		}
	}
	return nil
}

func (c *docxConverter) appendBlock(block Block) {
	if c.totalChars >= maxOfficeTotalChars {
		return
	}
	chars := blockRuneCount(block)
	if c.totalChars+chars > maxOfficeTotalChars {
		c.totalChars = maxOfficeTotalChars
		return
	}
	c.totalChars += chars
	c.blocks = append(c.blocks, block)
}

func (c *docxConverter) flushList() {
	if !c.listActive {
		return
	}
	if len(c.listItems) > 0 {
		c.appendBlock(Block{Type: BlockList, Ordered: c.listOrdered, Items: c.listItems})
	}
	c.listItems = nil
	c.listActive = false
}

func (c *docxConverter) processParagraph(node *officeNode) {
	style := ""
	isList := false
	listOrdered := false
	if pPr := node.firstChild("pPr"); pPr != nil {
		if pStyle := pPr.firstChild("pStyle"); pStyle != nil {
			style = pStyle.attr("val")
		}
		if numPr := pPr.firstChild("numPr"); numPr != nil {
			isList = true
			numID := ""
			if numIDNode := numPr.firstChild("numId"); numIDNode != nil {
				numID = numIDNode.attr("val")
			}
			if ordered, ok := c.numbering[numID]; ok {
				listOrdered = ordered
			}
		}
	}
	lowerStyle := strings.ToLower(style)
	if strings.Contains(lowerStyle, "listnumber") {
		isList = true
		listOrdered = true
	} else if strings.Contains(lowerStyle, "listbullet") {
		isList = true
		listOrdered = false
	}

	var text strings.Builder
	var images []Block
	c.collectInline(node, &text, &images)
	plain := strings.TrimSpace(strings.Join(strings.Fields(normalizeParagraphText(text.String())), " "))

	if isList && plain != "" {
		if c.listActive && c.listOrdered != listOrdered {
			c.flushList()
		}
		if !c.listActive {
			c.listItems = nil
			c.listOrdered = listOrdered
			c.listActive = true
		}
		c.listItems = append(c.listItems, ListItem{Text: plain})
		for _, image := range images {
			c.flushList()
			c.appendBlock(image)
		}
		return
	}
	c.flushList()
	if plain != "" {
		if level := headingLevelFromStyle(style); level > 0 {
			c.appendBlock(Block{Type: BlockHeading, Level: level, Text: plain})
		} else {
			c.appendBlock(Block{Type: BlockParagraph, Text: plain})
		}
	}
	for _, image := range images {
		c.appendBlock(image)
	}
}

func headingLevelFromStyle(style string) int {
	normalized := strings.ToLower(strings.TrimSpace(style))
	normalized = strings.ReplaceAll(normalized, " ", "")
	switch normalized {
	case "title":
		return 1
	case "subtitle", "heading1":
		return 2
	case "heading2":
		return 3
	case "heading3":
		return 4
	case "heading4":
		return 5
	case "heading5", "heading6":
		return 6
	}
	return 0
}

func (c *docxConverter) collectInline(node *officeNode, text *strings.Builder, images *[]Block) {
	if node == nil {
		return
	}
	switch node.Name {
	case "t":
		text.WriteString(node.Text)
		return
	case "tab":
		text.WriteString(" ")
		return
	case "br", "cr":
		text.WriteString("\n")
		return
	case "del", "delText", "instrText", "pPr", "rPr":
		return
	case "hyperlink":
		rid := node.attr("id")
		innerText, innerImages := collectOfficeInline(node)
		label := strings.TrimSpace(innerText)
		target := c.relationships[rid]
		if target != "" && label != "" {
			text.WriteString("[" + label + "](" + markdownDestination(target) + ")")
		} else {
			text.WriteString(innerText)
		}
		*images = append(*images, innerImages...)
		return
	case "drawing", "pict":
		alt := ""
		title := ""
		if docPr := node.firstDescendant("docPr"); docPr != nil {
			alt = docPr.attr("descr")
			title = docPr.attr("title")
			if alt == "" {
				alt = docPr.attr("name")
			}
		}
		if cnv := node.firstDescendant("cNvPr"); cnv != nil {
			if value := cnv.attr("descr"); value != "" {
				alt = value
			}
			if value := cnv.attr("title"); value != "" {
				title = value
			}
			if alt == "" {
				alt = cnv.attr("name")
			}
		}
		if alt != "" || title != "" {
			if alt == "" {
				alt = title
			}
			*images = append(*images, Block{Type: BlockImage, Alt: alt, Title: title})
		}
		return
	}
	for _, child := range node.Children {
		c.collectInline(child, text, images)
	}
}

func collectOfficeInline(node *officeNode) (string, []Block) {
	var builder strings.Builder
	var images []Block
	var walk func(*officeNode)
	walk = func(current *officeNode) {
		if current == nil {
			return
		}
		switch current.Name {
		case "t":
			builder.WriteString(current.Text)
			return
		case "tab":
			builder.WriteString(" ")
			return
		case "br", "cr":
			builder.WriteString("\n")
			return
		case "del", "delText", "instrText", "pPr", "rPr":
			return
		case "drawing", "pict":
			if docPr := current.firstDescendant("docPr"); docPr != nil {
				alt := firstNonEmpty(docPr.attr("descr"), docPr.attr("name"))
				if alt != "" {
					images = append(images, Block{Type: BlockImage, Alt: alt, Title: docPr.attr("title")})
				}
			}
			return
		}
		for _, child := range current.Children {
			walk(child)
		}
	}
	walk(node)
	return builder.String(), images
}

func (c *docxConverter) processTable(node *officeNode) {
	var rows [][]string
	var walkRows func(*officeNode)
	walkRows = func(current *officeNode) {
		if current == nil || len(rows) >= maxOfficeRows {
			return
		}
		if current.Name == "tr" {
			var row []string
			for _, cell := range current.childrenNamed("tc") {
				if len(row) >= maxOfficeCells {
					break
				}
				var parts []string
				var walkCell func(*officeNode)
				walkCell = func(cellNode *officeNode) {
					if cellNode == nil {
						return
					}
					if cellNode.Name == "p" {
						text, _ := collectOfficeInline(cellNode)
						value := strings.Join(strings.Fields(normalizeParagraphText(text)), " ")
						if value != "" {
							parts = append(parts, value)
						}
						return
					}
					for _, child := range cellNode.Children {
						walkCell(child)
					}
				}
				walkCell(cell)
				row = append(row, strings.Join(parts, " "))
			}
			if len(row) > 0 {
				rows = append(rows, row)
			}
			return
		}
		for _, child := range current.Children {
			walkRows(child)
		}
	}
	walkRows(node)
	if len(rows) > 0 {
		c.appendBlock(Block{Type: BlockTable, Rows: rows, Header: true})
	}
}

func firstHeadingTitle(blocks []Block) string {
	for _, block := range blocks {
		if block.Type == BlockHeading && strings.TrimSpace(block.Text) != "" {
			return block.Text
		}
	}
	return ""
}

// PPTXParser converts PresentationML decks into structured blocks.
type PPTXParser struct{}

func (PPTXParser) Formats() []string { return []string{InputPPTX} }

func (PPTXParser) Parse(ctx context.Context, input ParseInput) (parsed *Parsed, err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			parsed = nil
			err = fmt.Errorf("%w: PPTX parser rejected malformed document: %v", ErrParse, recovered)
		}
	}()
	archive, err := zip.NewReader(bytes.NewReader(input.Body), int64(len(input.Body)))
	if err != nil {
		return nil, fmt.Errorf("%w: PPTX is not a valid ZIP archive: %v", ErrParse, err)
	}
	files := mapZipFiles(archive)
	if files["ppt/presentation.xml"] == nil {
		return nil, fmt.Errorf("%w: PPTX is missing ppt/presentation.xml", ErrParse)
	}
	metadata := map[string]string{}
	if coreFile := files["docProps/core.xml"]; coreFile != nil {
		if data, readErr := readZipEntryBounded(coreFile, maxOfficeEntryBytes); readErr == nil {
			parseCoreProperties(data, metadata)
		}
	}
	slideNames := orderedSlideNames(files)
	var blocks []Block
	var warnings []string
	totalChars := 0
	expandedBytes := 0
	truncated := false
	incomplete := false
	if len(slideNames) > maxOfficeSlides {
		slideNames = slideNames[:maxOfficeSlides]
		truncated = true
		warnings = append(warnings, "PPTX slide limit reached; remaining slides omitted")
	}
	for index, name := range slideNames {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if totalChars >= maxOfficeTotalChars {
			truncated = true
			break
		}
		remaining := maxPPTXExpandedBytes - expandedBytes
		if remaining <= 0 {
			truncated = true
			break
		}
		entryLimit := int64(maxOfficeEntryBytes)
		if int64(remaining) < entryLimit {
			entryLimit = int64(remaining)
		}
		// Charge the declared size even if decompression or checksum validation
		// fails. archive/zip rejects data exceeding the declared size.
		if file := files[name]; file != nil && file.UncompressedSize64 <= uint64(entryLimit) {
			expandedBytes += int(file.UncompressedSize64)
		}
		data, readErr := readZipEntryBounded(files[name], entryLimit)
		if readErr != nil {
			incomplete = true
			warnings = append(warnings, "PPTX slide "+strconv.Itoa(index+1)+" unreadable: "+readErr.Error())
			continue
		}
		tree, parseErr := parseOfficeXML(ctx, data)
		if parseErr != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			incomplete = true
			warnings = append(warnings, "PPTX slide "+strconv.Itoa(index+1)+" malformed: "+parseErr.Error())
			continue
		}
		slideBlocks := convertPresentationSlide(tree)
		for _, block := range slideBlocks {
			chars := blockRuneCount(block)
			if totalChars+chars > maxOfficeTotalChars {
				truncated = true
				break
			}
			totalChars += chars
			blocks = append(blocks, block)
		}
		if truncated {
			break
		}
	}
	var omissions []Omission
	if incomplete {
		blocks = append(blocks, Block{Type: BlockOmission, Text: "[... content omitted: unreadable PPTX slides ...]"})
		omissions = append(omissions, Omission{Reason: OmitParserBound, Partial: true, Marker: true})
	}
	if truncated {
		blocks = append(blocks, Block{Type: BlockOmission, Text: fmt.Sprintf("[... content omitted: PPTX parser limit reached after %d characters ...]", totalChars)})
		warnings = append(warnings, "PPTX parser limit reached; remaining slides omitted")
		omissions = append(omissions, Omission{Reason: OmitParserBound, Partial: true, Chars: totalChars, Marker: true})
	}
	title := strings.TrimSpace(metadata["title"])
	if title == "" {
		title = firstHeadingTitle(blocks)
	}
	if title == "" {
		title = titleFromURL(input.FinalURL, input.SourceURL, "PPTX Presentation")
	}
	return &Parsed{
		Format:       InputPPTX,
		Blocks:       blocks,
		Title:        title,
		Author:       strings.TrimSpace(metadata["creator"]),
		PublishedAt:  strings.TrimSpace(firstNonEmpty(metadata["created"], metadata["modified"])),
		Metadata:     metadata,
		Warnings:     warnings,
		Omissions:    omissions,
		OriginalSize: len(input.Body),
	}, nil
}

func orderedSlideNames(files map[string]*zip.File) []string {
	type slideEntry struct {
		name  string
		index int
	}
	var entries []slideEntry
	for name := range files {
		if !strings.HasPrefix(name, "ppt/slides/slide") || !strings.HasSuffix(name, ".xml") {
			continue
		}
		base := strings.TrimSuffix(strings.TrimPrefix(name, "ppt/slides/slide"), ".xml")
		number, err := strconv.Atoi(base)
		if err != nil || number <= 0 {
			continue
		}
		entries = append(entries, slideEntry{name: name, index: number})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].index == entries[j].index {
			return entries[i].name < entries[j].name
		}
		return entries[i].index < entries[j].index
	})
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.name)
	}
	return names
}

func convertPresentationSlide(tree *officeNode) []Block {
	var blocks []Block
	var walk func(*officeNode)
	walk = func(node *officeNode) {
		if node == nil {
			return
		}
		switch node.Name {
		case "sp":
			blocks = append(blocks, shapeToBlocks(node)...)
			return
		case "pic":
			if image, ok := pictureBlock(node); ok {
				blocks = append(blocks, image)
			}
			return
		case "tbl":
			rows := presentationTableRows(node)
			if len(rows) > 0 {
				blocks = append(blocks, Block{Type: BlockTable, Rows: rows, Header: true})
			}
			return
		}
		for _, child := range node.Children {
			walk(child)
		}
	}
	walk(tree)
	return blocks
}

func pictureBlock(node *officeNode) (Block, bool) {
	alt := ""
	title := ""
	var scan func(*officeNode)
	scan = func(current *officeNode) {
		if current == nil {
			return
		}
		if current.Name == "cNvPr" {
			alt = firstNonEmpty(current.attr("descr"), current.attr("name"))
			title = current.attr("title")
		}
		for _, child := range current.Children {
			scan(child)
		}
	}
	scan(node)
	if alt != "" || title != "" {
		if alt == "" {
			alt = title
		}
		return Block{Type: BlockImage, Alt: alt, Title: title}, true
	}
	return Block{}, false
}

func shapeToBlocks(shape *officeNode) []Block {
	placeholder := ""
	if ph := shape.firstDescendant("ph"); ph != nil {
		placeholder = strings.ToLower(ph.attr("type"))
	}
	paragraphs := slideParagraphs(shape)
	var blocks []Block
	isTitle := placeholder == "title" || placeholder == "ctrtitle"
	if isTitle {
		for _, paragraph := range paragraphs {
			text := collapseWhitespace(paragraph.text)
			if text != "" {
				blocks = append(blocks, Block{Type: BlockHeading, Level: 2, Text: text})
				break
			}
		}
		return blocks
	}
	var plain []string
	var items []ListItem
	for _, paragraph := range paragraphs {
		text := collapseWhitespace(paragraph.text)
		if text == "" {
			continue
		}
		if paragraph.bullet {
			items = append(items, ListItem{Text: text})
		} else {
			plain = append(plain, text)
		}
	}
	for _, text := range plain {
		blocks = append(blocks, Block{Type: BlockParagraph, Text: text})
	}
	if len(items) > 0 {
		blocks = append(blocks, Block{Type: BlockList, Items: items})
	}
	return blocks
}

type slideParagraph struct {
	text   string
	bullet bool
}

func slideParagraphs(shape *officeNode) []slideParagraph {
	var result []slideParagraph
	var walk func(*officeNode)
	walk = func(node *officeNode) {
		if node == nil {
			return
		}
		if node.Name == "p" {
			paragraph := slideParagraph{}
			if pPr := node.firstChild("pPr"); pPr != nil {
				if pPr.attr("lvl") != "" {
					paragraph.bullet = true
				}
				for _, marker := range []string{"buChar", "buAutoNum", "buBlip"} {
					if pPr.firstDescendant(marker) != nil || pPr.firstChild(marker) != nil {
						paragraph.bullet = true
					}
				}
			}
			var text strings.Builder
			var scanText func(*officeNode)
			scanText = func(current *officeNode) {
				if current == nil {
					return
				}
				switch current.Name {
				case "t":
					text.WriteString(current.Text)
					return
				case "br":
					text.WriteString(" ")
					return
				}
				for _, child := range current.Children {
					scanText(child)
				}
			}
			scanText(node)
			paragraph.text = text.String()
			result = append(result, paragraph)
			return
		}
		for _, child := range node.Children {
			walk(child)
		}
	}
	walk(shape)
	return result
}

func presentationTableRows(table *officeNode) [][]string {
	var rows [][]string
	var walkRows func(*officeNode)
	walkRows = func(node *officeNode) {
		if node == nil || len(rows) >= maxOfficeRows {
			return
		}
		if node.Name == "tr" {
			var row []string
			for _, cell := range node.childrenNamed("tc") {
				if len(row) >= maxOfficeCells {
					break
				}
				paragraphs := slideParagraphs(cell)
				var parts []string
				for _, paragraph := range paragraphs {
					if text := collapseWhitespace(paragraph.text); text != "" {
						parts = append(parts, text)
					}
				}
				row = append(row, strings.Join(parts, " "))
			}
			if len(row) > 0 {
				rows = append(rows, row)
			}
			return
		}
		for _, child := range node.Children {
			walkRows(child)
		}
	}
	walkRows(table)
	return rows
}

// sniffZipFormat inspects a ZIP archive to distinguish supported OOXML
// formats. Unknown ZIP archives are rejected as unsupported.
func sniffZipFormat(body []byte) string {
	archive, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		return InputText
	}
	hasWord := false
	hasPresentation := false
	for _, file := range archive.File {
		switch file.Name {
		case "word/document.xml":
			hasWord = true
		case "ppt/presentation.xml":
			hasPresentation = true
		}
	}
	if hasWord {
		return InputDOCX
	}
	if hasPresentation {
		return InputPPTX
	}
	return "zip"
}
