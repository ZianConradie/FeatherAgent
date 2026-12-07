package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Providers   map[string]Provider `yaml:"providers" json:"providers"`
	Models      map[string]string   `yaml:"models" json:"models"`
	Subagents   map[string]Subagent `yaml:"subagents" json:"subagents"`
	Permissions Permissions         `yaml:"permissions" json:"permissions"`
	RTK         RTK                 `yaml:"rtk" json:"rtk"`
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
	Provider    string `yaml:"provider,omitempty" json:"provider,omitempty"`
	Model       string `yaml:"model" json:"model"`
	Effort      string `yaml:"effort,omitempty" json:"effort,omitempty"`
	Description string `yaml:"description" json:"description"`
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
	return nil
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
