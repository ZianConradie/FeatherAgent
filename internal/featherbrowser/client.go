// Package featherbrowser is FeatherBrowser's public Go library. It provides a
// typed, context-aware client that wraps the same core used by the CLI and
// HTTP and MCP adapters. Search, extraction, browsing and crawling share
// networking, configuration and storage foundations.
package featherbrowser

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/featheragent/featheragent/internal/featherbrowser/config"
	"github.com/featheragent/featheragent/internal/featherbrowser/extract"
	"github.com/featheragent/featheragent/internal/featherbrowser/network"
	"github.com/featheragent/featheragent/internal/featherbrowser/search"
	"github.com/featheragent/featheragent/internal/featherbrowser/security"
	"github.com/featheragent/featheragent/internal/featherbrowser/storage"
)

// Config is FeatherBrowser's shared configuration model.
type Config = config.Config

// Duration is the human-readable duration type used by Config fields (for
// example "30s" or "24h" in TOML and JSON).
type Duration = config.Duration

// Nested configuration section types.
type (
	SearchConfig   = config.SearchConfig
	ExtractConfig  = config.ExtractConfig
	CacheConfig    = config.CacheConfig
	BrowserConfig  = config.BrowserConfig
	NetworkConfig  = config.NetworkConfig
	SecurityConfig = config.SecurityConfig
	LoggingConfig  = config.LoggingConfig
)

// LoadOptions controls configuration loading. Precedence is
// request/CLI > environment > configuration file > built-in defaults.
type LoadOptions = config.LoadOptions

// Overrides contains request/CLI-level configuration values.
type Overrides = config.Overrides

// DefaultConfig returns built-in defaults.
func DefaultConfig() Config { return config.Default() }

// LoadConfig loads configuration using the approved precedence order. Errors
// are returned as stable structured Error values with wrapped causes.
func LoadConfig(opts LoadOptions) (Config, error) {
	cfg, err := config.Load(opts)
	if err != nil {
		return Config{}, wrapConfigError(err)
	}
	return cfg, nil
}

func wrapConfigError(err error) *Error {
	if err == nil {
		return nil
	}
	var apiErr *Error
	if errors.As(err, &apiErr) {
		return apiErr
	}
	code := "INVALID_CONFIG"
	if errors.Is(err, config.ErrConfigRead) {
		code = "CONFIG_READ_ERROR"
	}
	return NewError(code, err.Error(), false, err)
}

// Error is the stable, machine-readable error structure used at interface
// boundaries. Code is stable; Message is human-readable; Retryable indicates
// whether repeating the request may succeed.
type Error struct {
	Code      string `json:"error"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
	cause     error
}

// Error implements the error interface.
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return e.Code + ": " + e.Message
}

// Unwrap exposes an underlying cause, if any, for errors.Is/errors.As.
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

// ErrorCode exposes the stable error code to provider adapters that return a
// public structured error.
func (e *Error) ErrorCode() string {
	if e == nil {
		return ""
	}
	return e.Code
}

// ErrorRetryable exposes the retryable status to provider adapters.
func (e *Error) ErrorRetryable() bool {
	if e == nil {
		return false
	}
	return e.Retryable
}

// NewError creates a structured error with an optional wrapped cause.
func NewError(code, message string, retryable bool, cause error) *Error {
	return &Error{Code: code, Message: message, Retryable: retryable, cause: cause}
}

// ErrNotImplemented is returned by capability skeletons until their milestones.
var ErrNotImplemented = &Error{
	Code:      "NOT_IMPLEMENTED",
	Message:   "capability is not implemented in this milestone",
	Retryable: false,
}

// SearchRequest is the typed input for Search. Query is passed verbatim to
// providers and is never rewritten or expanded.
type SearchRequest = search.Request

// SearchResult is one aggregated, attributed search result.
type SearchResult = search.Result

// SearchResponse is the typed output for Search, including retrieval time,
// cache status, partial-success state and per-provider statuses.
type SearchResponse = search.Response

// ProviderStatus reports the outcome for one attempted search provider.
type ProviderStatus = search.ProviderStatus

// SearchProvider is the independent provider adapter contract. Custom provider
// implementations can be supplied with NewWithSearchProviders.
type SearchProvider = search.Provider

// ProviderRequest is passed to a provider adapter with the query unchanged.
type ProviderRequest = search.ProviderRequest

// ProviderResult is one raw provider result.
type ProviderResult = search.ProviderResult

// ProviderResponse is the raw response from a provider.
type ProviderResponse = search.ProviderResponse

// ProviderStats is a snapshot of locally collected adaptive selection
// statistics for one provider.
type ProviderStats = search.ProviderStats

// ProviderError is a classified provider failure that custom providers can
// return so the engine preserves stable error codes and retryability.
type ProviderError = search.ProviderError

// NewProviderError creates a classified provider failure.
func NewProviderError(code, message string, retryable bool, cause error) *ProviderError {
	return search.NewProviderError(code, message, retryable, cause)
}

// ExtractRequest is the typed input for Extract. Format defaults to the
// configured extract.format; Mode defaults to "focused" when Query is
// non-empty and "main" otherwise. MaxChars defaults to the configured
// extract.max_chars and counts Unicode code points.
type ExtractRequest = extract.Request

// ExtractResponse is the typed output for Extract, including provenance,
// stable document/revision/section IDs, explicit omissions and optional
// pagination/diagnostics.
type ExtractResponse = extract.Response

// ExtractSection describes one retrievable section and whether it was omitted.
type ExtractSection = extract.Section

// ExtractOmission records content omitted from the returned output.
type ExtractOmission = extract.Omission

// ExtractDiagnostics contains optional extraction statistics.
type ExtractDiagnostics = extract.Diagnostics

// Extraction mode constants.
const (
	ExtractModeRaw     = extract.ModeRaw
	ExtractModeFull    = extract.ModeFull
	ExtractModeMain    = extract.ModeMain
	ExtractModeFocused = extract.ModeFocused
)

// Extraction output format constants.
const (
	ExtractFormatMarkdown = extract.FormatMarkdown
	ExtractFormatPlain    = extract.FormatPlain
	ExtractFormatJSON     = extract.FormatJSON
	ExtractFormatHTML     = extract.FormatHTML
)

// Search cache status constants exposed by the public client.
const (
	CacheStatusHit      = search.CacheStatusHit
	CacheStatusMiss     = search.CacheStatusMiss
	CacheStatusBypass   = search.CacheStatusBypass
	CacheStatusDisabled = search.CacheStatusDisabled
)

// BrowseRequest is the typed input for Browse.
type BrowseRequest struct {
	URL     string          `json:"url"`
	Engine  string          `json:"engine,omitempty"`
	Actions []BrowserAction `json:"actions,omitempty"`
}

// BrowseResponse is the typed output for Browse.
type BrowseResponse struct {
	URL      string          `json:"url"`
	Snapshot string          `json:"snapshot"`
	Page     BrowserSnapshot `json:"page"`
}

// DoctorCheck is one diagnostic result.
type DoctorCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

// DoctorReport is the diagnostic report returned by Doctor.
type DoctorReport struct {
	FoundationReady bool          `json:"foundation_ready"`
	Checks          []DoctorCheck `json:"checks"`
}

// Client is the public typed FeatherBrowser client.
type Client struct {
	browserMu    sync.Mutex
	browsers     map[*BrowserSession]struct{}
	crawls       map[*CrawlJob]struct{}
	closed       bool
	cfg          Config
	network      *network.Client
	search       *search.Engine
	extractor    *extract.Pipeline
	store        *storage.Store
	privateStore *storage.Store
}

// New constructs a client from configuration with the default keyless search
// providers. It validates configuration and shared security/network
// foundations.
func New(cfg Config) (*Client, error) {
	return newClient(cfg, nil)
}

// NewWithSearchProviders constructs a client with explicit search providers.
// A nil slice selects the default keyless providers; a non-nil empty slice
// configures no providers.
func NewWithSearchProviders(cfg Config, providers []SearchProvider) (*Client, error) {
	if providers == nil {
		return newClient(cfg, nil)
	}
	return newClient(cfg, providers)
}

func newClient(cfg Config, providers []SearchProvider) (*Client, error) {
	if err := cfg.Validate(); err != nil {
		return nil, wrapConfigError(err)
	}
	netClient, err := network.New(cfg)
	if err != nil {
		return nil, wrapConfigError(err)
	}
	store, privateStore, err := openStores(cfg)
	if err != nil {
		netClient.Close()
		return nil, storageError(err)
	}
	if providers == nil {
		providers = search.NewDefaultProviders(netClient)
	}
	searchCfg := cfg
	if cfg.Cache.Mode == "stateless" {
		searchCfg.Cache.Enabled = false
	}
	engine, err := search.NewEngine(search.EngineOptions{
		Config:    searchCfg,
		Providers: providers,
		Store:     store,
	})
	if err != nil {
		_ = netClient.Close()
		if store != nil {
			store.Close()
		}
		if privateStore != nil {
			privateStore.Close()
		}
		return nil, NewError("INVALID_CONFIG", err.Error(), false, err)
	}
	extractor := extract.NewPipeline(
		&cachedFetcher{network: netClient, public: store, private: privateStore, ttl: cfg.Cache.TTL.Duration(), offline: cfg.Security.Offline, maxBytes: cfg.Network.MaxDecompressedBytes},
		cfg.Extract.Format,
		cfg.Extract.MaxChars,
	)
	return &Client{cfg: cfg, network: netClient, search: engine, extractor: extractor, store: store, privateStore: privateStore}, nil
}

// Config returns a copy of the client's effective configuration.
func (c *Client) Config() Config { return c.cfg }

// Close releases client resources.
func (c *Client) Close() error {
	if c == nil || c.network == nil {
		return nil
	}
	var errs []error
	c.browserMu.Lock()
	c.closed = true
	jobs := make([]*CrawlJob, 0, len(c.crawls))
	for job := range c.crawls {
		jobs = append(jobs, job)
	}
	sessions := make([]*BrowserSession, 0, len(c.browsers))
	for s := range c.browsers {
		sessions = append(sessions, s)
	}
	c.browserMu.Unlock()
	for _, job := range jobs {
		job.Cancel()
	}
	for _, job := range jobs {
		_, _ = job.Wait(context.Background())
	}
	for _, s := range sessions {
		errs = append(errs, s.Close())
	}
	if c.store != nil {
		errs = append(errs, c.store.Close())
	}
	if c.privateStore != nil {
		errs = append(errs, c.privateStore.Close())
	}
	errs = append(errs, c.network.Close())
	return errors.Join(errs...)
}

// Doctor reports foundation readiness and available capabilities.
func (c *Client) Doctor(ctx context.Context) (DoctorReport, error) {
	if ctx == nil {
		return DoctorReport{}, NewError("INVALID_ARGUMENT", "context must not be nil", false, nil)
	}
	if err := ctx.Err(); err != nil {
		return DoctorReport{}, NewError("CANCELED", err.Error(), false, err)
	}
	tlsDetail := "verification enabled; system trust roots"
	if c.cfg.Security.TLSCAFile != "" {
		tlsDetail = "verification enabled; custom CA file loaded"
	}
	offlineStatus := "disabled"
	if c.cfg.Security.Offline {
		offlineStatus = "enabled"
	}
	privateStatus := "blocked by default"
	if c.cfg.Security.AllowPrivateNetwork {
		privateStatus = "explicitly allowed"
	}
	searchDetail := "no providers configured"
	if c.search != nil {
		names := c.search.ProviderNames()
		if len(names) > 0 {
			searchDetail = "providers: " + strings.Join(names, ", ")
		}
	}
	cacheDetail := "disabled"
	if c.cfg.Cache.Enabled && c.cfg.Cache.Mode != "stateless" {
		cacheDetail = "enabled; TTL " + c.cfg.Cache.TTL.String()
		if c.cfg.Cache.Dir != "" && c.cfg.Cache.Mode != "private" {
			cacheDetail += "; directory " + c.cfg.Cache.Dir
		} else {
			cacheDetail += " (in-memory session cache)"
		}
	}
	storageStatus, storageDetail := "available", "local transactional storage"
	if c.store == nil {
		storageStatus, storageDetail = "disabled", "storage disabled by configuration"
	}
	return DoctorReport{
		FoundationReady: true,
		Checks: []DoctorCheck{
			{Name: "configuration", Status: "available", Detail: "validated"},
			{Name: "shared networking", Status: "available", Detail: "bounded HTTP client ready"},
			{Name: "TLS verification", Status: "available", Detail: tlsDetail},
			{Name: "offline mode", Status: "available", Detail: offlineStatus},
			{Name: "private-network protection", Status: "available", Detail: privateStatus},
			{Name: "search providers", Status: "available", Detail: searchDetail},
			{Name: "search cache", Status: "available", Detail: cacheDetail},
			{Name: "extraction", Status: "available", Detail: "HTML, text, Markdown, JSON, XML, CSV, PDF, DOCX, PPTX; Markdown/plain/JSON/HTML output"},
			{Name: "local storage", Status: storageStatus, Detail: storageDetail},
			{Name: "browsing", Status: "available", Detail: "HTTP tier available; Chromium requires an installed sandbox-capable executable"},
			{Name: "crawling", Status: "available", Detail: "bounded local crawl jobs"},
			{Name: "HTTP API and MCP", Status: "available", Detail: "local HTTP and MCP stdio adapters"},
		},
	}, nil
}

// Search executes a typed metasearch request through the shared core. Partial
// provider failures are returned as successful responses with Partial set;
// failure of every attempted provider returns a structured SEARCH_FAILED error.
func (c *Client) Search(ctx context.Context, request SearchRequest) (SearchResponse, error) {
	if err := validateContext(ctx); err != nil {
		return SearchResponse{}, err
	}
	if c == nil || c.search == nil {
		return SearchResponse{}, NewError("INTERNAL_ERROR", "search engine is not initialized", false, nil)
	}
	response, err := c.search.Search(ctx, request)
	if err != nil {
		return SearchResponse{}, wrapSearchError(err)
	}
	return response, nil
}

// SearchProviderStats returns locally collected adaptive provider statistics.
func (c *Client) SearchProviderStats() []ProviderStats {
	if c == nil || c.search == nil {
		return nil
	}
	return c.search.ProviderStats()
}

// SearchProviderNames returns the configured search provider names in
// deterministic order. It performs no network work.
func (c *Client) SearchProviderNames() []string {
	if c == nil || c.search == nil {
		return nil
	}
	return c.search.ProviderNames()
}

func wrapSearchError(err error) *Error {
	if err == nil {
		return nil
	}
	var apiErr *Error
	if errors.As(err, &apiErr) {
		return apiErr
	}
	switch {
	case errors.Is(err, context.Canceled):
		return NewError("CANCELED", err.Error(), false, err)
	case errors.Is(err, context.DeadlineExceeded):
		return NewError("TIMEOUT", err.Error(), true, err)
	case errors.Is(err, security.ErrOffline):
		return NewError("OFFLINE", err.Error(), false, err)
	case errors.Is(err, search.ErrInvalidSearch):
		return NewError("INVALID_ARGUMENT", err.Error(), false, err)
	case errors.Is(err, search.ErrNoProvider):
		return NewError("NO_PROVIDER", err.Error(), false, err)
	case errors.Is(err, search.ErrAllProvidersFailed):
		retryable := true
		var allErr *search.AllProvidersError
		if errors.As(err, &allErr) {
			retryable = allErr.Retryable
		}
		return NewError("SEARCH_FAILED", err.Error(), retryable, err)
	default:
		return NewError("INTERNAL_ERROR", err.Error(), false, err)
	}
}

// Extract executes a typed extraction request through the shared pipeline.
func (c *Client) Extract(ctx context.Context, request ExtractRequest) (ExtractResponse, error) {
	if err := validateContext(ctx); err != nil {
		return ExtractResponse{}, err
	}
	if c == nil || c.extractor == nil {
		return ExtractResponse{}, NewError("INTERNAL_ERROR", "extraction pipeline is not initialized", false, nil)
	}
	if strings.ContainsAny(request.Authorization, "\r\n") {
		return ExtractResponse{}, NewError("INVALID_ARGUMENT", "invalid authorization header", false, nil)
	}
	state := &fetchState{private: request.Private || request.Authorization != "", authorization: request.Authorization}
	ctx = context.WithValue(ctx, fetchStateKey{}, state)
	response, err := c.extractor.Extract(ctx, request)
	if err != nil {
		return ExtractResponse{}, wrapExtractError(err)
	}
	response.StorageStatus = c.indexDocument(ctx, state)
	if err := ctx.Err(); err != nil {
		return ExtractResponse{}, wrapExtractError(err)
	}
	return *response, nil
}

func wrapExtractError(err error) *Error {
	if err == nil {
		return nil
	}
	var apiErr *Error
	if errors.As(err, &apiErr) {
		return apiErr
	}
	switch {
	case errors.Is(err, context.Canceled):
		return NewError("CANCELED", err.Error(), false, err)
	case errors.Is(err, context.DeadlineExceeded):
		return NewError("TIMEOUT", err.Error(), true, err)
	case errors.Is(err, extract.ErrInvalidRequest),
		errors.Is(err, extract.ErrInvalidMode),
		errors.Is(err, extract.ErrInvalidFormat),
		errors.Is(err, extract.ErrInvalidBudget),
		errors.Is(err, extract.ErrUnknownSection),
		errors.Is(err, extract.ErrInvalidPage),
		errors.Is(err, security.ErrInvalidURL),
		errors.Is(err, network.ErrInvalidRequest):
		return NewError("INVALID_ARGUMENT", err.Error(), false, err)
	case errors.Is(err, extract.ErrUnsupportedFormat):
		return NewError("UNSUPPORTED_FORMAT", err.Error(), false, err)
	case errors.Is(err, extract.ErrParse):
		return NewError("PARSE_ERROR", err.Error(), false, err)
	case errors.Is(err, extract.ErrHTTPStatus):
		retryable := false
		var statusErr *extract.HTTPStatusError
		if errors.As(err, &statusErr) {
			retryable = statusErr.Retryable
			return NewError("HTTP_ERROR", err.Error(), retryable, err)
		}
		return NewError("HTTP_ERROR", err.Error(), retryable, err)
	case errors.Is(err, security.ErrOffline):
		return NewError("OFFLINE", err.Error(), false, err)
	case errors.Is(err, security.ErrBlockedPrivateNetwork):
		return NewError("PRIVATE_NETWORK_BLOCKED", err.Error(), false, err)
	case errors.Is(err, network.ErrResponseTooLarge):
		return NewError("RESPONSE_TOO_LARGE", err.Error(), false, err)
	case errors.Is(err, network.ErrDecompressedTooLarge):
		return NewError("DECOMPRESSED_TOO_LARGE", err.Error(), false, err)
	case errors.Is(err, network.ErrUnsupportedEncoding):
		return NewError("UNSUPPORTED_ENCODING", err.Error(), false, err)
	case errors.Is(err, network.ErrRateLimited):
		return NewError("RATE_LIMITED", err.Error(), true, err)
	case errors.Is(err, network.ErrTooManyRedirects):
		return NewError("TOO_MANY_REDIRECTS", err.Error(), false, err)
	case errors.Is(err, network.ErrInvalidRedirect):
		return NewError("INVALID_REDIRECT", err.Error(), false, err)
	case errors.Is(err, security.ErrInvalidAddress):
		return NewError("NETWORK_ERROR", err.Error(), true, err)
	case errors.Is(err, network.ErrTransport):
		return NewError("NETWORK_ERROR", err.Error(), true, err)
	default:
		return NewError("INTERNAL_ERROR", err.Error(), false, err)
	}
}

// Browse opens a temporary session, navigates and executes explicitly authorized actions.
func (c *Client) Browse(ctx context.Context, request BrowseRequest) (BrowseResponse, error) {
	s, err := c.OpenBrowser(ctx, BrowserOptions{Engine: request.Engine})
	if err != nil {
		return BrowseResponse{}, err
	}
	defer s.Close()
	page, err := s.Navigate(ctx, "", request.URL)
	if err != nil {
		return BrowseResponse{}, err
	}
	for _, a := range request.Actions {
		page, err = s.Act(ctx, "", a)
		if err != nil {
			return BrowseResponse{}, err
		}
	}
	return BrowseResponse{URL: page.URL, Snapshot: page.Text, Page: page}, nil
}

func validateContext(ctx context.Context) error {
	if ctx == nil {
		return NewError("INVALID_ARGUMENT", "context must not be nil", false, nil)
	}
	if err := ctx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return NewError("TIMEOUT", err.Error(), true, err)
		}
		return NewError("CANCELED", err.Error(), false, err)
	}
	return nil
}
