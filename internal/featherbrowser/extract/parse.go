package extract

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// ParseInput is the bounded source handed to a format parser.
type ParseInput struct {
	SourceURL   string
	FinalURL    string
	MediaType   string
	Body        []byte
	RetrievedAt time.Time
}

// Parsed is the output of a format parser before cleaning and extraction.
// HTML parsers populate HTML; other format parsers populate Blocks directly.
type Parsed struct {
	Format       string
	HTML         *HTMLDocument
	Blocks       []Block
	Title        string
	Author       string
	PublishedAt  string
	Metadata     map[string]string
	Warnings     []string
	Omissions    []Omission
	OriginalSize int
}

// FormatParser parses one or more input formats into the intermediate model.
type FormatParser interface {
	Formats() []string
	Parse(ctx context.Context, input ParseInput) (*Parsed, error)
}

// DefaultParsers returns the built-in format parsers.
func DefaultParsers() []FormatParser {
	return []FormatParser{
		HTMLParser{},
		TextParser{},
		MarkdownParser{},
		JSONParser{},
		XMLParser{},
		CSVParser{},
		PDFParser{},
		DOCXParser{},
		PPTXParser{},
	}
}

func parseWith(parsers []FormatParser, format string, ctx context.Context, input ParseInput) (*Parsed, error) {
	for _, parser := range parsers {
		for _, candidate := range parser.Formats() {
			if candidate == format {
				parsed, err := parser.Parse(ctx, input)
				if err != nil {
					return nil, err
				}
				if parsed == nil {
					return nil, fmt.Errorf("%w: parser returned no document", ErrParse)
				}
				if parsed.Format == "" {
					parsed.Format = format
				}
				parsed.OriginalSize = len(input.Body)
				return parsed, nil
			}
		}
	}
	return nil, fmt.Errorf("%w: %s", ErrUnsupportedFormat, format)
}

// CleanOptions controls the clean stage.
type CleanOptions struct {
	Mode              string
	IncludeComments   bool
	IncludeNavigation bool
}

// Cleaner removes noise from a parsed document before extraction.
type Cleaner interface {
	Clean(ctx context.Context, parsed *Parsed, options CleanOptions) error
}

// DefaultCleaner is the built-in HTML noise cleaner.
type DefaultCleaner struct{}

// Clean removes scripts, styles, hidden nodes, advertisements, cookie
// banners, navigation and repeated footers from the HTML tree.
func (DefaultCleaner) Clean(ctx context.Context, parsed *Parsed, options CleanOptions) error {
	if parsed == nil {
		return fmt.Errorf("%w: nil parsed document", ErrParse)
	}
	if parsed.HTML == nil || parsed.HTML.Root == nil {
		return nil
	}
	return cleanHTML(ctx, parsed.HTML.Root, options)
}

// ExtractOptions controls content extraction strategies.
type ExtractOptions struct {
	Mode              string
	IncludeComments   bool
	IncludeNavigation bool
}

// Strategy is an independently replaceable extraction strategy.
type Strategy interface {
	Name() string
	Score(parsed *Parsed) int
	Extract(ctx context.Context, parsed *Parsed, options ExtractOptions) ([]Block, error)
}

// DefaultStrategies returns the built-in HTML extraction strategies in
// deterministic tie-break order.
func DefaultStrategies() []Strategy {
	return []Strategy{
		ArticleStrategy{},
		DocsStrategy{},
		ForumStrategy{},
		FullStrategy{},
		GenericStrategy{},
	}
}

func selectStrategy(strategies []Strategy, parsed *Parsed, requestedMode string) Strategy {
	if len(strategies) == 0 {
		return GenericStrategy{}
	}
	if parsed == nil || parsed.HTML == nil {
		return GenericStrategy{}
	}
	if requestedMode == ModeFull {
		for _, strategy := range strategies {
			if strategy.Name() == "full" {
				return strategy
			}
		}
		return strategies[len(strategies)-1]
	}
	best := strategies[0]
	bestScore := best.Score(parsed)
	for _, strategy := range strategies[1:] {
		if strategy.Name() == "full" {
			continue
		}
		score := strategy.Score(parsed)
		if score > bestScore {
			best = strategy
			bestScore = score
		}
	}
	if bestScore <= 0 {
		for _, strategy := range strategies {
			if strategy.Name() == "generic" {
				return strategy
			}
		}
	}
	return best
}

// FetchError wraps a fetcher failure without losing sentinel causes.
func FetchError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrInvalidRequest) || errors.Is(err, ErrHTTPStatus) {
		return err
	}
	return err
}
