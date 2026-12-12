package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadMergesGlobalAndProjectConfig(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "user-config"))
	global := filepath.Join(root, "user-config", "featheragent")
	project := filepath.Join(root, "project")
	if err := os.MkdirAll(global, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(project, ".featheragent"), 0700); err != nil {
		t.Fatal(err)
	}
	globalConfig := "providers:\n  openai:\n    base_url: https://api.example/v1\n    api_key_env: TEST_FEATHER_KEY\nmodels:\n  main: coding\n  compaction: quick\nsubagents:\n  coding:\n    model: model-main\n    effort: high\n    description: General coding\n  quick:\n    model: model-small\n    effort: low\n    description: Small internal calls\n"
	projectConfig := "models:\n  main: local\nsubagents:\n  local:\n    model: local-model\n    effort: medium\n    description: Project override\n"
	if err := os.WriteFile(filepath.Join(global, "config.yaml"), []byte(globalConfig), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".featheragent", "config.yaml"), []byte(projectConfig), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(project)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Models["main"] != "local" || cfg.Models["compaction"] != "quick" || cfg.Subagents["local"].Effort != "medium" {
		t.Fatalf("merged configuration = %+v", cfg)
	}
	_, profile, ok := cfg.ProfileForRole("permissions")
	if !ok || profile.Model != "local-model" {
		t.Fatalf("role fallback profile = %+v, ok=%v", profile, ok)
	}
	if _, provider, ok := cfg.ProviderFor(profile); !ok || provider.BaseURL != "https://api.example/v1" {
		t.Fatalf("provider = %+v, ok=%v", provider, ok)
	}
}

func TestCredentialUsesEnvironmentAndRejectsInlineSecretFields(t *testing.T) {
	t.Setenv("FEATHER_TEST_KEY", "secret-value")
	cfg := Config{Providers: map[string]Provider{"p": {BaseURL: "https://api.example/v1", APIKeyEnv: "FEATHER_TEST_KEY"}}}
	got, err := cfg.Credential("p")
	if err != nil || got != "secret-value" {
		t.Fatalf("Credential() = %q, %v", got, err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", root)
	if err := os.MkdirAll(filepath.Join(root, "featheragent"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "featheragent", "config.yaml"), []byte("providers:\n  p:\n    base_url: https://api.example/v1\n    api_key: secret-value\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(t.TempDir()); err == nil {
		t.Fatal("inline secret field was accepted")
	}
}

func TestContextBudgetAndPricingConfiguration(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "config"))
	dir := filepath.Join(root, "config", "featheragent")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "project")
	if err := os.MkdirAll(filepath.Join(project, ".featheragent"), 0700); err != nil {
		t.Fatal(err)
	}
	contextConfig := "context:\n  window_tokens: 128000\n  max_output_tokens: 4096\n  compact_at: 0.7\n  keep_recent: 12\nbudget:\n  max_tokens: 50000\n  max_cost_usd: 1.5\nmodels:\n  main: main\nsubagents:\n  main:\n    model: main-model\n    description: Main model\n    context_window: 64000\n    max_output_tokens: 2048\n    input_per_mtok: 1\n    output_per_mtok: 2\n    cached_per_mtok: 0.25\n"
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(contextConfig), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(project)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ContextWindowFor(cfg.Subagents["main"]) != 64000 || cfg.MaxOutputFor(cfg.Subagents["main"]) != 2048 {
		t.Fatalf("profile context limits = %+v", cfg.Subagents["main"])
	}
	if cfg.ContextWindowFor(Subagent{}) != 128000 || cfg.MaxOutputFor(Subagent{}) != 4096 || cfg.CompactThreshold() != 0.7 || cfg.KeepRecentMessages() != 12 {
		t.Fatalf("context fallbacks = %+v", cfg.Context)
	}
	if cfg.Budget.MaxTokens != 50000 || cfg.Budget.MaxCostUSD != 1.5 {
		t.Fatalf("budget = %+v", cfg.Budget)
	}
	price := cfg.PriceFor("main-model")
	if !price.Known || !price.HasCached || price.CachedPerMillion != 0.25 {
		t.Fatalf("price = %+v", price)
	}

	bad := "context:\n  compact_at: 1.5\n"
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(bad), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(project); err == nil {
		t.Fatal("invalid compact_at was accepted")
	}
}

func TestSubagentConcurrencyValidation(t *testing.T) {
	for _, value := range []int{0, 1, 32} {
		if err := (Config{SubagentConcurrency: value}).Validate(); err != nil {
			t.Fatalf("subagent_concurrency %d rejected: %v", value, err)
		}
	}
	for _, value := range []int{-1, 33} {
		if err := (Config{SubagentConcurrency: value}).Validate(); err == nil {
			t.Fatalf("subagent_concurrency %d accepted", value)
		}
	}
}

func TestLoadPromptCombinesOptionalGlobalFiles(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", root)
	dir := filepath.Join(root, "featheragent")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "CORE.md"), []byte("core instructions\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SOUL.md"), []byte("personal preferences\n"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := LoadPrompt()
	if err != nil || got != "core instructions\n\npersonal preferences" {
		t.Fatalf("LoadPrompt() = %q, %v", got, err)
	}
}

func TestMaxPanesValidationAndDefaultCompatibility(t *testing.T) {
	for _, value := range []int{0, 1, 8, 32} {
		if err := (Config{MaxPanes: value}).Validate(); err != nil {
			t.Fatalf("max_panes %d rejected: %v", value, err)
		}
	}
	for _, value := range []int{-1, 33} {
		if err := (Config{MaxPanes: value}).Validate(); err == nil {
			t.Fatalf("max_panes %d accepted", value)
		}
	}
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", root)
	project := filepath.Join(root, "project")
	writeTestConfig(t, filepath.Join(project, ".featheragent", "config.yaml"), "context:\n  window_tokens: 1000\n")
	cfg, err := Load(project)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxPanes != 0 {
		t.Fatalf("legacy config max_panes = %d, want unset default", cfg.MaxPanes)
	}
}
