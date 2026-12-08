package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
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
	// SubagentConcurrency caps simultaneously running disposable workers.
	SubagentConcurrency int `yaml:"subagent_concurrency,omitempty" json:"subagent_concurrency,omitempty"`
}

// Web configures the replaceable search/extraction backend. DDGS is the only
// implemented provider; python and script paths may be overridden explicitly.
type Web struct {
	Provider       string `yaml:"provider,omitempty" json:"provider,omitempty"`
	Python         string `yaml:"python,omitempty" json:"python,omitempty"`
	TimeoutSeconds int    `yaml:"timeout_seconds,omitempty" json:"timeout_seconds,omitempty"`
	CacheSeconds   int    `yaml:"cache_seconds,omitempty" json:"cache_seconds,omitempty"`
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
	BaseURL   string `yaml:"base_url" json:"base_url"`
	APIKeyEnv string `yaml:"api_key_env" json:"api_key_env"`
}

type Subagent struct {
	Provider        string   `yaml:"provider,omitempty" json:"provider,omitempty"`
	Model           string   `yaml:"model" json:"model"`
	Effort          string   `yaml:"effort,omitempty" json:"effort,omitempty"`
	Description     string   `yaml:"description" json:"description"`
	ContextWindow   int      `yaml:"context_window,omitempty" json:"context_window,omitempty"`
	MaxOutputTokens int      `yaml:"max_output_tokens,omitempty" json:"max_output_tokens,omitempty"`
	InputPerMTok    *float64 `yaml:"input_per_mtok,omitempty" json:"input_per_mtok,omitempty"`
	OutputPerMTok   *float64 `yaml:"output_per_mtok,omitempty" json:"output_per_mtok,omitempty"`
	CachedPerMTok   *float64 `yaml:"cached_per_mtok,omitempty" json:"cached_per_mtok,omitempty"`
}

func Load(workDir string) (Config, error) {
	globalDir, err := os.UserConfigDir()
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
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// LoadPrompt reads optional global plain-text prompt files, in stable order.
func LoadPrompt() (string, error) {
	configDir, err := os.UserConfigDir()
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
	for name, provider := range c.Providers {
		u, err := url.Parse(provider.BaseURL)
		if name == "" || err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("provider %q requires an HTTP(S) base_url", name)
		}
		if strings.TrimSpace(provider.APIKeyEnv) != provider.APIKeyEnv || strings.ContainsAny(provider.APIKeyEnv, "=\x00") {
			return fmt.Errorf("provider %q api_key_env must be an environment variable name", name)
		}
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
	if c.Web.Provider != "" && c.Web.Provider != "ddgs" {
		return errors.New("web.provider must be ddgs")
	}
	if c.Web.TimeoutSeconds < 0 || c.Web.TimeoutSeconds > 300 {
		return errors.New("web.timeout_seconds must be between 0 and 300")
	}
	if c.Web.CacheSeconds < 0 || c.Web.CacheSeconds > 86400 {
		return errors.New("web.cache_seconds must be between 0 and 86400")
	}
	if c.SubagentConcurrency < 0 || c.SubagentConcurrency > 32 {
		return errors.New("subagent_concurrency must be between 0 and 32")
	}
	for name, profile := range c.Subagents {
		if profile.ContextWindow < 0 || profile.MaxOutputTokens < 0 {
			return fmt.Errorf("subagent %q context limits must not be negative", name)
		}
		for _, price := range []*float64{profile.InputPerMTok, profile.OutputPerMTok, profile.CachedPerMTok} {
			if price != nil && *price < 0 {
				return fmt.Errorf("subagent %q prices must not be negative", name)
			}
		}
	}
	return nil
}

// ContextWindowFor returns the profile context window with a global fallback.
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
	return 15 * time.Minute
}

// Price describes optional per-million-token pricing from a profile.
type Price struct {
	InputPerMillion  float64
	OutputPerMillion float64
	CachedPerMillion float64
	Known            bool
	HasCached        bool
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
