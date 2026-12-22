package config

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

var updateLocks sync.Map

func configUpdateLock(workDir string) *sync.Mutex {
	key, _ := filepath.Abs(workDir)
	v, _ := updateLocks.LoadOrStore(filepath.Clean(key), &sync.Mutex{})
	return v.(*sync.Mutex)
}

// Scope identifies the existing config layer to manage. Session settings are
// intentionally not written to either shared config layer.
type Scope string

const (
	ScopeProject Scope = "project"
	ScopeGlobal  Scope = "global"
)

// ManagedConfig is the safe, client-facing view of all persisted settings.
// Provider credentials are represented only by environment variable names.
type ManagedConfig struct {
	Scope               Scope                  `json:"scope"`
	Presence            map[string]bool        `json:"presence"`
	Explicit            map[string]any         `json:"explicit"`
	Providers           map[string]Provider    `json:"providers"`
	Models              map[string]string      `json:"models"`
	Subagents           map[string]Subagent    `json:"subagents"`
	Permissions         Permissions            `json:"permissions"`
	RTK                 RTK                    `json:"rtk"`
	Context             Context                `json:"context"`
	Budget              Budget                 `json:"budget"`
	Web                 Web                    `json:"web"`
	Goal                Goal                   `json:"goal"`
	Cache               Cache                  `json:"cache"`
	SubagentConcurrency int                    `json:"subagent_concurrency"`
	MCP                 map[string]Integration `json:"mcp,omitempty"`
	MaxPanes            int                    `json:"max_panes"`
}

func ReadManaged(workDir string, scope Scope) (ManagedConfig, error) {
	if scope != ScopeProject && scope != ScopeGlobal {
		return ManagedConfig{}, fmt.Errorf("invalid config scope %q", scope)
	}
	_, err := Load(workDir)
	if err != nil {
		return ManagedConfig{}, err
	}
	path, err := managedPath(workDir, scope)
	if err != nil {
		return ManagedConfig{}, err
	}
	layer, err := readConfigLayer(path)
	if err != nil {
		return ManagedConfig{}, err
	}
	encoded, err := json.Marshal(layer)
	if err != nil {
		return ManagedConfig{}, err
	}
	var explicit Config
	if err := json.Unmarshal(encoded, &explicit); err != nil {
		return ManagedConfig{}, err
	}
	out := managed(explicit, scope)
	if scope == ScopeProject {
		inherited, e := Load(workDir)
		if e != nil {
			return ManagedConfig{}, e
		}
		out = managed(inherited, scope)
		if _, ok := layer["providers"]; ok {
			out.Providers = explicit.Providers
		}
		if _, ok := layer["models"]; ok {
			out.Models = explicit.Models
		}
		if _, ok := layer["subagents"]; ok {
			out.Subagents = explicit.Subagents
		}
		if _, ok := layer["mcp"]; ok {
			out.MCP = explicit.MCP
		}
		if _, ok := layer["permissions"]; ok {
			out.Permissions = explicit.Permissions
		}
		if _, ok := layer["rtk"]; ok {
			out.RTK = explicit.RTK
		}
		if _, ok := layer["context"]; ok {
			out.Context = explicit.Context
		}
		if _, ok := layer["budget"]; ok {
			out.Budget = explicit.Budget
		}
		if _, ok := layer["web"]; ok {
			out.Web = explicit.Web
		}
		if _, ok := layer["goal"]; ok {
			out.Goal = explicit.Goal
		}
		if _, ok := layer["cache"]; ok {
			out.Cache = explicit.Cache
		}
		if _, ok := layer["subagent_concurrency"]; ok {
			out.SubagentConcurrency = explicit.SubagentConcurrency
		}
		if _, ok := layer["max_panes"]; ok {
			out.MaxPanes = explicit.MaxPanes
		}
	}
	out.Explicit = layer
	out.Presence = make(map[string]bool)
	for _, key := range []string{"providers", "models", "subagents", "permissions", "rtk", "context", "budget", "web", "goal", "cache", "subagent_concurrency", "max_panes", "mcp"} {
		_, out.Presence[key] = layer[key]
	}
	return out, nil
}
func managed(c Config, s Scope) ManagedConfig {
	return ManagedConfig{Scope: s, Providers: cloneProviders(c.Providers), Models: cloneModels(c.Models), Subagents: cloneProfiles(c.Subagents), Permissions: c.Permissions, RTK: c.RTK, Context: c.Context, Budget: c.Budget, Web: c.Web, Goal: c.Goal, Cache: c.Cache, SubagentConcurrency: c.SubagentConcurrency, MaxPanes: c.MaxPanes, MCP: cloneIntegrations(c.MCP)}
}
func cloneProviders(in map[string]Provider) map[string]Provider {
	o := make(map[string]Provider, len(in))
	for k, v := range in {
		copy := v
		copy.Cache.Controls = append([]string(nil), v.Cache.Controls...)
		copy.Cache.UsageFields = append([]string(nil), v.Cache.UsageFields...)
		o[k] = copy
	}
	return o
}
func cloneModels(in map[string]string) map[string]string {
	o := make(map[string]string, len(in))
	for k, v := range in {
		o[k] = v
	}
	return o
}
func cloneIntegrations(in map[string]Integration) map[string]Integration {
	o := make(map[string]Integration, len(in))
	for k, v := range in {
		o[k] = v
	}
	return o
}
func cloneProfiles(in map[string]Subagent) map[string]Subagent {
	o := make(map[string]Subagent, len(in))
	for k, v := range in {
		o[k] = v
	}
	return o
}

// UpdateManaged writes only fields explicitly present in the patch. Existing
// file format and unrelated YAML keys are preserved through existing helpers.
type ManagedPatch struct {
	ProviderChanges     map[string]*Provider   `json:"provider_changes,omitempty"`
	Fields              map[string]any         `json:"fields,omitempty"`
	Providers           map[string]Provider    `json:"providers,omitempty"`
	Models              map[string]string      `json:"models,omitempty"`
	Subagents           map[string]Subagent    `json:"subagents,omitempty"`
	Permissions         *Permissions           `json:"permissions,omitempty"`
	RTK                 *RTK                   `json:"rtk,omitempty"`
	Context             *Context               `json:"context,omitempty"`
	Budget              *Budget                `json:"budget,omitempty"`
	Web                 *Web                   `json:"web,omitempty"`
	Goal                *Goal                  `json:"goal,omitempty"`
	Cache               *Cache                 `json:"cache,omitempty"`
	SubagentConcurrency *int                   `json:"subagent_concurrency,omitempty"`
	MaxPanes            *int                   `json:"max_panes,omitempty"`
	MCP                 map[string]Integration `json:"mcp,omitempty"`
}

func UpdateManaged(workDir string, scope Scope, p ManagedPatch) error {
	if scope != ScopeProject && scope != ScopeGlobal {
		return fmt.Errorf("invalid config scope %q", scope)
	}
	lock := configUpdateLock(workDir)
	lock.Lock()
	defer lock.Unlock()
	path, err := managedPath(workDir, scope)
	if err != nil {
		return err
	}
	layer, err := readConfigLayer(path)
	if err != nil {
		return err
	}
	// Validate the candidate against the effective config and existing validation rules before writing.
	candidate, err := Load(workDir)
	if err != nil {
		return err
	}
	if p.Providers != nil {
		candidate.Providers = cloneProviders(p.Providers)
	}
	if p.Models != nil {
		candidate.Models = cloneModels(p.Models)
	}
	if p.Subagents != nil {
		candidate.Subagents = cloneProfiles(p.Subagents)
	}
	if p.MCP != nil {
		candidate.MCP = cloneIntegrations(p.MCP)
	}
	if p.Permissions != nil {
		candidate.Permissions = *p.Permissions
	}
	if p.RTK != nil {
		candidate.RTK = *p.RTK
	}
	if p.Context != nil {
		candidate.Context = *p.Context
	}
	if p.Budget != nil {
		candidate.Budget = *p.Budget
	}
	if p.Web != nil {
		candidate.Web = *p.Web
	}
	if p.Goal != nil {
		candidate.Goal = *p.Goal
	}
	if p.Cache != nil {
		candidate.Cache = *p.Cache
	}
	if p.SubagentConcurrency != nil {
		candidate.SubagentConcurrency = *p.SubagentConcurrency
	}
	if p.MaxPanes != nil {
		candidate.MaxPanes = *p.MaxPanes
	}
	for name, provider := range p.ProviderChanges {
		if provider == nil {
			delete(candidate.Providers, name)
		} else {
			candidate.Providers[name] = *provider
		}
	}
	if err := applyManagedFields(&candidate, p.Fields); err != nil {
		return err
	}
	if err := candidate.Validate(); err != nil {
		return err
	}
	if len(p.ProviderChanges) > 0 {
		entries, ok := layer["providers"].(map[string]any)
		if !ok {
			entries = map[string]any{}
			layer["providers"] = entries
		}
		for name, provider := range p.ProviderChanges {
			if provider == nil {
				delete(entries, name)
			} else {
				entries[name] = providerToMap(*provider)
			}
		}
	}
	if p.Providers != nil {
		entries := map[string]any{}
		for n, v := range p.Providers {
			entries[n] = providerToMap(v)
		}
		layer["providers"] = entries
	}
	if p.Models != nil {
		layer["models"] = mapStringAny(p.Models)
	}
	if p.MCP != nil {
		entries := map[string]any{}
		for n, v := range p.MCP {
			entries[n] = v
		}
		layer["mcp"] = entries
	}
	if p.Subagents != nil {
		entries := map[string]any{}
		for n, v := range p.Subagents {
			entries[n] = v
		}
		layer["subagents"] = entries
	}
	if p.Permissions != nil {
		layer["permissions"] = *p.Permissions
	}
	if p.RTK != nil {
		layer["rtk"] = *p.RTK
	}
	if p.Context != nil {
		layer["context"] = *p.Context
	}
	if p.Budget != nil {
		layer["budget"] = *p.Budget
	}
	if p.Web != nil {
		layer["web"] = *p.Web
	}
	if p.Goal != nil {
		layer["goal"] = *p.Goal
	}
	if p.Cache != nil {
		layer["cache"] = *p.Cache
	}
	if p.SubagentConcurrency != nil {
		layer["subagent_concurrency"] = *p.SubagentConcurrency
	}
	if p.MaxPanes != nil {
		layer["max_panes"] = *p.MaxPanes
	}
	for key, value := range p.Fields {
		if err := setManagedField(layer, key, value); err != nil {
			return err
		}
	}
	return writeConfigLayer(path, layer)
}
func applyManagedFields(c *Config, fields map[string]any) error {
	for k, v := range fields {
		switch k {
		case "context.window_tokens":
			x, ok := numericInt(v)
			if !ok {
				return fmt.Errorf("invalid %s", k)
			}
			c.Context.WindowTokens = x
		case "budget.max_tokens":
			x, ok := numericInt64(v)
			if !ok {
				return fmt.Errorf("invalid %s", k)
			}
			c.Budget.MaxTokens = x
		case "budget.max_cost_usd":
			x, ok := v.(float64)
			if !ok {
				return fmt.Errorf("invalid %s", k)
			}
			c.Budget.MaxCostUSD = x
		case "web.provider":
			x, ok := v.(string)
			if !ok {
				return fmt.Errorf("invalid %s", k)
			}
			c.Web.Provider = x
		case "web.python":
			x, ok := v.(string)
			if !ok {
				return fmt.Errorf("invalid %s", k)
			}
			c.Web.Python = x
		case "web.timeout_seconds":
			x, ok := numericInt(v)
			if !ok {
				return fmt.Errorf("invalid %s", k)
			}
			c.Web.TimeoutSeconds = x
		case "web.cache_seconds":
			x, ok := numericInt(v)
			if !ok {
				return fmt.Errorf("invalid %s", k)
			}
			c.Web.CacheSeconds = x
		case "web.engine":
			x, ok := v.(string)
			if !ok {
				return fmt.Errorf("invalid %s", k)
			}
			c.Web.Engine = x
		case "web.cache_dir":
			x, ok := v.(string)
			if !ok {
				return fmt.Errorf("invalid %s", k)
			}
			c.Web.CacheDir = x
		case "web.cache_mode":
			x, ok := v.(string)
			if !ok {
				return fmt.Errorf("invalid %s", k)
			}
			c.Web.CacheMode = x
		case "web.offline":
			x, ok := v.(bool)
			if !ok {
				return fmt.Errorf("invalid %s", k)
			}
			c.Web.Offline = x
		case "web.allow_private_network":
			x, ok := v.(bool)
			if !ok {
				return fmt.Errorf("invalid %s", k)
			}
			c.Web.AllowPrivateNetwork = x
		case "web.max_chars":
			x, ok := numericInt(v)
			if !ok {
				return fmt.Errorf("invalid %s", k)
			}
			c.Web.MaxChars = x
		case "web.browser_executable":
			x, ok := v.(string)
			if !ok {
				return fmt.Errorf("invalid %s", k)
			}
			c.Web.BrowserExecutable = x
		case "rtk.enabled":
			x, ok := v.(bool)
			if !ok {
				return fmt.Errorf("invalid %s", k)
			}
			c.RTK.Enabled = &x
		case "rtk.path":
			x, ok := v.(string)
			if !ok {
				return fmt.Errorf("invalid %s", k)
			}
			c.RTK.Path = x
		case "rtk.timeout_seconds":
			x, ok := numericInt(v)
			if !ok {
				return fmt.Errorf("invalid %s", k)
			}
			c.RTK.TimeoutSeconds = x
		case "permissions.mode":
			x, ok := v.(string)
			if !ok {
				return fmt.Errorf("invalid %s", k)
			}
			c.Permissions.Mode = x
		case "subagent_concurrency":
			x, ok := numericInt(v)
			if !ok {
				return fmt.Errorf("invalid %s", k)
			}
			c.SubagentConcurrency = x
		case "max_panes":
			x, ok := numericInt(v)
			if !ok {
				return fmt.Errorf("invalid %s", k)
			}
			c.MaxPanes = x
		case "goal.judge_model":
			x, ok := v.(string)
			if !ok {
				return fmt.Errorf("invalid %s", k)
			}
			c.Goal.JudgeModel = x
		case "goal.max_rounds":
			x, ok := numericInt(v)
			if !ok {
				return fmt.Errorf("invalid %s", k)
			}
			c.Goal.MaxRounds = x
		default:
			return fmt.Errorf("unsupported managed setting %q", k)
		}
	}
	return nil
}
func numericInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), int64(int(n)) == n
	case float64:
		return int(n), float64(int(n)) == n
	}
	return 0, false
}
func numericInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case float64:
		return int64(n), float64(int64(n)) == n
	}
	return 0, false
}
func setManagedField(layer map[string]any, key string, value any) error {
	parts := strings.Split(key, ".")
	if len(parts) != 2 {
		return fmt.Errorf("unsupported managed setting %q", key)
	}
	group, ok := layer[parts[0]].(map[string]any)
	if !ok {
		group = map[string]any{}
		layer[parts[0]] = group
	}
	group[parts[1]] = value
	return nil
}

func mapStringAny(m map[string]string) map[string]any {
	o := make(map[string]any, len(m))
	for k, v := range m {
		o[k] = v
	}
	return o
}
func managedPath(workDir string, s Scope) (string, error) {
	if s == ScopeProject {
		return projectConfigPath(workDir)
	}
	if s == ScopeGlobal {
		return globalConfigPath()
	}
	return "", fmt.Errorf("invalid config scope %q", s)
}

func SortedProviderNames(m map[string]Provider) []string {
	o := make([]string, 0, len(m))
	for k := range m {
		o = append(o, k)
	}
	sort.Strings(o)
	return o
}
func ValidateEffort(value string) error {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "none", "low", "medium", "high", "xhigh":
		return nil
	}
	return fmt.Errorf("invalid reasoning effort %q", value)
}
