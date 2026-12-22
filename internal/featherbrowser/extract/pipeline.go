package extract

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Pipeline wires the replaceable extraction stages together:
// fetch -> parse -> clean -> extract -> normalize -> optimize -> render.
type Pipeline struct {
	Fetcher         Fetcher
	Parsers         []FormatParser
	Cleaner         Cleaner
	Strategies      []Strategy
	Optimizer       Optimizer
	Renderers       map[string]Renderer
	DefaultFormat   string
	DefaultMaxChars int
	Now             func() time.Time
}

// NewPipeline creates a pipeline with the built-in stages and supplied
// fetcher/defaults. Tests may replace individual stage fields directly.
func NewPipeline(fetcher Fetcher, defaultFormat string, defaultMaxChars int) *Pipeline {
	if defaultFormat == "" {
		defaultFormat = FormatMarkdown
	}
	if defaultMaxChars <= 0 {
		defaultMaxChars = 12000
	}
	return &Pipeline{
		Fetcher:         fetcher,
		Parsers:         DefaultParsers(),
		Cleaner:         DefaultCleaner{},
		Strategies:      DefaultStrategies(),
		Optimizer:       DefaultOptimizer{},
		Renderers:       DefaultRenderers(),
		DefaultFormat:   defaultFormat,
		DefaultMaxChars: defaultMaxChars,
		Now:             time.Now,
	}
}

func (p *Pipeline) clock() time.Time {
	if p != nil && p.Now != nil {
		return p.Now().UTC()
	}
	return time.Now().UTC()
}

// Extract runs the staged extraction pipeline for one request.
func (p *Pipeline) Extract(ctx context.Context, request Request) (*Response, error) {
	if ctx == nil {
		return nil, fmt.Errorf("%w: nil context", ErrInvalidRequest)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p == nil || p.Fetcher == nil {
		return nil, fmt.Errorf("%w: fetcher is not configured", ErrInvalidRequest)
	}
	if strings.TrimSpace(request.URL) == "" {
		return nil, fmt.Errorf("%w: url is required", ErrInvalidRequest)
	}
	if err := p.validateFetchURL(request.URL); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidRequest, err)
	}
	if request.MaxChars < 0 {
		return nil, fmt.Errorf("%w: max chars must be positive", ErrInvalidBudget)
	}
	if request.Page < 0 {
		return nil, fmt.Errorf("%w: page must be zero or positive", ErrInvalidPage)
	}

	format := strings.TrimSpace(request.Format)
	if format == "" {
		format = p.DefaultFormat
	}
	if format == "" {
		format = FormatMarkdown
	}
	if !IsValidFormat(format) {
		return nil, fmt.Errorf("%w: %q", ErrInvalidFormat, format)
	}
	mode := strings.TrimSpace(request.Mode)
	if mode == "" {
		if strings.TrimSpace(request.Query) != "" {
			mode = ModeFocused
		} else {
			mode = ModeMain
		}
	}
	if !IsValidMode(mode) {
		return nil, fmt.Errorf("%w: %q", ErrInvalidMode, mode)
	}
	if mode == ModeFocused && strings.TrimSpace(request.Query) == "" {
		return nil, fmt.Errorf("%w: focused mode requires a non-empty query", ErrInvalidRequest)
	}
	maxChars := request.MaxChars
	if maxChars == 0 {
		maxChars = p.DefaultMaxChars
	}
	if maxChars <= 0 {
		maxChars = 12000
	}

	started := time.Now()
	fetched, err := p.Fetcher.Fetch(ctx, request.URL)
	if err != nil {
		return nil, err
	}
	if fetched == nil {
		return nil, fmt.Errorf("%w: fetcher returned no response", ErrInvalidRequest)
	}
	retrievedAt := p.clock()
	if !fetched.RetrievedAt.IsZero() {
		retrievedAt = fetched.RetrievedAt
	}
	finalURL := fetched.FinalURL
	if finalURL == "" {
		finalURL = request.URL
	}
	docURL := finalURL
	doc := &Document{
		ID:           documentID(docURL),
		Revision:     revisionID(fetched.Body),
		SourceURL:    request.URL,
		URL:          docURL,
		RetrievedAt:  retrievedAt,
		SourceFormat: detectFormat(ParseInput{SourceURL: request.URL, FinalURL: finalURL, MediaType: fetched.ContentType, Body: fetched.Body}),
	}

	if mode == ModeRaw {
		return p.rawResponse(ctx, doc, request, fetched, format, maxChars, retrievedAt, started)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	parsers := p.Parsers
	if parsers == nil {
		parsers = DefaultParsers()
	}
	parseStarted := time.Now()
	parsed, err := parseWith(parsers, doc.SourceFormat, ctx, ParseInput{
		SourceURL:   request.URL,
		FinalURL:    finalURL,
		MediaType:   fetched.ContentType,
		Body:        fetched.Body,
		RetrievedAt: retrievedAt,
	})
	if err != nil {
		return nil, err
	}
	parseDuration := time.Since(parseStarted)
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	cleaner := p.Cleaner
	if cleaner == nil {
		cleaner = DefaultCleaner{}
	}
	if err := cleaner.Clean(ctx, parsed, CleanOptions{
		Mode:              mode,
		IncludeComments:   request.IncludeComments,
		IncludeNavigation: request.IncludeNavigation,
	}); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	var blocks []Block
	strategyName := parsed.Format
	if parsed.HTML != nil {
		strategies := p.Strategies
		if strategies == nil {
			strategies = DefaultStrategies()
		}
		strategy := selectStrategy(strategies, parsed, mode)
		strategyName = strategy.Name()
		blocks, err = strategy.Extract(ctx, parsed, ExtractOptions{
			Mode:              mode,
			IncludeComments:   request.IncludeComments,
			IncludeNavigation: request.IncludeNavigation,
		})
		if err != nil {
			return nil, err
		}
	} else {
		blocks = parsed.Blocks
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	doc.Title = strings.TrimSpace(parsed.Title)
	if doc.Title == "" {
		doc.Title = titleFromURL(finalURL, request.URL, "")
	}
	doc.Author = strings.TrimSpace(parsed.Author)
	doc.PublishedAt = strings.TrimSpace(parsed.PublishedAt)
	doc.Strategy = strategyName
	doc.Blocks = blocks
	doc.Omissions = append([]Omission(nil), parsed.Omissions...)
	doc.Diagnostics.Warnings = append(doc.Diagnostics.Warnings, parsed.Warnings...)
	Normalize(doc)

	renderers := p.Renderers
	if renderers == nil {
		renderers = DefaultRenderers()
	}
	renderer, ok := renderers[format]
	if !ok || renderer == nil {
		return nil, fmt.Errorf("%w: no renderer for %q", ErrUnsupportedFormat, format)
	}
	optimizer := p.Optimizer
	if optimizer == nil {
		optimizer = DefaultOptimizer{}
	}
	optimized, err := optimizer.Optimize(ctx, doc, OptimizeOptions{
		Mode:     mode,
		Query:    request.Query,
		MaxChars: maxChars,
		Page:     request.Page,
		Sections: request.Sections,
		Renderer: renderer,
	})
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	response := &Response{
		URL:         request.URL,
		FinalURL:    finalURL,
		DocumentID:  doc.ID,
		Revision:    doc.Revision,
		CacheStatus: fetched.CacheStatus, Stale: fetched.Stale,
		Title:         doc.Title,
		Author:        doc.Author,
		PublishedAt:   doc.PublishedAt,
		RetrievedAt:   retrievedAt,
		SourceFormat:  doc.SourceFormat,
		Format:        format,
		Mode:          mode,
		Content:       optimized.Content,
		Omitted:       optimized.Omitted,
		Omissions:     optimized.Omissions,
		Sections:      optimized.Sections,
		Page:          optimized.Page,
		TotalPages:    optimized.TotalPages,
		CharacterSize: runeLen(optimized.Content),
	}
	if request.Diagnostics {
		sectionsIncluded := 0
		sectionsOmitted := 0
		for _, section := range optimized.Sections {
			if section.Omitted {
				sectionsOmitted++
			} else {
				sectionsIncluded++
			}
		}
		response.Diagnostics = &Diagnostics{
			OriginalBytes:     len(fetched.Body),
			ExtractedChars:    sectionRuneCount(doc.Blocks),
			OutputChars:       response.CharacterSize,
			MaxChars:          maxChars,
			Method:            strategyName,
			SourceFormat:      doc.SourceFormat,
			BlocksTotal:       len(doc.Blocks),
			BlocksIncluded:    optimized.BlocksIncluded,
			SectionsTotal:     len(optimized.Sections),
			SectionsIncluded:  sectionsIncluded,
			SectionsOmitted:   sectionsOmitted,
			TruncatedByBudget: optimized.TruncatedByBudget,
			QueryMatched:      optimized.QueryMatched,
			BrowserUsed:       false,
			CacheHit:          fetched.CacheStatus == "hit" || fetched.CacheStatus == "validated" || fetched.CacheStatus == "offline",
			FetchDurationMS:   fetched.Duration.Milliseconds(),
			ParseDurationMS:   parseDuration.Milliseconds(),
			TotalDurationMS:   time.Since(started).Milliseconds(),
			Page:              optimized.Page,
			TotalPages:        optimized.TotalPages,
			Warnings:          doc.Diagnostics.Warnings,
		}
	}
	return response, nil
}

func (p *Pipeline) rawResponse(ctx context.Context, doc *Document, request Request, fetched *Fetched, format string, maxChars int, retrievedAt, started time.Time) (*Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	content, encoding := rawContent(fetched.Body, fetched.ContentType)
	response := &Response{
		URL:         request.URL,
		FinalURL:    doc.URL,
		DocumentID:  doc.ID,
		Revision:    doc.Revision,
		CacheStatus: fetched.CacheStatus, Stale: fetched.Stale,
		RetrievedAt:  retrievedAt,
		SourceFormat: doc.SourceFormat,
		Format:       format,
		Mode:         ModeRaw,
		Content:      content,
	}
	if runeLen(content) > maxChars {
		omitted := runeLen(content) - maxChars
		response.Omitted = true
		response.Omissions = append(response.Omissions, Omission{Reason: OmitBudget, Chars: omitted, Partial: true, Marker: true})
		marker := fmt.Sprintf("[... raw content truncated: %d characters omitted ...]", omitted)
		if runeLen(marker) >= maxChars {
			content = truncateRunes(marker, maxChars)
		} else {
			prefix := maxChars - runeLen(marker)
			content = truncateRunes(content, prefix) + marker
		}
		response.Content = content
	}
	response.CharacterSize = runeLen(response.Content)
	if request.Diagnostics {
		response.Diagnostics = &Diagnostics{
			OriginalBytes:     len(fetched.Body),
			ExtractedChars:    runeLen(rawContentForCount(fetched.Body, fetched.ContentType)),
			OutputChars:       response.CharacterSize,
			MaxChars:          maxChars,
			Method:            "raw",
			CacheHit:          fetched.CacheStatus == "hit" || fetched.CacheStatus == "validated" || fetched.CacheStatus == "offline",
			SourceFormat:      doc.SourceFormat,
			RawEncoding:       encoding,
			FetchDurationMS:   fetched.Duration.Milliseconds(),
			TotalDurationMS:   time.Since(started).Milliseconds(),
			TruncatedByBudget: response.Omitted,
		}
	}
	return response, nil
}

func rawContent(body []byte, contentType string) (string, string) {
	if isTextualContent(body, contentType) {
		return string(body), "utf-8"
	}
	return base64.StdEncoding.EncodeToString(body), "base64"
}

func rawContentForCount(body []byte, contentType string) string {
	content, _ := rawContent(body, contentType)
	return content
}

func isTextualContent(body []byte, contentType string) bool {
	if !utf8.Valid(body) {
		return false
	}
	for _, b := range body {
		if b == 0 {
			return false
		}
	}
	lowerType := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	if strings.HasPrefix(lowerType, "text/") {
		return true
	}
	switch lowerType {
	case "application/json", "application/xml", "application/javascript", "application/x-javascript",
		"application/x-www-form-urlencoded", "application/xhtml+xml", "application/rss+xml",
		"application/atom+xml", "image/svg+xml":
		return true
	}
	return true
}
