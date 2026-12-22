package extract

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"unicode"
)

// sectionSpan is the internal view of a section and its block range.
type sectionSpan struct {
	Section Section
	Blocks  []Block
}

// Authoritative section/block ranges use [StartBlock, EndBlock).
func documentSpans(doc *Document) []sectionSpan {
	if doc == nil {
		return nil
	}
	spans := make([]sectionSpan, 0, len(doc.Sections))
	for _, section := range doc.Sections {
		start := section.StartBlock
		end := section.EndBlock
		if start < 0 {
			start = 0
		}
		if end > len(doc.Blocks) {
			end = len(doc.Blocks)
		}
		if start > end {
			start = end
		}
		blocks := doc.Blocks[start:end]
		spans = append(spans, sectionSpan{Section: section, Blocks: blocks})
	}
	return spans
}

func sectionTitleForBlock(block Block) string {
	title := stripInlineMarkdown(block.Text)
	if title == "" {
		title = "Section"
	}
	return title
}

// Normalize computes stable document/section IDs and section spans from the
// extracted blocks. Headings start new sections; content before the first
// heading forms an initial "Overview" section.
func Normalize(doc *Document) {
	if doc == nil {
		return
	}
	if doc.ID == "" {
		doc.ID = documentID(firstNonEmpty(doc.URL, doc.SourceURL))
	}
	if len(doc.Blocks) == 0 {
		doc.Sections = []Section{{
			ID: sectionID("Overview", 0, 0), Index: 0, Title: "Overview",
			StartBlock: 0, EndBlock: 0,
		}}
		return
	}
	var sections []Section
	currentTitle := "Overview"
	currentLevel := 0
	start := 0
	appendSection := func(end int) {
		title := currentTitle
		if title == "" {
			title = "Section"
		}
		blockRange := doc.Blocks[start:end]
		section := Section{
			ID:         sectionID(title, currentLevel, len(sections)),
			Index:      len(sections),
			Title:      title,
			Level:      currentLevel,
			StartBlock: start,
			EndBlock:   end,
			Chars:      sectionRuneCount(blockRange),
		}
		sections = append(sections, section)
	}
	for index, block := range doc.Blocks {
		if block.Type == BlockHeading && index > start {
			appendSection(index)
			start = index
			currentTitle = sectionTitleForBlock(block)
			currentLevel = block.Level
			continue
		}
		if block.Type == BlockHeading && index == 0 {
			start = 0
			currentTitle = sectionTitleForBlock(block)
			currentLevel = block.Level
		}
	}
	appendSection(len(doc.Blocks))
	// If the document starts with a heading, the first section above was
	// created correctly; if not, Overview covers leading blocks.
	if len(sections) == 0 {
		sections = append(sections, Section{
			ID: sectionID("Overview", 0, 0), Index: 0, Title: "Overview",
			StartBlock: 0, EndBlock: len(doc.Blocks),
			Chars: sectionRuneCount(doc.Blocks),
		})
	}
	doc.Sections = sections
}

// OptimizeOptions controls deterministic selection, budgeting and pagination.
type OptimizeOptions struct {
	Mode     string
	Query    string
	MaxChars int
	Page     int
	Sections []string
	Renderer Renderer
}

// Optimized is the optimized selection to return to the caller.
type Optimized struct {
	Content           string
	Sections          []Section
	Omissions         []Omission
	Omitted           bool
	Page              int
	TotalPages        int
	TruncatedByBudget bool
	BlocksIncluded    int
	QueryMatched      *bool
}

// Optimizer performs deterministic focus selection, budget enforcement and
// character-based pagination.
type Optimizer interface {
	Optimize(ctx context.Context, doc *Document, options OptimizeOptions) (*Optimized, error)
}

// DefaultOptimizer is the built-in deterministic optimizer.
type DefaultOptimizer struct{}

type optimizeSection struct {
	index       int
	title       string
	blocks      []Block
	blockOffset int
	score       int
	selected    bool
	keptBlocks  int // -1 means all blocks kept
	omissionIdx int // index into omission map (-1 none)
}

type optimizeState struct {
	spans       []sectionSpan
	states      []*optimizeSection
	omissions   []Omission
	markers     map[int]bool // section index -> render marker
	partialKeep map[int]int  // section index -> kept block count
	renderer    Renderer
	doc         *Document
	maxChars    int
	mode        string
}

func (DefaultOptimizer) Optimize(ctx context.Context, doc *Document, options OptimizeOptions) (*Optimized, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if doc == nil {
		return nil, fmt.Errorf("%w: nil document", ErrInvalidRequest)
	}
	if options.MaxChars <= 0 {
		return nil, fmt.Errorf("%w: max chars must be positive", ErrInvalidBudget)
	}
	if options.Renderer == nil {
		return nil, fmt.Errorf("%w: renderer is not configured", ErrInvalidRequest)
	}
	if options.Page < 0 {
		return nil, fmt.Errorf("%w: page must be zero or positive", ErrInvalidPage)
	}
	mode := options.Mode
	if mode == "" {
		mode = ModeMain
	}

	spans := documentSpans(doc)
	states := make([]*optimizeSection, len(spans))
	for index, span := range spans {
		states[index] = &optimizeSection{
			index:       index,
			title:       span.Section.Title,
			blocks:      span.Blocks,
			blockOffset: span.Section.StartBlock,
			keptBlocks:  -1,
			omissionIdx: -1,
		}
	}
	sectionsCopy := make([]Section, len(spans))
	for index, span := range spans {
		sectionsCopy[index] = span.Section
	}

	state := &optimizeState{
		spans:       spans,
		states:      states,
		markers:     map[int]bool{},
		partialKeep: map[int]int{},
		renderer:    options.Renderer,
		doc:         doc,
		maxChars:    options.MaxChars,
		mode:        mode,
	}
	// Start with parser-level omissions from the document.
	state.omissions = append(state.omissions, doc.Omissions...)

	// Validate explicit section filters.
	requested := map[string]bool{}
	for _, id := range options.Sections {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		found := false
		for _, span := range spans {
			if span.Section.ID == id {
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("%w: %s", ErrUnknownSection, id)
		}
		requested[id] = true
	}
	hasFilter := len(requested) > 0

	// Compute focused scores deterministically.
	var scores []int
	var queryMatched *bool
	if mode == ModeFocused {
		scores = make([]int, len(states))
		matched := false
		for index, stateSection := range states {
			score := scoreSection(options.Query, stateSection.title, stateSection.blocks)
			scores[index] = score
			stateSection.score = score
			if score > 0 && (!hasFilter || requested[spans[index].Section.ID]) {
				matched = true
			}
		}
		queryMatched = &matched
	}

	// Determine selection before budget fitting.
	selected := make([]bool, len(states))
	for index := range states {
		eligible := !hasFilter || requested[spans[index].Section.ID]
		switch mode {
		case ModeFocused:
			if eligible && scores[index] > 0 {
				selected[index] = true
			}
		default:
			selected[index] = eligible
		}
	}
	if mode == ModeFocused {
		// Retain the preceding section as context for a matched section when
		// it is eligible and not already selected.
		contextSelected := make([]bool, len(selected))
		for index := range selected {
			if selected[index] && index > 0 && !selected[index-1] {
				if !hasFilter || requested[spans[index-1].Section.ID] {
					contextSelected[index-1] = true
				}
			}
		}
		for index := range selected {
			if contextSelected[index] {
				selected[index] = true
			}
		}
	}
	for index, stateSection := range states {
		stateSection.selected = selected[index]
		if !selected[index] {
			reason := OmitSectionFilter
			marker := false
			if mode == ModeFocused && (!hasFilter || requested[spans[index].Section.ID]) {
				reason = OmitFocused
				marker = true
			}
			sectionsCopy[index].Omitted = true
			state.omissions = append(state.omissions, Omission{
				SectionID: stateSection.titleID(spans[index]),
				Title:     stateSection.title,
				Reason:    reason,
				Chars:     sectionRuneCount(stateSection.blocks),
				Marker:    marker,
			})
			state.markers[index] = marker
		}
	}

	if options.Page > 0 {
		return state.optimizePaged(ctx, options.Page, sectionsCopy, queryMatched)
	}
	content, err := state.budgetedContent(ctx, sectionsCopy)
	if err != nil {
		return nil, err
	}
	blocksIncluded := 0
	for _, stateSection := range states {
		if stateSection.selected {
			kept := len(stateSection.blocks)
			if limit, ok := state.partialKeep[stateSection.index]; ok && limit >= 0 && limit < kept {
				kept = limit
			}
			blocksIncluded += kept
		}
	}
	omitted := false
	for _, section := range sectionsCopy {
		if section.Omitted {
			omitted = true
			break
		}
	}
	if !omitted {
		for _, omission := range state.omissions {
			if omission.Partial || omission.Reason == OmitBudget || omission.Reason == OmitFocused || omission.Reason == OmitParserBound {
				omitted = true
				break
			}
		}
	}
	return &Optimized{
		Content:           content,
		Sections:          sectionsCopy,
		Omissions:         state.omissions,
		Omitted:           omitted,
		QueryMatched:      queryMatched,
		BlocksIncluded:    blocksIncluded,
		TruncatedByBudget: hasBudgetOmission(state.omissions),
	}, nil
}

func (s *optimizeSection) titleID(span sectionSpan) string {
	return span.Section.ID
}

func hasBudgetOmission(omissions []Omission) bool {
	for _, omission := range omissions {
		if omission.Reason == OmitBudget {
			return true
		}
	}
	return false
}

func (s *optimizeState) blocksForRender() ([]Block, error) {
	var blocks []Block
	for _, section := range s.states {
		if section.selected {
			sectionBlocks := section.blocks
			if s.mode == ModeFocused && section.score == 0 {
				// Context section: include its content unchanged.
			}
			sectionBlocks = s.applyPartialKeep(section, sectionBlocks)
			blocks = append(blocks, sectionBlocks...)
			if keep, ok := s.partialKeep[section.index]; ok && keep < len(section.blocks) {
				marker := s.markerForPartial(section, keep)
				if marker != "" {
					blocks = append(blocks, Block{Type: BlockOmission, Text: marker})
				}
			}
			continue
		}
		if s.markers[section.index] {
			if marker := s.markerForOmitted(section); marker != "" {
				blocks = append(blocks, Block{Type: BlockOmission, Text: marker})
			}
		}
	}
	return blocks, nil
}

func (s *optimizeState) applyPartialKeep(section *optimizeSection, blocks []Block) []Block {
	keep, ok := s.partialKeep[section.index]
	if !ok || keep >= len(blocks) {
		return blocks
	}
	if keep < 0 {
		keep = 0
	}
	return blocks[:keep]
}

func (s *optimizeState) markerForOmitted(section *optimizeSection) string {
	for _, omission := range s.omissions {
		if omission.SectionID == s.spans[section.index].Section.ID && omission.Marker && !omission.Partial {
			return omissionMarkerText(omission)
		}
	}
	// Fall back to the section metadata if no omission entry was found.
	return omissionMarkerText(Omission{
		SectionID: s.spans[section.index].Section.ID,
		Title:     section.title,
		Reason:    OmitBudget,
		Chars:     sectionRuneCount(section.blocks),
	})
}

func (s *optimizeState) markerForPartial(section *optimizeSection, kept int) string {
	for _, omission := range s.omissions {
		if omission.SectionID == s.spans[section.index].Section.ID && omission.Marker && omission.Partial {
			return omissionMarkerText(omission)
		}
	}
	keptChars := 0
	if kept > 0 && kept <= len(section.blocks) {
		keptChars = sectionRuneCount(section.blocks[:kept])
	}
	omittedChars := sectionRuneCount(section.blocks) - keptChars
	return omissionMarkerText(Omission{
		SectionID: s.spans[section.index].Section.ID,
		Title:     section.title,
		Reason:    OmitBudget,
		Chars:     omittedChars,
		Partial:   true,
	})
}

func omissionMarkerText(omission Omission) string {
	title := omission.Title
	if title == "" {
		title = "section"
	}
	if omission.Partial {
		if omission.Chars > 0 {
			return fmt.Sprintf("[... partial content omitted from %q (%s, %d characters) ...]", title, omission.Reason, omission.Chars)
		}
		return fmt.Sprintf("[... partial content omitted from %q (%s) ...]", title, omission.Reason)
	}
	if omission.Chars > 0 {
		return fmt.Sprintf("[... section omitted: %q (%s, %d characters) ...]", title, omission.Reason, omission.Chars)
	}
	return fmt.Sprintf("[... section omitted: %q (%s) ...]", title, omission.Reason)
}

func (s *optimizeState) renderBlocks(ctx context.Context, blocks []Block) (string, error) {
	return s.renderer.Render(ctx, RenderInput{
		Document: s.doc,
		Blocks:   blocks,
		Sections: nil,
	})
}

func (s *optimizeState) budgetedContent(ctx context.Context, sectionsCopy []Section) (string, error) {
	blocks, err := s.blocksForRender()
	if err != nil {
		return "", err
	}
	content, err := s.renderBlocks(ctx, blocks)
	if err != nil {
		return "", err
	}
	if runeLen(content) <= s.maxChars {
		return content, nil
	}

	selectedOrder := make([]*optimizeSection, 0)
	for _, section := range s.states {
		if section.selected {
			selectedOrder = append(selectedOrder, section)
		}
	}
	if len(selectedOrder) == 0 {
		// Only omission markers remain; trim compactly to the character budget.
		return s.fitContent(ctx, blocks, content)
	}

	// Phase 1: drop selected sections by relevance/position until one remains
	// or the content fits.
	for len(selectedOrder) > 1 {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		var drop *optimizeSection
		if s.mode == ModeFocused {
			// Drop the lowest-scoring section; ties drop the later section.
			for _, candidate := range selectedOrder {
				if drop == nil || candidate.score < drop.score || (candidate.score == drop.score && candidate.index > drop.index) {
					drop = candidate
				}
			}
		} else {
			drop = selectedOrder[len(selectedOrder)-1]
		}
		s.dropSection(drop, sectionsCopy)
		selectedOrder = removeOptimizeSection(selectedOrder, drop)
		blocks, _ = s.blocksForRender()
		content, err = s.renderBlocks(ctx, blocks)
		if err != nil {
			return "", err
		}
		if runeLen(content) <= s.maxChars {
			return content, nil
		}
	}

	// Phase 2: one selected section remains and is still too large. Fit whole
	// blocks from the start of a section, marking the omitted remainder.
	remaining := selectedOrder[0]
	keep := len(remaining.blocks)
	for keep > 0 {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		keep--
		s.setPartial(remaining, keep, sectionsCopy)
		blocks, _ = s.blocksForRender()
		content, err = s.renderBlocks(ctx, blocks)
		if err != nil {
			return "", err
		}
		if runeLen(content) <= s.maxChars {
			return content, nil
		}
	}
	// Even omission markers may exceed a very small budget; ensure the
	// configured budget is never exceeded and record the fact.
	blocks, _ = s.blocksForRender()
	content, err = s.renderBlocks(ctx, blocks)
	if err != nil {
		return "", err
	}
	if runeLen(content) > s.maxChars {
		return s.fitContent(ctx, blocks, content)
	}
	return content, nil
}

func removeOptimizeSection(list []*optimizeSection, target *optimizeSection) []*optimizeSection {
	result := make([]*optimizeSection, 0, len(list))
	for _, item := range list {
		if item != target {
			result = append(result, item)
		}
	}
	return result
}

func (s *optimizeState) dropSection(section *optimizeSection, sectionsCopy []Section) {
	section.selected = false
	span := s.spans[section.index]
	sectionsCopy[section.index].Omitted = true
	s.markers[section.index] = true
	// Replace any focused/context omission record if one exists.
	for i := range s.omissions {
		if s.omissions[i].SectionID == span.Section.ID && s.omissions[i].Marker && !s.omissions[i].Partial {
			s.omissions[i].Reason = OmitBudget
			return
		}
	}
	s.omissions = append(s.omissions, Omission{
		SectionID: span.Section.ID,
		Title:     section.title,
		Reason:    OmitBudget,
		Chars:     sectionRuneCount(section.blocks),
		Marker:    true,
	})
}

func (s *optimizeState) setPartial(section *optimizeSection, keep int, sectionsCopy []Section) {
	if keep < 0 {
		keep = 0
	}
	if keep >= len(section.blocks) {
		delete(s.partialKeep, section.index)
		return
	}
	s.partialKeep[section.index] = keep
	sectionsCopy[section.index].Omitted = true
	keptChars := 0
	if keep > 0 {
		keptChars = sectionRuneCount(section.blocks[:keep])
	}
	omittedChars := sectionRuneCount(section.blocks) - keptChars
	span := s.spans[section.index]
	for i := range s.omissions {
		if s.omissions[i].SectionID == span.Section.ID && s.omissions[i].Marker && s.omissions[i].Partial {
			s.omissions[i].Chars = omittedChars
			s.omissions[i].Reason = OmitBudget
			return
		}
	}
	s.omissions = append(s.omissions, Omission{
		SectionID: span.Section.ID,
		Title:     section.title,
		Reason:    OmitBudget,
		Chars:     omittedChars,
		Partial:   true,
		Marker:    true,
	})
}

func (s *optimizeState) fitContent(ctx context.Context, blocks []Block, content string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if runeLen(content) <= s.maxChars {
		return content, nil
	}
	over := runeLen(content) - s.maxChars
	format := ""
	if s.renderer != nil {
		format = s.renderer.Format()
	}
	switch format {
	case FormatJSON:
		// Never truncate serialized JSON into an invalid document. Emit a
		// minimal still-valid object if it fits, otherwise reject the budget.
		const minimal = `{"content":""}`
		if runeLen(minimal) <= s.maxChars {
			s.omissions = append(s.omissions, Omission{Reason: OmitBudget, Partial: true, Chars: over, Marker: true})
			return minimal, nil
		}
		return "", fmt.Errorf("%w: JSON format overhead exceeds max chars %d", ErrInvalidBudget, s.maxChars)
	case FormatHTML:
		// Empty HTML is valid markup; truncated tags are not. If even the
		// empty output cannot fit (non-positive budget already validated),
		// report the budget as infeasible.
		if s.maxChars <= 0 {
			return "", fmt.Errorf("%w: HTML format overhead exceeds max chars %d", ErrInvalidBudget, s.maxChars)
		}
		s.omissions = append(s.omissions, Omission{Reason: OmitBudget, Partial: true, Chars: over, Marker: true})
		return "", nil
	}
	s.omissions = append(s.omissions, Omission{
		Reason:  OmitBudget,
		Partial: true,
		Chars:   over,
		Marker:  true,
	})
	const marker = "[... content omitted ...]"
	if runeLen(marker) >= s.maxChars {
		return truncateRunes(marker, s.maxChars), nil
	}
	return truncateRunes(content, s.maxChars-runeLen(marker)) + marker, nil
}

// optimizePaged produces character-bounded pages from the selected sections.
func (s *optimizeState) optimizePaged(ctx context.Context, page int, sectionsCopy []Section, queryMatched *bool) (*Optimized, error) {
	const maxPaginationPages = 1000
	blocks, err := s.blocksForRender()
	if err != nil {
		return nil, err
	}
	var pages [][]Block
	var current []Block
	flush := func() {
		if len(current) == 0 {
			return
		}
		pages = append(pages, current)
		current = nil
	}
	work := append([]Block{}, blocks...)
	for len(work) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(pages) >= maxPaginationPages {
			s.omissions = append(s.omissions, Omission{
				Reason:  OmitParserBound,
				Partial: true,
				Marker:  true,
			})
			break
		}
		block := work[0]
		work = work[1:]
		candidate := append(append([]Block{}, current...), block)
		content, renderErr := s.renderBlocks(ctx, candidate)
		if renderErr != nil {
			return nil, renderErr
		}
		if runeLen(content) <= s.maxChars {
			current = candidate
			continue
		}
		if len(current) > 0 {
			flush()
			work = append([]Block{block}, work...)
			continue
		}
		// A single block does not fit an empty page. Split it into pieces.
		prefix, remainder, ok, splitErr := s.splitBlock(ctx, block)
		if splitErr != nil {
			return nil, splitErr
		}
		if !ok {
			return nil, fmt.Errorf("%w: format overhead exceeds max chars %d", ErrInvalidBudget, s.maxChars)
		}
		current = []Block{prefix}
		flush()
		if remainder != nil {
			// The page cap is checked again at the top of the loop.
			work = append([]Block{*remainder}, work...)
		}
	}
	flush()
	if len(pages) == 0 {
		// Empty document still returns one empty page for Page=1.
		content, renderErr := s.renderBlocks(ctx, nil)
		if renderErr != nil {
			return nil, renderErr
		}
		if runeLen(content) > s.maxChars {
			return nil, fmt.Errorf("%w: format overhead exceeds max chars %d", ErrInvalidBudget, s.maxChars)
		}
		pages = [][]Block{{}}
	}
	totalPages := len(pages)
	if page > totalPages {
		return nil, fmt.Errorf("%w: page %d exceeds total pages %d", ErrInvalidPage, page, totalPages)
	}
	content, err := s.renderBlocks(ctx, pages[page-1])
	if err != nil {
		return nil, err
	}
	if runeLen(content) > s.maxChars {
		content, err = s.fitContent(ctx, pages[page-1], content)
		if err != nil {
			return nil, err
		}
	}
	omitted := false
	for _, section := range sectionsCopy {
		if section.Omitted {
			omitted = true
			break
		}
	}
	if len(s.omissions) > 0 {
		omitted = true
	}
	return &Optimized{
		Content:        content,
		Sections:       sectionsCopy,
		Omissions:      s.omissions,
		Omitted:        omitted,
		Page:           page,
		TotalPages:     totalPages,
		BlocksIncluded: len(pages[page-1]),
		QueryMatched:   queryMatched,
	}, nil
}

// splitBlock returns a prefix block that renders within the empty-page budget
// and a remainder block (nil if the whole block fit or was not splittable).
func (s *optimizeState) splitBlock(ctx context.Context, block Block) (Block, *Block, bool, error) {
	fits := func(candidate Block) (bool, error) {
		content, err := s.renderBlocks(ctx, []Block{candidate})
		if err != nil {
			return false, err
		}
		return runeLen(content) <= s.maxChars, nil
	}
	switch block.Type {
	case BlockParagraph, BlockHeading, BlockQuote, BlockCode:
		return s.splitTextBlock(ctx, block, fits)
	case BlockList:
		if len(block.Items) > 1 {
			for count := len(block.Items) - 1; count >= 1; count-- {
				prefix := block
				prefix.Items = block.Items[:count]
				ok, err := fits(prefix)
				if err != nil {
					return Block{}, nil, false, err
				}
				if ok {
					remainder := block
					remainder.Items = block.Items[count:]
					return prefix, &remainder, true, nil
				}
			}
		}
		if len(block.Items) == 1 {
			item := block.Items[0]
			prefix, remainderText, ok, err := s.splitTextValue(ctx, item.Text, func(text string) (bool, error) {
				candidate := block
				candidate.Items = []ListItem{{Text: text}}
				return fits(candidate)
			})
			if err != nil || !ok {
				return Block{}, nil, ok, err
			}
			prefixBlock := block
			prefixBlock.Items = []ListItem{{Text: prefix}}
			if remainderText == "" && len(item.Children) == 0 {
				return prefixBlock, nil, true, nil
			}
			remainderBlock := block
			remainderBlock.Items = []ListItem{{Text: remainderText, Children: item.Children}}
			return prefixBlock, &remainderBlock, true, nil
		}
		return Block{}, nil, false, nil
	case BlockTable:
		if len(block.Rows) > 1 {
			header := block.Rows[0]
			for count := len(block.Rows) - 1; count >= 1; count-- {
				prefix := block
				prefix.Rows = block.Rows[:count]
				ok, err := fits(prefix)
				if err != nil {
					return Block{}, nil, false, err
				}
				if ok {
					remainder := block
					remainder.Rows = block.Rows[count:]
					if block.Header && len(header) > 0 {
						remainder.Rows = append([][]string{header}, remainder.Rows...)
					}
					return prefix, &remainder, true, nil
				}
			}
		}
		// A single oversized row: preserve cell text as a splittable paragraph.
		var cells []string
		for _, row := range block.Rows {
			for _, cell := range row {
				if strings.TrimSpace(cell) != "" {
					cells = append(cells, cell)
				}
			}
		}
		text := strings.Join(cells, " | ")
		if text == "" {
			return Block{}, nil, false, nil
		}
		return s.splitTextBlock(ctx, Block{Type: BlockParagraph, Text: text}, fits)
	case BlockImage:
		// Preserve alt/URL metadata if it fits; otherwise mark omission.
		ok, err := fits(block)
		if err != nil {
			return Block{}, nil, false, err
		}
		if ok {
			return block, nil, true, nil
		}
		omission := Block{Type: BlockOmission, Text: omissionMarkerText(Omission{Title: firstNonEmpty(block.Alt, block.Title, "image"), Reason: OmitBudget, Partial: true})}
		ok, err = fits(omission)
		if err != nil || !ok {
			return Block{}, nil, false, err
		}
		s.omissions = append(s.omissions, Omission{Title: firstNonEmpty(block.Alt, block.Title), Reason: OmitBudget, Partial: true, Marker: true})
		return omission, nil, true, nil
	default:
		ok, err := fits(block)
		if err != nil {
			return Block{}, nil, false, err
		}
		if ok {
			return block, nil, true, nil
		}
		return s.splitTextBlock(ctx, block, fits)
	}
}

func (s *optimizeState) splitTextBlock(ctx context.Context, block Block, fits func(Block) (bool, error)) (Block, *Block, bool, error) {
	prefixText, remainderText, ok, err := s.splitTextValue(ctx, block.Text, func(text string) (bool, error) {
		candidate := block
		candidate.Text = text
		return fits(candidate)
	})
	if err != nil || !ok {
		return Block{}, nil, ok, err
	}
	prefix := block
	prefix.Text = prefixText
	if remainderText == "" {
		return prefix, nil, true, nil
	}
	remainder := block
	remainder.Text = remainderText
	return prefix, &remainder, true, nil
}

// splitTextValue finds the longest prefix (in runes) accepted by fits, using
// binary search over rune boundaries.
func (s *optimizeState) splitTextValue(ctx context.Context, text string, fits func(string) (bool, error)) (string, string, bool, error) {
	total := runeLen(text)
	if total == 0 {
		return "", "", false, nil
	}
	// Check one rune first; if even that cannot fit, there is no feasible
	// piece (the block wrapper itself exceeds the budget).
	firstRune, _ := takeRunes(text, 1)
	ok, err := fits(firstRune)
	if err != nil {
		return "", "", false, err
	}
	if !ok {
		return "", "", false, nil
	}
	low, high := 1, total
	best := 1
	for low <= high {
		if err := ctx.Err(); err != nil {
			return "", "", false, err
		}
		mid := (low + high) / 2
		prefix, _ := takeRunes(text, mid)
		ok, err := fits(prefix)
		if err != nil {
			return "", "", false, err
		}
		if ok {
			best = mid
			low = mid + 1
		} else {
			high = mid - 1
		}
	}
	prefix, remainder := takeRunes(text, best)
	return prefix, remainder, true, nil
}

// scoreSection computes deterministic query relevance for a section without
// rewriting the query or source text.
func scoreSection(query, title string, blocks []Block) int {
	tokens := queryTokens(query)
	if len(tokens) == 0 {
		return 0
	}
	titleLower := strings.ToLower(title)
	var body strings.Builder
	body.WriteString(titleLower)
	body.WriteByte('\n')
	for _, block := range blocks {
		body.WriteString(strings.ToLower(blockSearchText(block)))
		body.WriteByte('\n')
	}
	bodyLower := body.String()
	score := 0
	for _, token := range tokens {
		titleCount := strings.Count(titleLower, token)
		bodyCount := strings.Count(bodyLower, token)
		if bodyCount > 10 {
			bodyCount = 10
		}
		if bodyCount > 0 {
			score += bodyCount
		}
		if titleCount > 0 {
			score += 4
		}
	}
	trimmedQuery := strings.ToLower(strings.TrimSpace(query))
	if trimmedQuery != "" && strings.Contains(bodyLower, trimmedQuery) {
		score += 5
	}
	return score
}

func queryTokens(query string) []string {
	var tokens []string
	seen := map[string]bool{}
	var current strings.Builder
	flush := func() {
		if current.Len() == 0 {
			return
		}
		token := current.String()
		current.Reset()
		if !seen[token] {
			seen[token] = true
			tokens = append(tokens, token)
		}
	}
	for _, r := range strings.ToLower(query) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' {
			current.WriteRune(r)
			continue
		}
		flush()
	}
	flush()
	sort.Strings(tokens)
	return tokens
}
