package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Providers   map[string]Provider `yaml:"providers" json:"providers"`
	Models      map[string]string   `yaml:"models" json:"models"`
	Subagents   map[string]Subagent `yaml:"subagents" json:"subagents"`
	Permissions Permissions         `yaml:"permissions" json:"permissions"`
	RTK         RTK                 `yaml:"rtk" json:"rtk"`
	Context     Context             `yaml:"context" json:"context"`
	Budget      Budget              `yaml:"budget" json:"budget"`
	Web         Web                 `yaml:"web" json:"web"`
	// MCP contains user-defined Model Context Protocol integrations.
	MCP map[string]Integration `yaml:"mcp,omitempty" json:"mcp,omitempty"`
	// SubagentConcurrency caps simultaneously running disposable workers.
	SubagentConcurrency int `yaml:"subagent_concurrency,omitempty" json:"subagent_concurrency,omitempty"`
	MaxPanes            int `yaml:"max_panes,omitempty" json:"max_panes,omitempty"`
	// Goal configures goal-mode judging. JudgeModel defaults to the main model
	// profile when empty, and zero MaxRounds means unlimited rounds.
	Goal Goal `yaml:"goal,omitempty" json:"goal,omitempty"`
	// Cache configures optional cache economics behavior. Keepalive is
	// disabled by default and requires explicit opt-in because it can
	// initiate additional billable provider requests.
	Cache Cache `yaml:"cache,omitempty" json:"cache,omitempty"`
}

// Goal configures goal-mode orchestration.
type Goal struct {
	JudgeModel string `yaml:"judge_model,omitempty" json:"judge_model,omitempty"`
	MaxRounds  int    `yaml:"max_rounds,omitempty" json:"max_rounds,omitempty"`
}

// Cache configures optional cache behavior. It intentionally contains only
// explicit opt-in settings that can cause billable requests.
type Cache struct {
	Keepalive CacheKeepalive `yaml:"keepalive,omitempty" json:"keepalive,omitempty"`
}

// CacheKeepalive configures optional adaptive cache refresh. Zero value is
// disabled; when enabled every limit must be positive and bounded.
type CacheKeepalive struct {
	Enabled               bool    `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	MaxIdleSeconds        int     `yaml:"max_idle_seconds,omitempty" json:"max_idle_seconds,omitempty"`
	MinIntervalSeconds    int     `yaml:"min_interval_seconds,omitempty" json:"min_interval_seconds,omitempty"`
	MaxRequests           int     `yaml:"max_requests,omitempty" json:"max_requests,omitempty"`
	MaxRequestsPerHour    int     `yaml:"max_requests_per_hour,omitempty" json:"max_requests_per_hour,omitempty"`
	MaxSpendUSD           float64 `yaml:"max_spend_usd,omitempty" json:"max_spend_usd,omitempty"`
	MinExpectedSavingsUSD float64 `yaml:"min_expected_savings_usd,omitempty" json:"min_expected_savings_usd,omitempty"`
	ContinueProbability   float64 `yaml:"continue_probability,omitempty" json:"continue_probability,omitempty"`
	ExpectedOutputTokens  int     `yaml:"expected_output_tokens,omitempty" json:"expected_output_tokens,omitempty"`
	RefreshLeadSeconds    int     `yaml:"refresh_lead_seconds,omitempty" json:"refresh_lead_seconds,omitempty"`
	RequestTimeoutSeconds int     `yaml:"request_timeout_seconds,omitempty" json:"request_timeout_seconds,omitempty"`
}

// CacheWritePerMTok pricing is configured on model profiles so unknown
// provider prices are never guessed.
func (k CacheKeepalive) Validate() error {
	if k.MaxIdleSeconds < 0 || k.MinIntervalSeconds < 0 || k.MaxRequests < 0 || k.MaxRequestsPerHour < 0 || k.ExpectedOutputTokens < 0 || k.RefreshLeadSeconds < 0 || k.RequestTimeoutSeconds < 0 {
		return errors.New("cache.keepalive limits must not be negative")
	}
	if k.RequestTimeoutSeconds > 300 {
		return errors.New("cache.keepalive.request_timeout_seconds must be between 0 and 300")
	}
	if k.MaxSpendUSD < 0 || k.MinExpectedSavingsUSD < 0 {
		return errors.New("cache.keepalive monetary limits must not be negative")
	}
	if k.ContinueProbability < 0 || k.ContinueProbability > 1 {
		return errors.New("cache.keepalive.continue_probability must be between 0 and 1")
	}
	if k.Enabled {
		if k.MaxIdleSeconds <= 0 || k.MinIntervalSeconds <= 0 || k.MaxRequests <= 0 || k.MaxRequestsPerHour <= 0 || k.MaxSpendUSD <= 0 {
			return errors.New("cache.keepalive requires positive max_idle_seconds, min_interval_seconds, max_requests, max_requests_per_hour and max_spend_usd when enabled")
		}
	}
	return nil
}

// Integration describes one lazily launched MCP server. Credential-bearing
// environment and header values must reference environment variables via
// "env:NAME" so secrets stay out of YAML files.
type Integration struct {
	Description    string            `yaml:"description" json:"description"`
	Enabled        *bool             `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	Transport      string            `yaml:"transport" json:"transport"`
	Command        string            `yaml:"command,omitempty" json:"command,omitempty"`
	Args           []string          `yaml:"args,omitempty" json:"args,omitempty"`
	Env            map[string]string `yaml:"env,omitempty" json:"env,omitempty"`
	URL            string            `yaml:"url,omitempty" json:"url,omitempty"`
	Headers        map[string]string `yaml:"headers,omitempty" json:"headers,omitempty"`
	TimeoutSeconds int               `yaml:"timeout_seconds,omitempty" json:"timeout_seconds,omitempty"`
}

func (i Integration) IsEnabled() bool { return i.Enabled == nil || *i.Enabled }

func (i Integration) Timeout() time.Duration {
	if i.TimeoutSeconds <= 0 {
		return 30 * time.Second
	}
	return time.Duration(i.TimeoutSeconds) * time.Second
}

func validIntegrationName(name string) bool {
	if len(name) < 1 || len(name) > 64 {
		return false
	}
	for i := 0; i < len(name); i++ {
		b := name[i]
		if b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_' || b == '-' {
			continue
		}
		return false
	}
	return true
}

func validEnvReference(value string) bool {
	if !strings.HasPrefix(value, "env:") {
		return false
	}
	name := strings.TrimPrefix(value, "env:")
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		b := name[i]
		if b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' {
			continue
		}
		return false
	}
	return true
}

func validHeaderName(name string) bool {
	if len(name) == 0 {
		return false
	}
	for i := 0; i < len(name); i++ {
		b := name[i]
		if b == '_' || b == '-' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' {
			continue
		}
		return false
	}
	return true
}

// Web configures the web integration. FeatherBrowser is the embedded default
// implementation (search, extraction, browsing, crawling and local storage).
// The legacy ddgs provider value is retained only as a documented compatibility
// label; embedded FeatherBrowser components do not require Python.
// python and script paths may be overridden explicitly for legacy tooling.
type Web struct {
	Provider       string `yaml:"provider,omitempty" json:"provider,omitempty"`
	Python         string `yaml:"python,omitempty" json:"python,omitempty"`
	TimeoutSeconds int    `yaml:"timeout_seconds,omitempty" json:"timeout_seconds,omitempty"`
	CacheSeconds   int    `yaml:"cache_seconds,omitempty" json:"cache_seconds,omitempty"`
	// Engine selects the FeatherBrowser browser tier: auto (HTTP), http or
	// chromium. Chromium is optional and uses an installed sandbox-capable
	// executable.
	Engine string `yaml:"engine,omitempty" json:"engine,omitempty"`
	// CacheDir overrides the embedded FeatherBrowser cache directory. Empty
	// uses the FeatherAgent application data directory
	// (<user-config>/featheragent/featherbrowser/cache). Relative paths
	// resolve against the project working directory.
	CacheDir string `yaml:"cache_dir,omitempty" json:"cache_dir,omitempty"`
	// CacheMode selects shared persistent/private/stateless storage:
	// persistent (default), private or stateless.
	CacheMode string `yaml:"cache_mode,omitempty" json:"cache_mode,omitempty"`
	// Offline blocks all external FeatherBrowser network requests, including
	// browser-originated traffic, and allows only cached local retrieval.
	Offline bool `yaml:"offline,omitempty" json:"offline,omitempty"`
	// AllowPrivateNetwork explicitly trusts local/private destinations.
	// Blocked by default to prevent SSRF and DNS-rebinding access.
	AllowPrivateNetwork bool `yaml:"allow_private_network,omitempty" json:"allow_private_network,omitempty"`
	// MaxChars is the default extraction character budget (Unicode code
	// points) for web_extract when the caller omits max_chars.
	MaxChars int `yaml:"max_chars,omitempty" json:"max_chars,omitempty"`
	// BrowserExecutable optionally selects a Chromium executable. When empty,
	// standard system locations are discovered for capability reporting.
	BrowserExecutable string `yaml:"browser_executable,omitempty" json:"browser_executable,omitempty"`
}

// Context configures reactive compaction and global fallbacks for model
// context windows. Per-profile values take precedence.
type Context struct {
	WindowTokens    int     `yaml:"window_tokens,omitempty" json:"window_tokens,omitempty"`
	MaxOutputTokens int     `yaml:"max_output_tokens,omitempty" json:"max_output_tokens,omitempty"`
	CompactAt       float64 `yaml:"compact_at,omitempty" json:"compact_at,omitempty"`
	KeepRecent      int     `yaml:"keep_recent,omitempty" json:"keep_recent,omitempty"`
}

// Budget configures optional session limits. Zero means unlimited.
type Budget struct {
	MaxTokens  int64   `yaml:"max_tokens,omitempty" json:"max_tokens,omitempty"`
	MaxCostUSD float64 `yaml:"max_cost_usd,omitempty" json:"max_cost_usd,omitempty"`
}

// Permissions configures the runtime permission mode.
type Permissions struct {
	Mode string `yaml:"mode,omitempty" json:"mode,omitempty"`
}

// RTK configures the stripped-down RTK companion binary used for terminal
// output compression.
type RTK struct {
	// Enabled nil means "auto": use the companion when it can be found.
	Enabled        *bool  `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	Path           string `yaml:"path,omitempty" json:"path,omitempty"`
	TimeoutSeconds int    `yaml:"timeout_seconds,omitempty" json:"timeout_seconds,omitempty"`
}

type Provider struct {
	BaseURL   string            `yaml:"base_url" json:"base_url"`
	APIKeyEnv string            `yaml:"api_key_env" json:"api_key_env"`
	Cache     ProviderCacheSpec `yaml:"cache,omitempty" json:"cache,omitempty"`
}

// ProviderCacheSpec carries explicit provider cache capability configuration.
// Empty values remain unknown; built-in behavior is used only for documented
// official endpoints or an explicitly selected profile.
type ProviderCacheSpec struct {
	Profile                string   `yaml:"profile,omitempty" json:"profile,omitempty"`
	Support                string   `yaml:"support,omitempty" json:"support,omitempty"`
	Matching               string   `yaml:"matching,omitempty" json:"matching,omitempty"`
	MinPrefixTokens        *int     `yaml:"min_prefix_tokens,omitempty" json:"min_prefix_tokens,omitempty"`
	BlockGranularityTokens *int     `yaml:"block_granularity_tokens,omitempty" json:"block_granularity_tokens,omitempty"`
	LifetimeSeconds        *int     `yaml:"lifetime_seconds,omitempty" json:"lifetime_seconds,omitempty"`
	RefreshSupported       *bool    `yaml:"refresh_supported,omitempty" json:"refresh_supported,omitempty"`
	Automatic              *bool    `yaml:"automatic,omitempty" json:"automatic,omitempty"`
	Explicit               *bool    `yaml:"explicit,omitempty" json:"explicit,omitempty"`
	Controls               []string `yaml:"controls,omitempty" json:"controls,omitempty"`
	UsageFields            []string `yaml:"usage_fields,omitempty" json:"usage_fields,omitempty"`
	Source                 string   `yaml:"source,omitempty" json:"source,omitempty"`
}

type Subagent struct {
	Provider          string   `yaml:"provider,omitempty" json:"provider,omitempty"`
	Model             string   `yaml:"model" json:"model"`
	Effort            string   `yaml:"effort,omitempty" json:"effort,omitempty"`
	Description       string   `yaml:"description" json:"description"`
	ContextWindow     int      `yaml:"context_window,omitempty" json:"context_window,omitempty"`
	MaxOutputTokens   int      `yaml:"max_output_tokens,omitempty" json:"max_output_tokens,omitempty"`
	InputPerMTok      *float64 `yaml:"input_per_mtok,omitempty" json:"input_per_mtok,omitempty"`
	OutputPerMTok     *float64 `yaml:"output_per_mtok,omitempty" json:"output_per_mtok,omitempty"`
	CachedPerMTok     *float64 `yaml:"cached_per_mtok,omitempty" json:"cached_per_mtok,omitempty"`
	CacheWritePerMTok *float64 `yaml:"cache_write_per_mtok,omitempty" json:"cache_write_per_mtok,omitempty"`
}

func (c Config) validateIntegrations() error {
	for name, integration := range c.MCP {
		if !validIntegrationName(name) {
			return fmt.Errorf("mcp integration name %q is invalid", name)
		}
		if strings.TrimSpace(integration.Description) == "" {
			return fmt.Errorf("mcp integration %q requires a description", name)
		}
		if integration.TimeoutSeconds < 0 || integration.TimeoutSeconds > 300 {
			return fmt.Errorf("mcp integration %q timeout_seconds must be between 0 and 300", name)
		}
		for envName, value := range integration.Env {
			if !validHeaderName(envName) || !validEnvReference(value) {
				return fmt.Errorf("mcp integration %q env %q must reference an environment variable", name, envName)
			}
		}
		for header, value := range integration.Headers {
			if !validHeaderName(header) || !validEnvReference(value) {
				return fmt.Errorf("mcp integration %q header %q must reference an environment variable", name, header)
			}
		}
		switch integration.Transport {
		case "stdio":
			if strings.TrimSpace(integration.Command) == "" {
				return fmt.Errorf("mcp integration %q requires command", name)
			}
			if integration.URL != "" {
				return fmt.Errorf("mcp integration %q url is not valid for stdio", name)
			}
			for _, arg := range integration.Args {
				if strings.ContainsRune(arg, '\x00') {
					return fmt.Errorf("mcp integration %q has a NUL byte in args", name)
				}
			}
			if len(integration.Headers) > 0 {
				return fmt.Errorf("mcp integration %q headers are not valid for stdio", name)
			}
		case "http":
			u, err := url.Parse(integration.URL)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
				return fmt.Errorf("mcp integration %q requires a valid HTTP(S) url", name)
			}
			if strings.TrimSpace(integration.Command) != "" || len(integration.Args) > 0 {
				return fmt.Errorf("mcp integration %q command/args are not valid for http", name)
			}
		default:
			return fmt.Errorf("mcp integration %q transport must be stdio or http", name)
		}
	}
	return nil
}

func Load(workDir string) (Config, error) {
	globalDir, err := UserConfigDir()
	if err != nil {
		return Config{}, err
	}
	projectDir, err := filepath.Abs(workDir)
	if err != nil {
		return Config{}, err
	}
	merged := map[string]any{}
	for _, path := range []string{
		filepath.Join(globalDir, "featheragent", "config.yaml"),
		filepath.Join(projectDir, ".featheragent", "config.yaml"),
	} {
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return Config{}, fmt.Errorf("read config %s: %w", path, err)
		}
		var layer map[string]any
		if err := yaml.Unmarshal(data, &layer); err != nil {
			return Config{}, fmt.Errorf("parse config %s: %w", path, err)
		}
		merged = merge(merged, layer)
	}
	data, err := yaml.Marshal(merged)
	if err != nil {
		return Config{}, err
	}
	var cfg Config
	decoder := yaml.NewDecoder(strings.NewReader(string(data)))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("decode merged config: %w", err)
	}
	if err := loadIntegrationDirectories(&cfg, globalDir, projectDir); err != nil {
		return Config{}, err
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func loadIntegrationDirectories(cfg *Config, globalDir, projectDir string) error {
	for _, directory := range []string{
		filepath.Join(globalDir, "featheragent", "integrations"),
		filepath.Join(projectDir, ".featheragent", "integrations"),
	} {
		entries, err := os.ReadDir(directory)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read integration directory %s: %w", directory, err)
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, entry := range entries {
			ext := strings.ToLower(filepath.Ext(entry.Name()))
			if entry.IsDir() || (ext != ".yaml" && ext != ".yml") {
				continue
			}
			path := filepath.Join(directory, entry.Name())
			data, err := os.ReadFile(path)
			if err != nil {
				return fmt.Errorf("read integration %s: %w", path, err)
			}
			var integration Integration
			decoder := yaml.NewDecoder(strings.NewReader(string(data)))
			decoder.KnownFields(true)
			if err := decoder.Decode(&integration); err != nil {
				return fmt.Errorf("parse integration %s: %w", path, err)
			}
			if cfg.MCP == nil {
				cfg.MCP = map[string]Integration{}
			}
			cfg.MCP[strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))] = integration
		}
	}
	return nil
}

// LoadPrompt reads optional global plain-text prompt files, in stable order.
func LoadPrompt() (string, error) {
	configDir, err := UserConfigDir()
	if err != nil {
		return "", err
	}
	var parts []string
	for _, name := range []string{"CORE.md", "SOUL.md"} {
		data, err := os.ReadFile(filepath.Join(configDir, "featheragent", name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("read prompt %s: %w", name, err)
		}
		if text := strings.TrimSpace(string(data)); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n\n"), nil
}

func merge(base, override map[string]any) map[string]any {
	if base == nil {
		base = map[string]any{}
	}
	for key, value := range override {
		if nested, ok := value.(map[string]any); ok {
			current, _ := base[key].(map[string]any)
			base[key] = merge(current, nested)
		} else {
			base[key] = value
		}
	}
	return base
}

func (c Config) Validate() error {
	if c.MaxPanes != 0 && (c.MaxPanes < 1 || c.MaxPanes > 32) {
		return fmt.Errorf("max_panes must be between 1 and 32")
	}
	if c.Goal.MaxRounds < 0 {
		return errors.New("goal.max_rounds must not be negative")
	}
	if strings.ContainsAny(c.Goal.JudgeModel, "\x00") {
		return errors.New("goal.judge_model must not contain NUL bytes")
	}
	if err := c.validateIntegrations(); err != nil {
		return err
	}
	for name, provider := range c.Providers {
		u, err := url.Parse(provider.BaseURL)
		if name == "" || err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("provider %q requires an HTTP(S) base_url", name)
		}
		if strings.TrimSpace(provider.APIKeyEnv) != provider.APIKeyEnv || strings.ContainsAny(provider.APIKeyEnv, "=\x00") {
			return fmt.Errorf("provider %q api_key_env must be an environment variable name", name)
		}
		if err := validateProviderCacheSpec(name, provider.Cache); err != nil {
			return err
		}
	}
	if err := c.Cache.Keepalive.Validate(); err != nil {
		return err
	}
	for role, profileName := range c.Models {
		if role == "" || profileName == "" {
			return errors.New("model roles and profile names must not be empty")
		}
		if _, ok := c.Subagents[profileName]; !ok {
			return fmt.Errorf("model role %q references unknown profile %q", role, profileName)
		}
	}
	for name, profile := range c.Subagents {
		if name == "" || strings.TrimSpace(profile.Description) == "" || strings.TrimSpace(profile.Model) == "" {
			return fmt.Errorf("subagent %q requires model and description", name)
		}
		if profile.Provider != "" {
			if _, ok := c.Providers[profile.Provider]; !ok {
				return fmt.Errorf("subagent %q references unknown provider %q", name, profile.Provider)
			}
		}
	}
	if mode := strings.TrimSpace(c.Permissions.Mode); mode != "" {
		switch mode {
		case "plan", "manual", "auto", "bypass":
		default:
			return fmt.Errorf("permissions.mode %q must be plan, manual, auto or bypass", c.Permissions.Mode)
		}
	}
	if strings.ContainsAny(c.RTK.Path, "\x00") {
		return errors.New("rtk.path must not contain NUL bytes")
	}
	if c.RTK.TimeoutSeconds < 0 || c.RTK.TimeoutSeconds > 60 {
		return errors.New("rtk.timeout_seconds must be 0 (default) or between 1 and 60")
	}
	if c.Context.WindowTokens < 0 || c.Context.MaxOutputTokens < 0 || c.Context.KeepRecent < 0 {
		return errors.New("context window, max output tokens and keep_recent must not be negative")
	}
	if c.Context.CompactAt < 0 || c.Context.CompactAt > 1 {
		return errors.New("context.compact_at must be between 0 and 1")
	}
	if c.Budget.MaxTokens < 0 || c.Budget.MaxCostUSD < 0 {
		return errors.New("budget limits must not be negative")
	}
	if c.Web.Provider != "" && c.Web.Provider != "ddgs" && c.Web.Provider != "featherbrowser" {
		return errors.New("web.provider must be featherbrowser or ddgs")
	}
	if c.Web.TimeoutSeconds < 0 || c.Web.TimeoutSeconds > 300 {
		return errors.New("web.timeout_seconds must be between 0 and 300")
	}
	if c.Web.CacheSeconds < 0 || c.Web.CacheSeconds > 86400 {
		return errors.New("web.cache_seconds must be between 0 and 86400")
	}
	if c.Web.Engine != "" && c.Web.Engine != "auto" && c.Web.Engine != "http" && c.Web.Engine != "chromium" {
		return errors.New("web.engine must be auto, http or chromium")
	}
	if c.Web.CacheMode != "" && c.Web.CacheMode != "persistent" && c.Web.CacheMode != "private" && c.Web.CacheMode != "stateless" {
		return errors.New("web.cache_mode must be persistent, private or stateless")
	}
	if c.Web.MaxChars < 0 || c.Web.MaxChars > 200000 {
		return errors.New("web.max_chars must be between 0 and 200000")
	}
	if strings.ContainsAny(c.Web.CacheDir, "\x00") || strings.ContainsAny(c.Web.BrowserExecutable, "\x00") {
		return errors.New("web paths must not contain NUL bytes")
	}
	if c.SubagentConcurrency < 0 || c.SubagentConcurrency > 32 {
		return errors.New("subagent_concurrency must be between 0 and 32")
	}
	for name, profile := range c.Subagents {
		if profile.ContextWindow < 0 || profile.MaxOutputTokens < 0 {
			return fmt.Errorf("subagent %q context limits must not be negative", name)
		}
		for _, price := range []*float64{profile.InputPerMTok, profile.OutputPerMTok, profile.CachedPerMTok, profile.CacheWritePerMTok} {
			if price != nil && *price < 0 {
				return fmt.Errorf("subagent %q prices must not be negative", name)
			}
		}
	}
	return nil
}

// ContextWindowFor returns the profile context window with a global fallback.
func validateProviderCacheSpec(provider string, spec ProviderCacheSpec) error {
	profile := strings.ToLower(strings.TrimSpace(spec.Profile))
	switch profile {
	case "", "unknown", "custom", "openai", "openai-automatic", "anthropic", "anthropic-explicit":
	default:
		return fmt.Errorf("provider %q cache.profile %q is unsupported", provider, spec.Profile)
	}
	switch strings.ToLower(strings.TrimSpace(spec.Support)) {
	case "", "unknown", "automatic", "explicit", "unsupported":
	default:
		return fmt.Errorf("provider %q cache.support %q is unsupported", provider, spec.Support)
	}
	switch strings.ToLower(strings.TrimSpace(spec.Matching)) {
	case "", "unknown", "prefix", "exact":
	default:
		return fmt.Errorf("provider %q cache.matching %q is unsupported", provider, spec.Matching)
	}
	if spec.MinPrefixTokens != nil && *spec.MinPrefixTokens < 0 {
		return fmt.Errorf("provider %q cache.min_prefix_tokens must not be negative", provider)
	}
	if spec.BlockGranularityTokens != nil && *spec.BlockGranularityTokens < 0 {
		return fmt.Errorf("provider %q cache.block_granularity_tokens must not be negative", provider)
	}
	if spec.LifetimeSeconds != nil && *spec.LifetimeSeconds < 0 {
		return fmt.Errorf("provider %q cache.lifetime_seconds must not be negative", provider)
	}
	for _, value := range append(append([]string{spec.Source}, spec.Controls...), spec.UsageFields...) {
		if strings.ContainsRune(value, '\x00') {
			return fmt.Errorf("provider %q cache strings must not contain NUL bytes", provider)
		}
	}
	if spec.Automatic != nil && spec.Explicit != nil && *spec.Automatic && *spec.Explicit {
		return fmt.Errorf("provider %q cache cannot be both automatic and explicit", provider)
	}
	return nil
}

func (c Config) ContextWindowFor(profile Subagent) int {
	if profile.ContextWindow > 0 {
		return profile.ContextWindow
	}
	return c.Context.WindowTokens
}

func (c Config) MaxOutputFor(profile Subagent) int {
	if profile.MaxOutputTokens > 0 {
		return profile.MaxOutputTokens
	}
	return c.Context.MaxOutputTokens
}

func (c Config) CompactThreshold() float64 {
	if c.Context.CompactAt <= 0 || c.Context.CompactAt > 1 {
		return 0.8
	}
	return c.Context.CompactAt
}

func (c Config) KeepRecentMessages() int {
	if c.Context.KeepRecent > 0 {
		return c.Context.KeepRecent
	}
	return 8
}

func (c Config) WebTimeout() time.Duration {
	if c.Web.TimeoutSeconds > 0 {
		return time.Duration(c.Web.TimeoutSeconds) * time.Second
	}
	return 30 * time.Second
}

func (c Config) WebCacheTTL() time.Duration {
	if c.Web.CacheSeconds > 0 {
		return time.Duration(c.Web.CacheSeconds) * time.Second
	}
	return 24 * time.Hour
}

// Price describes optional per-million-token pricing from a profile.
type Price struct {
	InputPerMillion      float64
	OutputPerMillion     float64
	CachedPerMillion     float64
	CacheWritePerMillion float64
	Known                bool
	HasCached            bool
	HasCacheWrite        bool
}

func (c Config) PriceFor(model string) Price {
	for _, profile := range c.Subagents {
		if profile.Model != model {
			continue
		}
		price := Price{}
		if profile.InputPerMTok != nil && profile.OutputPerMTok != nil {
			price.InputPerMillion = *profile.InputPerMTok
			price.OutputPerMillion = *profile.OutputPerMTok
			price.Known = true
		}
		if profile.CachedPerMTok != nil {
			price.CachedPerMillion = *profile.CachedPerMTok
			price.HasCached = true
		}
		if profile.CacheWritePerMTok != nil {
			price.CacheWritePerMillion = *profile.CacheWritePerMTok
			price.HasCacheWrite = true
		}
		return price
	}
	return Price{}
}

// PermissionMode returns the configured mode, defaulting to manual.
func (c Config) PermissionMode() string {
	mode := strings.TrimSpace(c.Permissions.Mode)
	if mode == "" {
		return "manual"
	}
	return mode
}

// RTKEnabled reports whether terminal output compression is enabled. The
// companion is used automatically when a binary can be found.
func (c Config) RTKEnabled() bool {
	return c.RTK.Enabled == nil || *c.RTK.Enabled
}

func (c Config) ProfileForRole(role string) (name string, profile Subagent, ok bool) {
	if role == "" {
		role = "main"
	}
	name, ok = c.Models[role]
	if !ok && role != "main" {
		name, ok = c.Models["main"]
	}
	if !ok {
		return "", Subagent{}, false
	}
	profile, ok = c.Subagents[name]
	return name, profile, ok
}

func (c Config) ProviderFor(profile Subagent) (string, Provider, bool) {
	name := profile.Provider
	if name == "" {
		if _, ok := c.Providers["openai"]; ok {
			name = "openai"
		} else if len(c.Providers) == 1 {
			for candidate := range c.Providers {
				name = candidate
			}
		}
	}
	provider, ok := c.Providers[name]
	return name, provider, ok
}

// Credential resolves a secret only from the named environment variable.
func (c Config) Credential(providerName string) (string, error) {
	provider, ok := c.Providers[providerName]
	if !ok {
		return "", fmt.Errorf("unknown provider %q", providerName)
	}
	if provider.APIKeyEnv == "" {
		return "", nil
	}
	value, ok := os.LookupEnv(provider.APIKeyEnv)
	if !ok || value == "" {
		return "", fmt.Errorf("provider %q requires environment variable %s", providerName, provider.APIKeyEnv)
	}
	return value, nil
}

func (p Provider) ChatCompletionsURL() string {
	base := strings.TrimRight(p.BaseURL, "/")
	if strings.HasSuffix(base, "/chat/completions") {
		return base
	}
	return base + "/chat/completions"
}
