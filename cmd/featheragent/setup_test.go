package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/featheragent/featheragent/internal/config"
	"gopkg.in/yaml.v3"
)

// scriptedSetupInput answers the wizard prompts in order. The sequence:
// provider name, base URL, env var, API key, main model, effort, three role
// models, context window, max output, permission mode, CORE.md, SOUL.md.
func scriptedSetupInput() string {
	return strings.Join([]string{
		"mockprovider",            // provider name
		"https://mock.example/v1", // base URL
		"",                        // env var default MOCKPROVIDER_API_KEY
		"sk-test-secret",          // API key
		"mock-model",              // main model
		"high",                    // effort
		"",                        // compaction role (skip)
		"",                        // permissions role (skip)
		"",                        // service_check role (skip)
		"128000",                  // context window
		"8192",                    // max output
		"manual",                  // permission mode
		"core instructions",       // CORE.md
		"",                        // SOUL.md (skip)
		"",
	}, "\n") + "\n"
}

func TestSetupWizardWritesValidConfigurationAndCredentials(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", root)

	var stdout, stderr bytes.Buffer
	if err := setupEntry(strings.NewReader(scriptedSetupInput()), &stdout, &stderr); err != nil {
		t.Fatalf("setupEntry() = %v (stderr %q)", err, stderr.String())
	}

	cfgPath := filepath.Join(root, "featheragent", "config.yaml")
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var cfg config.Config
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("generated config does not parse: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("generated config is invalid: %v", err)
	}
	if cfg.Models["main"] != "main" {
		t.Fatalf("main role = %q", cfg.Models["main"])
	}
	if cfg.Subagents["main"].Model != "mock-model" || cfg.Subagents["main"].Effort != "high" {
		t.Fatalf("main profile = %+v", cfg.Subagents["main"])
	}
	if cfg.PermissionMode() != "manual" {
		t.Fatalf("permission mode = %q", cfg.PermissionMode())
	}
	if cfg.ContextWindowFor(config.Subagent{}) != 128000 {
		t.Fatalf("context window = %d", cfg.ContextWindowFor(config.Subagent{}))
	}
	if cfg.MaxOutputFor(config.Subagent{}) != 8192 {
		t.Fatalf("max output = %d", cfg.MaxOutputFor(config.Subagent{}))
	}

	// Credentials are stored outside the YAML config, in a private file that
	// exports the named environment variable.
	credPath := filepath.Join(root, "featheragent", "credentials.sh")
	cred, err := os.ReadFile(credPath)
	if err != nil {
		t.Fatalf("read credentials: %v", err)
	}
	if !strings.Contains(string(cred), "export MOCKPROVIDER_API_KEY=") {
		t.Fatalf("credentials file missing export: %q", cred)
	}
	if !strings.Contains(string(cred), "sk-test-secret") {
		t.Fatalf("credentials file missing key material: %q", cred)
	}
	if strings.Contains(string(raw), "sk-test-secret") {
		t.Fatal("API key leaked into config.yaml")
	}
	info, err := os.Stat(credPath)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("credentials permissions = %v", info.Mode().Perm())
	}
	if err := config.LoadCredentialFile(credPath); err != nil {
		t.Fatalf("credential security check failed: %v", err)
	}

	// The credential resolves through the existing infrastructure.
	t.Setenv("MOCKPROVIDER_API_KEY", "sk-test-secret")
	key, err := cfg.Credential("mockprovider")
	if err != nil || key != "sk-test-secret" {
		t.Fatalf("Credential() = %q, %v", key, err)
	}

	// The optional prompt file that was provided is written.
	if core, err := os.ReadFile(filepath.Join(root, "featheragent", "CORE.md")); err != nil || string(core) != "core instructions\n" {
		t.Fatalf("CORE.md = %q, %v", core, err)
	}
	if _, err := os.Stat(filepath.Join(root, "featheragent", "SOUL.md")); !os.IsNotExist(err) {
		t.Fatalf("SOUL.md should have been skipped, stat err = %v", err)
	}
}

func TestSetupWizardQuotesCredentialSpecialCharacters(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", root)

	secret := `sk-'quote space $dollar \backslash & amp`
	input := strings.Replace(scriptedSetupInput(), "sk-test-secret", secret, 1)
	if err := setupEntry(strings.NewReader(input), &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Fatalf("setupEntry() = %v", err)
	}

	credPath := filepath.Join(root, "featheragent", "credentials.sh")
	if runtime.GOOS == "windows" {
		raw, err := os.ReadFile(credPath)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), "\\\\") || !strings.Contains(string(raw), "\\\\$dollar") {
			t.Fatalf("credential file did not safely escape shell metacharacters: %q", raw)
		}
	} else {
		cmd := exec.Command("bash", "-c", `. "$1"; printf %s "$MOCKPROVIDER_API_KEY"`, "_", credPath)
		got, err := cmd.Output()
		if err != nil {
			t.Fatalf("source credentials: %v", err)
		}
		if string(got) != secret {
			t.Fatalf("sourced credential = %q, want %q", got, secret)
		}
	}
	if raw, err := os.ReadFile(credPath); err != nil || strings.Contains(string(raw), secret) {
		t.Fatalf("credential file must quote special characters safely: %q, %v", raw, err)
	}
}

func TestSetupWizardPreservesExistingFilesAndValidatesInput(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", root)
	cfgDir := filepath.Join(root, "featheragent")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	original := "providers:\n  keepme:\n    base_url: https://keep.example/v1\n    api_key_env: KEEP_KEY\n"
	if err := os.WriteFile(filepath.Join(cfgDir, "config.yaml"), []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "CORE.md"), []byte("do not touch\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	if err := setupEntry(strings.NewReader(scriptedSetupInput()), &stdout, &stderr); err != nil {
		t.Fatalf("setupEntry() = %v", err)
	}
	if backup, err := os.ReadFile(filepath.Join(cfgDir, "config.yaml.bak")); err != nil || string(backup) != original {
		t.Fatalf("backup = %q, %v", backup, err)
	}
	if core, err := os.ReadFile(filepath.Join(cfgDir, "CORE.md")); err != nil || string(core) != "do not touch\n" {
		t.Fatalf("CORE.md was modified: %q, %v", core, err)
	}

	// A repeat run with an empty API key must keep the stored secret.
	credPath := filepath.Join(cfgDir, "credentials.sh")
	before, err := os.ReadFile(credPath)
	if err != nil {
		t.Fatal(err)
	}
	blankKey := strings.Replace(scriptedSetupInput(), "sk-test-secret", "", 1)
	if err := setupEntry(strings.NewReader(blankKey), &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Fatalf("repeat setupEntry() = %v", err)
	}
	after, err := os.ReadFile(credPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatalf("credentials were overwritten: before=%q after=%q", before, after)
	}

	// Invalid effort is rejected before anything is written.
	bad := "p\nhttps://x.example/v1\n\n\nmodel\nextreme\n\n\n\n\n\n\n\n\n\n"
	if err := setupEntry(strings.NewReader(bad), &bytes.Buffer{}, &bytes.Buffer{}); err == nil {
		t.Fatal("invalid effort was accepted")
	}
}
