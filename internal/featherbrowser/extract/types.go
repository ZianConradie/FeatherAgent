package extract

import (
	"errors"
	"time"
)

// Extraction modes.
const (
	ModeRaw     = "raw"
	ModeFull    = "full"
	ModeMain    = "main"
	ModeFocused = "focused"
)

// Output formats.
const (
	FormatMarkdown = "markdown"
	FormatPlain    = "plain"
	FormatJSON     = "json"
	FormatHTML     = "html"
)

// Input document formats.
const (
	InputHTML     = "html"
	InputText     = "text"
	InputMarkdown = "markdown"
	InputJSON     = "json"
	InputXML      = "xml"
	InputPDF      = "pdf"
	InputCSV      = "csv"
	InputDOCX     = "docx"
	InputPPTX     = "pptx"
)

// Block types in the normalized document model.
const (
	BlockHeading   = "heading"
	BlockParagraph = "paragraph"
	BlockList      = "list"
	BlockTable     = "table"
	BlockCode      = "code"
	BlockQuote     = "quote"
	BlockImage     = "image"

	// BlockOmission is an internal marker block used to render explicit
	// omission notices. It is never produced by format parsers for source
	// content.
	BlockOmission = "omission"
)

// Omission reasons.
const (
	OmitBudget         = "budget"
	OmitFocused        = "not-relevant"
	OmitSectionFilter  = "section-not-requested"
	OmitBlockLimit     = "block-limit"
	OmitParserBound    = "parser-limit"
	OmitContentPartial = "partial-content"
)

// Sentinel extraction errors. Interface layers map these to stable
// machine-readable error codes.
var (
	ErrInvalidRequest    = errors.New("invalid extraction request")
	ErrInvalidMode       = errors.New("invalid extraction mode")
	ErrInvalidFormat     = errors.New("invalid output format")
	ErrInvalidBudget     = errors.New("invalid character budget")
	ErrUnsupportedFormat = errors.New("unsupported document format")
	ErrParse             = errors.New("unable to parse document")
	ErrUnknownSection    = errors.New("unknown section")
	ErrHTTPStatus        = errors.New("unexpected HTTP status")
	ErrInvalidPage       = errors.New("invalid page")
)

// HTTPStatusError reports a non-2xx response from extraction fetching.
type HTTPStatusError struct {
	StatusCode int
	Retryable  bool
}

func (e *HTTPStatusError) Error() string {
	return "HTTP status " + itoa(e.StatusCode)
}

// Unwrap allows errors.Is(err, ErrHTTPStatus).
func (e *HTTPStatusError) Unwrap() error { return ErrHTTPStatus }

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// Request is the typed extraction input shared by every interface.
type Request struct {
	URL string `json:"url"`
	// Private keeps this request and its result in client-local memory.
	Private bool `json:"private,omitempty"`
	// Authorization is sent only to the requested origin and is never serialized.
	Authorization     string   `json:"-"`
	Query             string   `json:"query,omitempty"`
	Format            string   `json:"format,omitempty"`
	Mode              string   `json:"mode,omitempty"`
	MaxChars          int      `json:"max_chars,omitempty"`
	Page              int      `json:"page,omitempty"`
	Sections          []string `json:"sections,omitempty"`
	IncludeComments   bool     `json:"include_comments,omitempty"`
	IncludeNavigation bool     `json:"include_navigation,omitempty"`
	Diagnostics       bool     `json:"diagnostics,omitempty"`
}

// ListItem is one list entry with optional nested entries.
type ListItem struct {
	Text     string     `json:"text"`
	Children []ListItem `json:"children,omitempty"`
}

// Block is a meaningful normalized document block.
type Block struct {
	Type     string     `json:"type"`
	Level    int        `json:"level,omitempty"`
	Text     string     `json:"text,omitempty"`
	Language string     `json:"language,omitempty"`
	Ordered  bool       `json:"ordered,omitempty"`
	Items    []ListItem `json:"items,omitempty"`
	Rows     [][]string `json:"rows,omitempty"`
	Header   bool       `json:"header,omitempty"`
	URL      string     `json:"url,omitempty"`
	Alt      string     `json:"alt,omitempty"`
	Title    string     `json:"title,omitempty"`
}

// StartBlock is inclusive and EndBlock is exclusive.
type Section struct {
	ID         string `json:"id"`
	Index      int    `json:"index"`
	Title      string `json:"title"`
	Level      int    `json:"level,omitempty"`
	StartBlock int    `json:"start_block"`
	EndBlock   int    `json:"end_block"`
	Chars      int    `json:"chars,omitempty"`
	Omitted    bool   `json:"omitted,omitempty"`
}

// Omission explicitly records content that was not included.
type Omission struct {
	SectionID string `json:"section_id,omitempty"`
	Title     string `json:"title,omitempty"`
	Reason    string `json:"reason"`
	Chars     int    `json:"chars,omitempty"`
	Partial   bool   `json:"partial,omitempty"`
	Marker    bool   `json:"-"`
}

// Diagnostics are optional extraction statistics. They are omitted from the
// default response unless requested.
type Diagnostics struct {
	OriginalBytes     int      `json:"original_bytes"`
	ExtractedChars    int      `json:"extracted_chars,omitempty"`
	OutputChars       int      `json:"output_chars"`
	MaxChars          int      `json:"max_chars"`
	Method            string   `json:"method"`
	SourceFormat      string   `json:"source_format"`
	BlocksTotal       int      `json:"blocks_total"`
	BlocksIncluded    int      `json:"blocks_included"`
	SectionsTotal     int      `json:"sections_total"`
	SectionsIncluded  int      `json:"sections_included"`
	SectionsOmitted   int      `json:"sections_omitted"`
	TruncatedByBudget bool     `json:"truncated_by_budget,omitempty"`
	QueryMatched      *bool    `json:"query_matched,omitempty"`
	BrowserUsed       bool     `json:"browser_used"`
	CacheHit          bool     `json:"cache_hit"`
	RawEncoding       string   `json:"raw_encoding,omitempty"`
	FetchDurationMS   int64    `json:"fetch_duration_ms,omitempty"`
	ParseDurationMS   int64    `json:"parse_duration_ms,omitempty"`
	TotalDurationMS   int64    `json:"total_duration_ms,omitempty"`
	Page              int      `json:"page,omitempty"`
	TotalPages        int      `json:"total_pages,omitempty"`
	Warnings          []string `json:"warnings,omitempty"`
}

// Response is the typed extraction output.
type Response struct {
	URL           string       `json:"url"`
	FinalURL      string       `json:"final_url,omitempty"`
	DocumentID    string       `json:"document_id"`
	Revision      string       `json:"revision"`
	CacheStatus   string       `json:"cache_status,omitempty"`
	Stale         bool         `json:"stale,omitempty"`
	StorageStatus string       `json:"storage_status,omitempty"`
	Title         string       `json:"title,omitempty"`
	Author        string       `json:"author,omitempty"`
	PublishedAt   string       `json:"published_at,omitempty"`
	RetrievedAt   time.Time    `json:"retrieved_at"`
	SourceFormat  string       `json:"source_format,omitempty"`
	Format        string       `json:"format"`
	Mode          string       `json:"mode"`
	Content       string       `json:"content"`
	Omitted       bool         `json:"omitted,omitempty"`
	Omissions     []Omission   `json:"omissions,omitempty"`
	Sections      []Section    `json:"sections,omitempty"`
	Page          int          `json:"page,omitempty"`
	TotalPages    int          `json:"total_pages,omitempty"`
	Diagnostics   *Diagnostics `json:"diagnostics,omitempty"`
	CharacterSize int          `json:"character_size"`
}

// Document is the normalized intermediate document used between stages.
type Document struct {
	ID           string
	Revision     string
	SourceURL    string
	URL          string
	Title        string
	Author       string
	PublishedAt  string
	RetrievedAt  time.Time
	SourceFormat string
	Strategy     string
	Blocks       []Block
	Sections     []Section
	Omissions    []Omission
	Diagnostics  Diagnostics
}

// IsValidMode reports whether mode is a supported extraction mode.
func IsValidMode(mode string) bool {
	switch mode {
	case ModeRaw, ModeFull, ModeMain, ModeFocused:
		return true
	default:
		return false
	}
}

// IsValidFormat reports whether format is a supported output format.
func IsValidFormat(format string) bool {
	switch format {
	case FormatMarkdown, FormatPlain, FormatJSON, FormatHTML:
		return true
	default:
		return false
	}
}
