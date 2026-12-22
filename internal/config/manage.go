package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"gopkg.in/yaml.v3"
)

// projectConfigPath is the highest-precedence config layer. Writes from the
// interactive settings menus go here so global defaults stay untouched.
func projectConfigPath(workDir string) (string, error) {
	abs, err := filepath.Abs(workDir)
	if err != nil {
		return "", err
	}
	return filepath.Join(abs, ".featheragent", "config.yaml"), nil
}

func globalConfigPath() (string, error) {
	dir, err := UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "featheragent", "config.yaml"), nil
}

// readConfigLayer loads one YAML layer into a generic map so edits preserve
// unrelated keys instead of rewriting the effective merged configuration.
func readConfigLayer(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}
	layer := map[string]any{}
	if err := yaml.Unmarshal(data, &layer); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	if layer == nil {
		layer = map[string]any{}
	}
	return layer, nil
}

// writeConfigLayer replaces one layer atomically with owner-only permissions.
func writeConfigLayer(path string, layer map[string]any) error {
	data, err := yaml.Marshal(layer)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config directory %s: %w", dir, err)
	}
	file, err := os.CreateTemp(dir, ".config-*.yaml")
	if err != nil {
		return err
	}
	temp := file.Name()
	if _, err := file.Write(data); err != nil {
		file.Close()
		os.Remove(temp)
		return err
	}
	if err := file.Close(); err != nil {
		os.Remove(temp)
		return err
	}
	if err := os.Rename(temp, path); err != nil {
		os.Remove(temp)
		return fmt.Errorf("write config %s: %w", path, err)
	}
	return nil
}

// setConfigValue writes one nested key, creating intermediate maps as needed.
func providerToMap(provider Provider) map[string]any {
	data, err := yaml.Marshal(provider)
	if err != nil {
		return map[string]any{"base_url": provider.BaseURL, "api_key_env": provider.APIKeyEnv}
	}
	var out map[string]any
	if err := yaml.Unmarshal(data, &out); err != nil || out == nil {
		out = map[string]any{}
	}
	out["base_url"] = provider.BaseURL
	out["api_key_env"] = provider.APIKeyEnv
	return out
}

func providerFromMap(entry map[string]any) Provider {
	data, err := yaml.Marshal(entry)
	if err != nil {
		return Provider{}
	}
	var provider Provider
	if err := yaml.Unmarshal(data, &provider); err != nil {
		return Provider{}
	}
	return provider
}

func setConfigValue(layer map[string]any, value any, keys ...string) {
	current := layer
	for _, key := range keys[:len(keys)-1] {
		next, ok := current[key].(map[string]any)
		if !ok {
			next = map[string]any{}
			current[key] = next
		}
		current = next
	}
	current[keys[len(keys)-1]] = value
}

// deleteConfigValue removes one nested key and any empty parent maps it leaves
// behind, so "auto" values do not leave empty sections in the file.
func deleteConfigValue(layer map[string]any, keys ...string) {
	parents := make([]map[string]any, 0, len(keys))
	current := layer
	for _, key := range keys[:len(keys)-1] {
		next, ok := current[key].(map[string]any)
		if !ok {
			return
		}
		parents = append(parents, current)
		current = next
	}
	delete(current, keys[len(keys)-1])
	for i := len(parents) - 1; i >= 0; i-- {
		parent := parents[i]
		child := parent[keys[i]].(map[string]any)
		if len(child) == 0 {
			delete(parent, keys[i])
		}
	}
}

// SaveProviders persists provider edits at project scope only. Global
// configuration is never rewritten: providers defined there are inherited and
// may be overridden by the project layer, but a project-level edit cannot
// delete them. Untouched inherited providers are not copied into the project
// layer, so global updates keep flowing through.
func SaveProviders(workDir string, providers map[string]Provider) error {
	lock := configUpdateLock(workDir)
	lock.Lock()
	defer lock.Unlock()
	existing, err := Load(workDir)
	if err != nil {
		return err
	}
	globalPath, err := globalConfigPath()
	if err != nil {
		return err
	}
	globalLayer, err := readConfigLayer(globalPath)
	if err != nil {
		return err
	}
	inherited := map[string]bool{}
	if globalProviders, ok := globalLayer["providers"].(map[string]any); ok {
		for name := range globalProviders {
			inherited[name] = true
		}
	}
	for name := range existing.Providers {
		if _, keep := providers[name]; keep {
			continue
		}
		if inherited[name] {
			return fmt.Errorf("provider %q is inherited from global configuration and cannot be removed at project scope", name)
		}
		for profileName, profile := range existing.Subagents {
			if profile.Provider == name {
				return fmt.Errorf("provider %q is used by model profile %q", name, profileName)
			}
		}
	}
	for name, provider := range providers {
		if strings.TrimSpace(name) != name || name == "" {
			return errors.New("provider names must be non-empty and contain no surrounding whitespace")
		}
		if strings.TrimSpace(provider.APIKeyEnv) != provider.APIKeyEnv {
			return fmt.Errorf("provider %q api_key_env must not contain surrounding whitespace", name)
		}
	}
	updated := existing
	updated.Providers = providers
	if err := updated.Validate(); err != nil {
		return err
	}

	projectPath, err := projectConfigPath(workDir)
	if err != nil {
		return err
	}
	projectLayer, err := readConfigLayer(projectPath)
	if err != nil {
		return err
	}
	projectProviders := map[string]Provider{}
	if raw, ok := projectLayer["providers"].(map[string]any); ok {
		for name, value := range raw {
			entry, ok := value.(map[string]any)
			if !ok {
				continue
			}
			projectProviders[name] = providerFromMap(entry)
		}
	}
	// Write only entries the project layer owns or that were actually edited.
	// An unchanged inherited provider stays global instead of being shadowed.
	for name, provider := range providers {
		previous, existed := existing.Providers[name]
		if _, inProject := projectProviders[name]; inProject || !existed || !reflect.DeepEqual(previous, provider) {
			projectProviders[name] = provider
		}
	}
	for name := range existing.Providers {
		if _, keep := providers[name]; !keep {
			delete(projectProviders, name)
		}
	}
	entries := make(map[string]any, len(projectProviders))
	for name, provider := range projectProviders {
		entries[name] = providerToMap(provider)
	}
	projectLayer["providers"] = entries
	return writeConfigLayer(projectPath, projectLayer)
}

// SaveSettings persists the settings managed by the interactive menu. Values
// are validated first and only the managed keys in the project layer change.
func SaveSettings(workDir string, cfg Config) error {
	lock := configUpdateLock(workDir)
	lock.Lock()
	defer lock.Unlock()
	if err := cfg.Validate(); err != nil {
		return err
	}
	path, err := projectConfigPath(workDir)
	if err != nil {
		return err
	}
	layer, err := readConfigLayer(path)
	if err != nil {
		return err
	}
	setConfigValue(layer, cfg.Context.WindowTokens, "context", "window_tokens")
	setConfigValue(layer, cfg.Budget.MaxTokens, "budget", "max_tokens")
	setConfigValue(layer, cfg.Budget.MaxCostUSD, "budget", "max_cost_usd")
	setConfigValue(layer, cfg.Web.Provider, "web", "provider")
	setConfigValue(layer, cfg.Web.Python, "web", "python")
	setConfigValue(layer, cfg.Web.TimeoutSeconds, "web", "timeout_seconds")
	setConfigValue(layer, cfg.Web.CacheSeconds, "web", "cache_seconds")
	setConfigValue(layer, cfg.Web.Engine, "web", "engine")
	setConfigValue(layer, cfg.Web.CacheDir, "web", "cache_dir")
	setConfigValue(layer, cfg.Web.CacheMode, "web", "cache_mode")
	setConfigValue(layer, cfg.Web.Offline, "web", "offline")
	setConfigValue(layer, cfg.Web.AllowPrivateNetwork, "web", "allow_private_network")
	setConfigValue(layer, cfg.Web.MaxChars, "web", "max_chars")
	setConfigValue(layer, cfg.Web.BrowserExecutable, "web", "browser_executable")
	if cfg.RTK.Enabled == nil {
		deleteConfigValue(layer, "rtk", "enabled")
	} else {
		setConfigValue(layer, *cfg.RTK.Enabled, "rtk", "enabled")
	}
	setConfigValue(layer, cfg.RTK.Path, "rtk", "path")
	setConfigValue(layer, cfg.RTK.TimeoutSeconds, "rtk", "timeout_seconds")
	setConfigValue(layer, cfg.Permissions.Mode, "permissions", "mode")
	setConfigValue(layer, cfg.SubagentConcurrency, "subagent_concurrency")
	setConfigValue(layer, cfg.MaxPanes, "max_panes")
	setConfigValue(layer, cfg.Goal.JudgeModel, "goal", "judge_model")
	setConfigValue(layer, cfg.Goal.MaxRounds, "goal", "max_rounds")
	return writeConfigLayer(path, layer)
}
