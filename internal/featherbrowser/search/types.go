// Package search implements FeatherBrowser's search capability: independent
// provider adapters, adaptive provider selection, deterministic reciprocal rank
// fusion, URL canonical deduplication, category/depth controls and exact
// request-identity caching.
package search

import (
	"context"
	"errors"
	"time"

	"github.com/featheragent/featheragent/internal/featherbrowser/config"
)

// Search provider selection modes.
const (
	ModeAuto     = config.SearchModeAuto
	ModeSelected = config.SearchModeSelected
	ModeAll      = config.SearchModeAll
)

// Search categories.
const (
	CategoryGeneral       = config.CategoryGeneral
	CategoryNews          = config.CategoryNews
	CategoryCode          = config.CategoryCode
	CategoryRepositories  = config.CategoryRepositories
	CategoryDocs          = config.CategoryDocs
	CategoryDocumentation = config.CategoryDocumentation
	CategoryAcademic      = config.CategoryAcademic
	CategoryImages        = config.CategoryImages
	CategoryVideo         = config.CategoryVideo
)

// Cache status values exposed in search responses.
const (
	CacheStatusHit      = "hit"
	CacheStatusMiss     = "miss"
	CacheStatusBypass   = "bypass"
	CacheStatusDisabled = "disabled"
)

// Provider status values exposed in search responses.
const (
	ProviderStatusOK    = "ok"
	ProviderStatusError = "error"
)

// RRFConstant is the reciprocal rank fusion smoothing constant (k = 60).
const RRFConstant = 60.0

// MaxQueryRunes bounds the supplied query length in Unicode code points. The
// query itself is never rewritten or normalized.
const MaxQueryRunes = 4096

// Sentinel errors for search operations.
var (
	ErrInvalidSearch      = errors.New("invalid search request")
	ErrNoProvider         = errors.New("no search provider available")
	ErrAllProvidersFailed = errors.New("all search providers failed")
)

// ProviderError describes a classified provider failure without exposing
// credentials or request headers.
type ProviderError struct {
	Code      string
	Message   string
	Retryable bool
	Err       error
}

// Error implements the error interface.
func (e *ProviderError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message == "" {
		return e.Code
	}
	return e.Code + ": " + e.Message
}

// Unwrap exposes the underlying cause for errors.Is/errors.As.
func (e *ProviderError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// NewProviderError creates a classified provider failure.
func NewProviderError(code, message string, retryable bool, cause error) *ProviderError {
	return &ProviderError{Code: code, Message: message, Retryable: retryable, Err: cause}
}

// Provider is the independent search provider adapter contract. Implementations
// must honor context cancellation and preserve the supplied query verbatim.
type Provider interface {
	Name() string
	Categories() []string
	Search(ctx context.Context, request ProviderRequest) (ProviderResponse, error)
}

// ProviderRequest is the normalized request passed to a provider adapter. It
// contains the user query unchanged.
type ProviderRequest struct {
	Query      string
	Category   string
	Depth      string
	MaxResults int
}

// ProviderResult is one raw result returned by a provider, in provider rank
// order.
type ProviderResult struct {
	Title       string
	URL         string
	Description string
}

// ProviderResponse is the raw response from one provider.
type ProviderResponse struct {
	Results []ProviderResult
}

// Request is the typed search input shared by every interface.
type Request struct {
	Query        string   `json:"query"`
	Mode         string   `json:"mode,omitempty"`
	Providers    []string `json:"providers,omitempty"`
	Category     string   `json:"category,omitempty"`
	Depth        string   `json:"depth,omitempty"`
	MaxResults   int      `json:"max_results,omitempty"`
	ForceRefresh bool     `json:"force_refresh,omitempty"`
}

// Result is one aggregated, attributed search result.
type Result struct {
	Rank        int      `json:"rank"`
	Title       string   `json:"title"`
	URL         string   `json:"url"`
	Description string   `json:"description,omitempty"`
	Provider    string   `json:"provider,omitempty"`
	Providers   []string `json:"providers,omitempty"`
	Score       float64  `json:"score,omitempty"`
}

// ProviderStatus reports what happened to one attempted provider.
type ProviderStatus struct {
	Provider   string `json:"provider"`
	Status     string `json:"status"`
	Results    int    `json:"results,omitempty"`
	DurationMS int64  `json:"duration_ms,omitempty"`
	Retryable  bool   `json:"retryable,omitempty"`
	Code       string `json:"code,omitempty"`
	Error      string `json:"error,omitempty"`
}

// Response is the aggregated search output.
type Response struct {
	Query       string           `json:"query"`
	Mode        string           `json:"mode"`
	Category    string           `json:"category"`
	Depth       string           `json:"depth"`
	MaxResults  int              `json:"max_results"`
	Results     []Result         `json:"results"`
	Partial     bool             `json:"partial,omitempty"`
	RetrievedAt time.Time        `json:"retrieved_at"`
	CacheStatus string           `json:"cache_status"`
	Stale       bool             `json:"stale,omitempty"`
	Providers   []ProviderStatus `json:"providers,omitempty"`
}

// ProviderStats is a snapshot of locally collected provider statistics used
// for adaptive automatic provider selection.
type ProviderStats struct {
	Name           string  `json:"name"`
	Requests       int     `json:"requests"`
	Successes      int     `json:"successes"`
	Failures       int     `json:"failures"`
	TotalResults   int     `json:"total_results"`
	Availability   float64 `json:"availability"`
	AverageLatency float64 `json:"average_latency_ms"`
	AverageResults float64 `json:"average_results"`
	Score          float64 `json:"score"`
	Healthy        bool    `json:"healthy"`
}
