package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestConfig(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestSaveSettingsPersistsManagedKeysAndPreservesOthers(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "user-config"))
	project := filepath.Join(root, "project")
	writeTestConfig(t, filepath.Join(project, ".featheragent", "config.yaml"), `providers:
  openai:
    base_url: https://api.example/v1
    api_key_env: TEST_KEY
models:
  main: main
subagents:
  main:
    model: main-model
    description: Main model
    provider: openai
rtk:
  path: /opt/custom/rtk
budget:
  max_tokens: 77
context:
  window_tokens: 128000
  compact_at: 0.7
`)

	cfg, err := Load(project)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Context.WindowTokens = 64000
	cfg.Budget.MaxTokens = 123
	cfg.Budget.MaxCostUSD = 2.5
	cfg.Web.Provider = "featherbrowser"
	cfg.Web.TimeoutSeconds = 20
	cfg.Web.CacheSeconds = 60
	cfg.Web.Engine = "chromium"
	cfg.Web.CacheDir = filepath.Join(root, "cache")
	cfg.Web.CacheMode = "private"
	cfg.Web.Offline = true
	cfg.Web.AllowPrivateNetwork = true
	cfg.Web.MaxChars = 9000
	cfg.Web.BrowserExecutable = "/opt/chromium"
	cfg.RTK.Enabled = nil
	cfg.Permissions.Mode = "plan"
	cfg.SubagentConcurrency = 4
	cfg.MaxPanes = 12
	if err := SaveSettings(project, cfg); err != nil {
		t.Fatal(err)
	}

	reloaded, err := Load(project)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Context.WindowTokens != 64000 || reloaded.Budget.MaxTokens != 123 || reloaded.Budget.MaxCostUSD != 2.5 {
		t.Fatalf("saved limits = context %d budget %+v", reloaded.Context.WindowTokens, reloaded.Budget)
	}
	if reloaded.Web.Provider != "featherbrowser" || reloaded.Web.TimeoutSeconds != 20 || reloaded.Web.CacheSeconds != 60 ||
		reloaded.Web.Engine != "chromium" || reloaded.Web.CacheDir != filepath.Join(root, "cache") ||
		reloaded.Web.CacheMode != "private" || !reloaded.Web.Offline || !reloaded.Web.AllowPrivateNetwork ||
		reloaded.Web.MaxChars != 9000 || reloaded.Web.BrowserExecutable != "/opt/chromium" {
		t.Fatalf("saved web settings = %+v", reloaded.Web)
	}
	if !reloaded.RTKEnabled() || reloaded.RTK.Path != "/opt/custom/rtk" {
		t.Fatalf("rtk settings = %+v", reloaded.RTK)
	}
	if reloaded.Permissions.Mode != "plan" || reloaded.SubagentConcurrency != 4 || reloaded.MaxPanes != 12 {
		t.Fatalf("saved mode/concurrency = %+v %d", reloaded.Permissions, reloaded.SubagentConcurrency)
	}
	// Unrelated configuration, including values not managed by the menu, is
	// left untouched.
	if reloaded.Subagents["main"].Model != "main-model" || reloaded.Context.CompactAt != 0.7 {
		t.Fatalf("unrelated configuration was overwritten: %+v", reloaded)
	}
	if reloaded.Providers["openai"].APIKeyEnv != "TEST_KEY" {
		t.Fatalf("providers were overwritten: %+v", reloaded.Providers)
	}
}

func TestWebConfigValidationForEmbeddedFeatherBrowser(t *testing.T) {
	valid := Config{}
	valid.Web.Provider = "featherbrowser"
	valid.Web.Engine = "chromium"
	valid.Web.CacheMode = "stateless"
	valid.Web.MaxChars = 200000
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid embedded web config rejected: %v", err)
	}
	legacy := Config{}
	legacy.Web.Provider = "ddgs"
	if err := legacy.Validate(); err != nil {
		t.Fatalf("legacy compatibility provider rejected: %v", err)
	}
	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{"provider", func(c *Config) { c.Web.Provider = "other" }},
		{"engine", func(c *Config) { c.Web.Engine = "gecko" }},
		{"cache mode", func(c *Config) { c.Web.CacheMode = "shared" }},
		{"max chars negative", func(c *Config) { c.Web.MaxChars = -1 }},
		{"max chars high", func(c *Config) { c.Web.MaxChars = 200001 }},
		{"cache dir nul", func(c *Config) { c.Web.CacheDir = "/tmp/a\x00b" }},
		{"browser executable nul", func(c *Config) { c.Web.BrowserExecutable = "/tmp/chrome\x00" }},
	}
	for _, tc := range cases {
		cfg := Config{}
		tc.mutate(&cfg)
		if err := cfg.Validate(); err == nil {
			t.Errorf("%s invalid config accepted", tc.name)
		}
	}
}

func TestSaveSettingsRejectsInvalidValues(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "user-config"))
	project := filepath.Join(root, "project")
	writeTestConfig(t, filepath.Join(project, ".featheragent", "config.yaml"), "context:\n  window_tokens: 1000\n")
	cfg, err := Load(project)
	if err != nil {
		t.Fatal(err)
	}
	cfg.SubagentConcurrency = 99
	cfg.MaxPanes = 33
	if err := SaveSettings(project, cfg); err == nil {
		t.Fatal("invalid subagent_concurrency was saved")
	}
	reloaded, err := Load(project)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Context.WindowTokens != 1000 || reloaded.SubagentConcurrency != 0 {
		t.Fatalf("invalid save changed config: %+v", reloaded)
	}
}

func TestSaveProvidersAddsEditsRemovesAndPreservesConfig(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "user-config"))
	project := filepath.Join(root, "project")
	writeTestConfig(t, filepath.Join(root, "user-config", "featheragent", "config.yaml"), `providers:
  legacy:
    base_url: https://legacy.example/v1
    api_key_env: LEGACY_KEY
context:
  window_tokens: 111
`)
	writeTestConfig(t, filepath.Join(project, ".featheragent", "config.yaml"), `providers:
  openai:
    base_url: https://api.example/v1
    api_key_env: TEST_KEY
models:
  main: main
subagents:
  main:
    model: main-model
    description: Main model
    provider: openai
rtk:
  path: /opt/custom/rtk
`)

	globalPath := filepath.Join(root, "user-config", "featheragent", "config.yaml")
	globalBefore, err := os.ReadFile(globalPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(project)
	if err != nil {
		t.Fatal(err)
	}
	providers := cfg.Providers
	providers["local"] = Provider{BaseURL: "https://local.example/v1", APIKeyEnv: "LOCAL_KEY"}
	if err := SaveProviders(project, providers); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Load(project)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Providers["local"].BaseURL != "https://local.example/v1" || reloaded.Providers["openai"].APIKeyEnv != "TEST_KEY" {
		t.Fatalf("added provider did not persist: %+v", reloaded.Providers)
	}
	if reloaded.RTK.Path != "/opt/custom/rtk" {
		t.Fatalf("unrelated configuration was overwritten: %+v", reloaded.RTK)
	}
	if globalAfter, err := os.ReadFile(globalPath); err != nil || string(globalAfter) != string(globalBefore) {
		t.Fatalf("project provider edit modified global config: %q -> %q (%v)", globalBefore, globalAfter, err)
	}

	// Editing a provider replaces its base URL and environment name.
	providers = reloaded.Providers
	providers["local"] = Provider{BaseURL: "https://local2.example/v1", APIKeyEnv: "LOCAL_KEY_2"}
	if err := SaveProviders(project, providers); err != nil {
		t.Fatal(err)
	}
	reloaded, err = Load(project)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Providers["local"].BaseURL != "https://local2.example/v1" || reloaded.Providers["local"].APIKeyEnv != "LOCAL_KEY_2" {
		t.Fatalf("edited provider did not persist: %+v", reloaded.Providers["local"])
	}
	if globalAfter, err := os.ReadFile(globalPath); err != nil || string(globalAfter) != string(globalBefore) {
		t.Fatalf("provider edit modified global config: %q -> %q (%v)", globalBefore, globalAfter, err)
	}

	// An inherited global provider can be overridden at project scope without
	// rewriting the global file.
	providers = reloaded.Providers
	providers["legacy"] = Provider{BaseURL: "https://legacy2.example/v1", APIKeyEnv: "LEGACY_KEY"}
	if err := SaveProviders(project, providers); err != nil {
		t.Fatal(err)
	}
	if globalAfter, err := os.ReadFile(globalPath); err != nil || string(globalAfter) != string(globalBefore) {
		t.Fatalf("inherited provider override modified global config: %q -> %q (%v)", globalBefore, globalAfter, err)
	}
	reloaded, err = Load(project)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Providers["legacy"].BaseURL != "https://legacy2.example/v1" {
		t.Fatalf("inherited provider override did not apply: %+v", reloaded.Providers["legacy"])
	}

	// A provider referenced by a configured model profile cannot be removed.
	delete(providers, "openai")
	if err := SaveProviders(project, providers); err == nil || !strings.Contains(err.Error(), "used by model profile") {
		t.Fatalf("referenced provider removal error = %v", err)
	}
	reloaded, err = Load(project)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reloaded.Providers["openai"]; !ok {
		t.Fatal("referenced provider was removed")
	}

	// An inherited provider cannot be removed by a project-level edit, and the
	// attempt never rewrites global configuration.
	providers = reloaded.Providers
	delete(providers, "legacy")
	if err := SaveProviders(project, providers); err == nil || !strings.Contains(err.Error(), "inherited from global configuration") {
		t.Fatalf("inherited provider removal error = %v", err)
	}
	if globalAfter, err := os.ReadFile(globalPath); err != nil || string(globalAfter) != string(globalBefore) {
		t.Fatalf("blocked removal modified global config: %q -> %q (%v)", globalBefore, globalAfter, err)
	}
	reloaded, err = Load(project)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reloaded.Providers["legacy"]; !ok {
		t.Fatal("inherited provider was removed by the blocked edit")
	}
	if reloaded.Context.WindowTokens != 111 {
		t.Fatalf("global unrelated configuration was overwritten: %+v", reloaded.Context)
	}

	// Project-scoped providers can still be removed.
	providers = reloaded.Providers
	delete(providers, "local")
	if err := SaveProviders(project, providers); err != nil {
		t.Fatal(err)
	}
	reloaded, err = Load(project)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reloaded.Providers["local"]; ok {
		t.Fatal("project provider was not removed")
	}
}

func TestSaveProvidersRejectsInvalidProvider(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "user-config"))
	project := filepath.Join(root, "project")
	writeTestConfig(t, filepath.Join(project, ".featheragent", "config.yaml"), "context:\n  window_tokens: 1000\n")
	providers := map[string]Provider{"bad": {BaseURL: "not-a-url", APIKeyEnv: "KEY"}}
	if err := SaveProviders(project, providers); err == nil {
		t.Fatal("invalid provider was saved")
	}
}
