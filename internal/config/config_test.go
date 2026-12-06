package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadMergesGlobalAndProjectConfig(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "user-config"))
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
	t.Setenv("XDG_CONFIG_HOME", root)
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

func TestLoadPromptCombinesOptionalGlobalFiles(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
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
