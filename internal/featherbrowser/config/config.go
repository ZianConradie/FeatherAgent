// Package config provides FeatherBrowser's shared configuration model,
// defaults, validation, TOML loading, environment overrides and CLI overrides.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Sentinel errors for configuration failures. Callers can use errors.Is to
// classify failures without depending on error strings.
var (
	ErrConfigRead     = errors.New("unable to read configuration file")
	ErrConfigTooLarge = errors.New("configuration file exceeds size limit")
	ErrUnknownConfig  = errors.New("unknown configuration key")
	ErrInvalidConfig  = errors.New("invalid configuration")
)

const (
	// MaxConfigFileBytes bounds untrusted configuration file reads.
	MaxConfigFileBytes = 1 << 20 // 1 MiB

	// Supported search depths.
	DepthQuick    = "quick"
	DepthStandard = "standard"
	DepthDeep     = "deep"

	// Supported search provider selection modes.
	SearchModeAuto     = "auto"
	SearchModeSelected = "selected"
	SearchModeAll      = "all"

	// MaxSearchResults bounds search output size and provider request size.
	MaxSearchResults = 100

	// Supported search categories and accepted synonyms for documentation and
	// code/repository search.
	CategoryGeneral       = "general"
	CategoryNews          = "news"
	CategoryCode          = "code"
	CategoryRepositories  = "repositories"
	CategoryDocs          = "docs"
	CategoryDocumentation = "documentation"
	CategoryAcademic      = "academic"
	CategoryImages        = "images"
	CategoryVideo         = "video"

	// Supported extraction output formats.
	FormatMarkdown = "markdown"
	FormatPlain    = "plain"
	FormatJSON     = "json"
	FormatHTML     = "html"

	// Supported log levels, from quietest to most verbose.
	LogOff   = "off"
	LogError = "error"
	LogWarn  = "warn"
	LogInfo  = "info"
	LogDebug = "debug"
	LogTrace = "trace"
)

// Duration is a time.Duration encoded as a human-readable duration string in
// TOML (for example "30s" or "24h") and JSON.
type Duration time.Duration

// Duration returns the standard-library duration value.
func (d Duration) Duration() time.Duration { return time.Duration(d) }

// String returns the duration in Go duration syntax.
func (d Duration) String() string { return time.Duration(d).String() }

// UnmarshalText parses a Go duration string.
func (d *Duration) UnmarshalText(text []byte) error {
	value, err := time.ParseDuration(strings.TrimSpace(string(text)))
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", string(text), err)
	}
	*d = Duration(value)
	return nil
}

// MarshalText encodes the duration as a string.
func (d Duration) MarshalText() ([]byte, error) {
	return []byte(d.String()), nil
}

// MarshalJSON encodes the duration as a JSON string.
func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(d.String())
}

// UnmarshalJSON parses a JSON duration string.
func (d *Duration) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	return d.UnmarshalText([]byte(value))
}

// Config is the shared FeatherBrowser configuration. Values are intentionally
// conservative defaults and remain provisional until benchmark evidence
// establishes product defaults.
type Config struct {
	Search   SearchConfig   `toml:"search" json:"search"`
	Extract  ExtractConfig  `toml:"extract" json:"extract"`
	Cache    CacheConfig    `toml:"cache" json:"cache"`
	Browser  BrowserConfig  `toml:"browser" json:"browser"`
	Network  NetworkConfig  `toml:"network" json:"network"`
	Security SecurityConfig `toml:"security" json:"security"`
	Logging  LoggingConfig  `toml:"logging" json:"logging"`
}

// SearchConfig contains search settings.
type SearchConfig struct {
	Depth      string `toml:"depth" json:"depth"`
	MaxResults int    `toml:"max_results" json:"max_results"`
	Mode       string `toml:"mode" json:"mode"`
	Category   string `toml:"category" json:"category"`
}

// ExtractConfig contains extraction settings.
type ExtractConfig struct {
	Format   string `toml:"format" json:"format"`
	MaxChars int    `toml:"max_chars" json:"max_chars"`
}

// CacheConfig controls shared local storage. Empty Dir uses client-local
// memory. Private mode ignores Dir, and stateless mode disables storage.
// Limits and revision retention defaults are provisional.
type CacheConfig struct {
	Enabled    bool     `toml:"enabled" json:"enabled"`
	TTL        Duration `toml:"ttl" json:"ttl"`
	Dir        string   `toml:"dir" json:"dir"`
	Mode       string   `toml:"mode" json:"mode"`
	MaxBytes   int64    `toml:"max_bytes" json:"max_bytes"`
	MaxEntries int      `toml:"max_entries" json:"max_entries"`
	Revisions  int      `toml:"revisions" json:"revisions"`
}

// BrowserConfig contains browser settings. Browser engines arrive in Milestone 5.
type BrowserConfig struct {
	Engine   string `toml:"engine" json:"engine"`
	Headless bool   `toml:"headless" json:"headless"`
}

// NetworkConfig contains shared networking timeouts and resource bounds.
// Default values are provisional implementation choices, not benchmarked
// product thresholds.
type NetworkConfig struct {
	Timeout              Duration `toml:"timeout" json:"timeout"`
	MaxResponseBytes     int64    `toml:"max_response_bytes" json:"max_response_bytes"`
	MaxDecompressedBytes int64    `toml:"max_decompressed_bytes" json:"max_decompressed_bytes"`
	MaxRedirects         int      `toml:"max_redirects" json:"max_redirects"`
	MaxConcurrent        int      `toml:"max_concurrent" json:"max_concurrent"`
}

// SecurityConfig contains security policy settings. TLS verification is always
// enabled; TLSCAFile adds trusted certificates to the system pool.
type SecurityConfig struct {
	Offline             bool   `toml:"offline" json:"offline"`
	AllowPrivateNetwork bool   `toml:"allow_private_network" json:"allow_private_network"`
	TLSCAFile           string `toml:"tls_ca_file" json:"tls_ca_file"`
}

// LoggingConfig contains logging settings. Logging is wired to diagnostics as
// capabilities are added; default warn and redaction rules are approved.
type LoggingConfig struct {
	Level string `toml:"level" json:"level"`
}

// Default returns the built-in configuration used when no other source
// overrides a value.
func Default() Config {
	return Config{
		Search: SearchConfig{
			Depth:      DepthStandard,
			MaxResults: 10,
			Mode:       SearchModeAuto,
			Category:   CategoryGeneral,
		},
		Extract: ExtractConfig{
			Format:   FormatMarkdown,
			MaxChars: 12000,
		},
		Cache: CacheConfig{
			Enabled:    true,
			TTL:        Duration(24 * time.Hour),
			Mode:       "auto",
			MaxBytes:   256 << 20,
			MaxEntries: 4096,
			Revisions:  5,
		},
		Browser: BrowserConfig{
			Engine:   "auto",
			Headless: true,
		},
		Network: NetworkConfig{
			Timeout:              Duration(30 * time.Second),
			MaxResponseBytes:     10 << 20, // 10 MiB
			MaxDecompressedBytes: 10 << 20, // 10 MiB
			MaxRedirects:         5,
			MaxConcurrent:        8,
		},
		Security: SecurityConfig{
			Offline:             false,
			AllowPrivateNetwork: false,
			TLSCAFile:           "",
		},
		Logging: LoggingConfig{
			Level: LogWarn,
		},
	}
}

// Validate checks configuration invariants and returns an error wrapping
// ErrInvalidConfig for the first invalid field.
func (c Config) Validate() error {
	switch c.Search.Depth {
	case DepthQuick, DepthStandard, DepthDeep:
	default:
		return invalidf("search.depth must be one of %q, %q or %q", DepthQuick, DepthStandard, DepthDeep)
	}
	if c.Search.MaxResults <= 0 || c.Search.MaxResults > MaxSearchResults {
		return invalidf("search.max_results must be between 1 and %d", MaxSearchResults)
	}
	if c.Search.Mode != "" && !IsValidSearchMode(c.Search.Mode) {
		return invalidf("search.mode must be one of %q, %q or %q", SearchModeAuto, SearchModeSelected, SearchModeAll)
	}
	if c.Search.Category != "" && !IsValidSearchCategory(c.Search.Category) {
		return invalidf("search.category is not a supported category: %q", c.Search.Category)
	}

	switch c.Extract.Format {
	case FormatMarkdown, FormatPlain, FormatJSON, FormatHTML:
	default:
		return invalidf("extract.format must be one of %q, %q, %q or %q", FormatMarkdown, FormatPlain, FormatJSON, FormatHTML)
	}
	if c.Extract.MaxChars <= 0 {
		return invalidf("extract.max_chars must be greater than zero")
	}

	switch c.Cache.Mode {
	case "", "auto", "private", "stateless":
	default:
		return invalidf("cache.mode must be auto, private or stateless")
	}
	if c.Cache.MaxBytes < 0 || c.Cache.MaxEntries < 0 || c.Cache.Revisions < 0 {
		return invalidf("cache limits must be nonnegative")
	}
	if c.Cache.TTL.Duration() <= 0 {
		return invalidf("cache.ttl must be greater than zero")
	}
	if strings.ContainsRune(c.Cache.Dir, 0) || (c.Cache.Dir != "" && strings.TrimSpace(c.Cache.Dir) == "") {
		return invalidf("cache.dir must be a non-empty path or empty for in-memory only")
	}

	if strings.TrimSpace(c.Browser.Engine) == "" {
		return invalidf("browser.engine must not be empty")
	}

	if c.Network.Timeout.Duration() <= 0 {
		return invalidf("network.timeout must be greater than zero")
	}
	if c.Network.MaxResponseBytes <= 0 {
		return invalidf("network.max_response_bytes must be greater than zero")
	}
	if c.Network.MaxDecompressedBytes <= 0 {
		return invalidf("network.max_decompressed_bytes must be greater than zero")
	}
	if c.Network.MaxRedirects < 0 {
		return invalidf("network.max_redirects must be zero or greater")
	}
	if c.Network.MaxConcurrent < 1 {
		return invalidf("network.max_concurrent must be at least 1")
	}

	switch c.Logging.Level {
	case LogOff, LogError, LogWarn, LogInfo, LogDebug, LogTrace:
	default:
		return invalidf("logging.level must be one of %q, %q, %q, %q, %q or %q",
			LogOff, LogError, LogWarn, LogInfo, LogDebug, LogTrace)
	}

	return nil
}

// IsValidSearchMode reports whether mode is a supported provider selection
// mode.
func IsValidSearchMode(mode string) bool {
	switch mode {
	case SearchModeAuto, SearchModeSelected, SearchModeAll:
		return true
	default:
		return false
	}
}

// IsValidSearchCategory reports whether category is a supported search
// category.
func IsValidSearchCategory(category string) bool {
	switch category {
	case CategoryGeneral, CategoryNews, CategoryCode, CategoryRepositories,
		CategoryDocs, CategoryDocumentation, CategoryAcademic, CategoryImages,
		CategoryVideo:
		return true
	default:
		return false
	}
}

func invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidConfig, fmt.Sprintf(format, args...))
}
