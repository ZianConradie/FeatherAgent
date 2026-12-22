package extract

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/ledongthuc/pdf"
)

const (
	maxPDFPages = 500
	maxPDFChars = 2_000_000
)

// PDFParser converts PDF text into structured paragraph blocks. Page and
// character limits apply to extracted output, not the library's decoding.
type PDFParser struct{}

// pdfContextReader stops further source reads after cancellation. It cannot
// interrupt work on already decoded data inside the PDF library.
type pdfContextReader struct {
	ctx context.Context
	src io.ReaderAt
}

func (r pdfContextReader) ReadAt(p []byte, off int64) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.ReadAt(p, off)
}

// Formats implements FormatParser.
func (PDFParser) Formats() []string { return []string{InputPDF} }

// Parse implements FormatParser.
func (PDFParser) Parse(ctx context.Context, input ParseInput) (parsed *Parsed, err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			parsed = nil
			err = fmt.Errorf("%w: PDF parser rejected malformed document: %v", ErrParse, recovered)
		}
	}()

	reader, err := pdf.NewReader(pdfContextReader{ctx: ctx, src: bytes.NewReader(input.Body)}, int64(len(input.Body)))
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("%w: PDF: %v", ErrParse, err)
	}
	pageCount := reader.NumPage()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if pageCount < 0 {
		return nil, fmt.Errorf("%w: PDF reports invalid page count", ErrParse)
	}
	limitPages := pageCount
	truncatedPages := false
	if limitPages > maxPDFPages {
		limitPages = maxPDFPages
		truncatedPages = true
	}

	type extractedPage struct {
		number int
		text   string
	}
	var pages []extractedPage
	var failedPages []int
	title := ""
	totalChars := 0
	truncatedChars := false
	for page := 1; page <= limitPages; page++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		text, pageErr := pdfPageText(ctx, reader.Page(page))
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if pageErr != nil {
			// A single malformed page should not discard readable pages.
			failedPages = append(failedPages, page)
			continue
		}
		text = normalizePDFText(text)
		if text == "" {
			continue
		}
		if title == "" {
			for _, line := range strings.Split(text, "\n") {
				candidate := strings.TrimSpace(line)
				if candidate != "" {
					if runeLen(candidate) <= 160 {
						title = candidate
					}
					break
				}
			}
		}
		if totalChars+runeLen(text) > maxPDFChars {
			remaining := maxPDFChars - totalChars
			if remaining > 0 {
				text = truncateRunes(text, remaining)
				pages = append(pages, extractedPage{page, text})
				totalChars += remaining
			}
			truncatedChars = true
			break
		}
		pages = append(pages, extractedPage{page, text})
		totalChars += runeLen(text)
	}

	var blocks []Block
	var omissions []Omission
	for index, page := range pages {
		pageBlocks := splitPDFPageBlocks(page.text)
		if index > 0 && len(pageBlocks) > 0 {
			// Page boundaries are structural, not invented wording.
			blocks = append(blocks, Block{Type: BlockHeading, Level: 2, Text: fmt.Sprintf("Page %d", page.number)})
		}
		blocks = append(blocks, pageBlocks...)
	}
	if truncatedPages {
		blocks = append(blocks, Block{Type: BlockOmission, Text: fmt.Sprintf("[... content omitted: PDF page limit %d (%d pages total) ...]", maxPDFPages, pageCount)})
		omissions = append(omissions, Omission{Reason: OmitParserBound, Partial: true, Chars: maxPDFPages, Marker: true})
	}
	if truncatedChars {
		blocks = append(blocks, Block{Type: BlockOmission, Text: fmt.Sprintf("[... content omitted: PDF text character limit %d ...]", maxPDFChars)})
		omissions = append(omissions, Omission{Reason: OmitParserBound, Partial: true, Chars: totalChars, Marker: true})
	}
	if strings.TrimSpace(title) == "" {
		title = titleFromURL(input.FinalURL, input.SourceURL, "PDF Document")
	}
	var warnings []string
	if len(failedPages) > 0 {
		warnings = append(warnings, fmt.Sprintf("PDF pages could not be read: %v", failedPages))
		blocks = append(blocks, Block{Type: BlockOmission, Text: "[... content omitted: unreadable PDF pages ...]"})
		omissions = append(omissions, Omission{Reason: OmitParserBound, Partial: true, Marker: true})
	}
	if truncatedPages || truncatedChars {
		warnings = append(warnings, "PDF extraction reached configured parser limits")
	}
	return &Parsed{
		Format:       InputPDF,
		Blocks:       blocks,
		Title:        title,
		Warnings:     warnings,
		Omissions:    omissions,
		OriginalSize: len(input.Body),
	}, nil
}

// pdfPageText reconstructs readable lines from positioned text runs.
// Content decodes synchronously inside the dependency before we can check
// its size or cancellation.
func pdfPageText(ctx context.Context, page pdf.Page) (text string, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			text = ""
			err = fmt.Errorf("PDF page content rejected: %v", recovered)
		}
	}()
	content := page.Content()
	return reconstructPDFText(ctx, content.Text)
}

func reconstructPDFText(ctx context.Context, text []pdf.Text) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	// Each run carries at least one character. Bound our additional copies
	// and sorting work after the dependency has returned.
	if len(text) > maxPDFChars {
		return "", fmt.Errorf("PDF page exceeds text run limit")
	}
	type pdfRun struct {
		x, y  float64
		w     float64
		size  float64
		value string
	}
	var runs []pdfRun
	for i, item := range text {
		if i&1023 == 0 && ctx.Err() != nil {
			return "", ctx.Err()
		}
		if item.S == "" {
			continue
		}
		runs = append(runs, pdfRun{x: item.X, y: item.Y, w: item.W, size: item.FontSize, value: item.S})
	}
	if len(runs) == 0 {
		return "", nil
	}
	// Group text fragments on the same baseline (top to bottom, left to right).
	sort.SliceStable(runs, func(i, j int) bool {
		if runs[i].y != runs[j].y {
			return runs[i].y > runs[j].y
		}
		return runs[i].x < runs[j].x
	})
	type pdfLine struct {
		y     float64
		size  float64
		parts []pdfRun
	}
	var lines []pdfLine
	for index, run := range runs {
		if index&1023 == 0 && ctx.Err() != nil {
			return "", ctx.Err()
		}
		tolerance := 2.0
		if run.size > 0 {
			tolerance = run.size * 0.35
		}
		if tolerance < 1.0 {
			tolerance = 1.0
		}
		// Lines are in descending baseline order. Find the first matching
		// line without scanning all preceding lines for every run.
		i := sort.Search(len(lines), func(i int) bool { return lines[i].y-run.y <= tolerance })
		if i < len(lines) && lines[i].y-run.y >= -tolerance {
			lines[i].parts = append(lines[i].parts, run)
		} else {
			lines = append(lines, pdfLine{y: run.y, size: run.size, parts: []pdfRun{run}})
		}
	}
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].y > lines[j].y })
	rendered := make([]string, 0, len(lines))
	for i, line := range lines {
		if i&1023 == 0 && ctx.Err() != nil {
			return "", ctx.Err()
		}
		sort.SliceStable(line.parts, func(i, j int) bool { return line.parts[i].x < line.parts[j].x })
		var builder strings.Builder
		previousEnd := 0.0
		for index, part := range line.parts {
			value := strings.ReplaceAll(part.value, "\n", " ")
			if strings.TrimSpace(value) == "" && index == 0 {
				previousEnd = part.x + part.w
				continue
			}
			if builder.Len() > 0 {
				gap := part.x - previousEnd
				threshold := 0.6
				if part.size > 0 {
					threshold = part.size * 0.18
				}
				if gap > threshold && !strings.HasSuffix(builder.String(), " ") && !strings.HasPrefix(value, " ") {
					builder.WriteByte(' ')
				}
			}
			builder.WriteString(value)
			previousEnd = part.x + part.w
			if part.w <= 0 {
				previousEnd = part.x + float64(runeLen(value))*part.size*0.5
			}
		}
		if trimmed := strings.TrimSpace(builder.String()); trimmed != "" {
			rendered = append(rendered, trimmed)
		}
	}
	if len(rendered) == 0 {
		return "", nil
	}
	// Estimate the typical baseline gap to detect paragraph breaks. Lines
	// separated by clearly larger vertical space become blank-line breaks.
	var gaps []float64
	for i := 1; i < len(lines); i++ {
		if gap := lines[i-1].y - lines[i].y; gap > 0 {
			gaps = append(gaps, gap)
		}
	}
	typical := 0.0
	if len(gaps) > 0 {
		sorted := append([]float64(nil), gaps...)
		sort.Float64s(sorted)
		typical = sorted[len(sorted)/2]
	}
	var b strings.Builder
	for i, line := range rendered {
		if i > 0 {
			b.WriteByte('\n')
			// Map rendered back to a vertical gap when line counts align; the
			// common case is one non-empty rendered line per grouped line.
			if i < len(lines) && typical > 0 {
				gap := lines[i-1].y - lines[i].y
				if gap > typical*1.5 && gap > 0 {
					b.WriteByte('\n')
				}
			}
		}
		b.WriteString(line)
	}
	return b.String(), nil
}

func normalizePDFText(value string) string {
	value = strings.ReplaceAll(value, "\r\n", "\n")
	value = strings.ReplaceAll(value, "\r", "\n")
	value = strings.ReplaceAll(value, "\x00", "")
	value = strings.ReplaceAll(value, "\uFFFD", "")
	return value
}

func splitPDFPageBlocks(text string) []Block {
	lines := strings.Split(text, "\n")
	var blocks []Block
	var paragraph []string
	flush := func() {
		if len(paragraph) == 0 {
			return
		}
		joined := strings.Join(paragraph, " ")
		paragraph = nil
		joined = strings.Join(strings.Fields(joined), " ")
		if joined != "" {
			blocks = append(blocks, Block{Type: BlockParagraph, Text: joined})
		}
	}
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			flush()
			continue
		}
		// Preserve paragraph-like breaks when a line ends a sentence or is
		// visibly separated; otherwise join wrapped lines.
		paragraph = append(paragraph, trimmed)
		if endsSentence(trimmed) && len(paragraph) >= 3 {
			flush()
		}
	}
	flush()
	return blocks
}

func endsSentence(line string) bool {
	if line == "" {
		return false
	}
	runes := []rune(line)
	switch runes[len(runes)-1] {
	case '.', '!', '?', '。', '！', '？', ':', '：':
		return true
	}
	return false
}
