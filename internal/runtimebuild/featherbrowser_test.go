package runtimebuild

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/tokens"
	"github.com/featheragent/featheragent/internal/tools"
	"github.com/featheragent/featheragent/internal/usage"
)

func TestBuildWiresEmbeddedFeatherBrowserConfig(t *testing.T) {
	if got := (config.Config{}).WebCacheTTL(); got != 24*time.Hour {
		t.Fatalf("default web cache TTL = %s, want 24h", got)
	}
	root := t.TempDir()
	work := filepath.Join(root, "project")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	configHome := filepath.Join(root, "config")
	t.Setenv("FEATHERAGENT_CONFIG_HOME", configHome)
	t.Setenv("M9_TEST_PROVIDER_KEY", "test-key")
	globalDir := filepath.Join(configHome, "featheragent")
	if err := os.MkdirAll(globalDir, 0o700); err != nil {
		t.Fatal(err)
	}
	relativeCache := "web-cache"
	missingChromium := filepath.Join(root, "missing-chromium")
	configYAML := fmt.Sprintf(`providers:
  local:
    base_url: http://127.0.0.1:1/v1
    api_key_env: M9_TEST_PROVIDER_KEY
models:
  main: main
subagents:
  main:
    model: test-model
    description: Test main profile
    provider: local
web:
  provider: featherbrowser
  engine: http
  cache_dir: %q
  cache_mode: persistent
  offline: true
  max_chars: 4096
  browser_executable: %q
permissions:
  mode: plan
`, relativeCache, missingChromium)
	if err := os.WriteFile(filepath.Join(globalDir, "config.yaml"), []byte(configYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	store := sessions.NewStore(filepath.Join(root, "sessions"))
	meta, err := store.Create(work)
	if err != nil {
		t.Fatal(err)
	}
	tracker, err := usage.NewTracker(usage.NewStore(filepath.Join(root, "usage.jsonl")))
	if err != nil {
		t.Fatal(err)
	}
	built, _, _, _, err := Build(work, meta.ID, true, false, store, tracker, tokens.New())
	if err != nil {
		t.Fatalf("build live runtime: %v", err)
	}
	t.Cleanup(func() { _ = built.Close() })
	if built.Close == nil {
		t.Fatal("live runtime missing Close callback")
	}

	capTool, ok := built.Registry.Get("web_capabilities")
	if !ok {
		t.Fatal("web_capabilities missing from production registry")
	}
	ctx := context.Background()
	capText, err := capTool.Execute(ctx, json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("capabilities: %v", err)
	}
	var report map[string]any
	if err := json.Unmarshal([]byte(capText), &report); err != nil {
		t.Fatalf("capabilities JSON: %v (%s)", err, capText)
	}
	if report["available"] != true {
		t.Fatalf("capabilities unavailable: %s", capText)
	}
	upstream, _ := report["upstream"].(map[string]any)
	if upstream["name"] != "FeatherBrowser" || upstream["version"] != "v0.1.0" || upstream["commit"] == "" {
		t.Fatalf("upstream provenance = %+v", upstream)
	}
	extractReport, _ := report["extract"].(map[string]any)
	if extractReport["max_chars"] != float64(4096) {
		t.Fatalf("extract max_chars = %v", extractReport["max_chars"])
	}
	browseReport, _ := report["browse"].(map[string]any)
	if browseReport["engine"] != "http" || browseReport["chromium"] != false {
		t.Fatalf("browse capabilities = %+v", browseReport)
	}
	storageReport, _ := report["storage"].(map[string]any)
	if storageReport["mode"] != "auto" {
		t.Fatalf("storage capabilities = %+v", storageReport)
	}
	wantCacheDir := filepath.Join(work, relativeCache)
	if storageReport["directory"] != wantCacheDir {
		t.Fatalf("storage directory = %v, want %s", storageReport["directory"], wantCacheDir)
	}
	securityReport, _ := report["security"].(map[string]any)
	if securityReport["offline"] != true || securityReport["allow_private_network"] != false {
		t.Fatalf("security capabilities = %+v", securityReport)
	}

	browseTool, _ := built.Registry.Get("web_browse")
	if _, err := browseTool.Execute(ctx, json.RawMessage(`{"url":"https://example.com","engine":"chromium"}`)); err == nil || !strings.Contains(err.Error(), "BROWSER_UNAVAILABLE") {
		t.Fatalf("missing Chromium error = %v", err)
	}
	extractTool, _ := built.Registry.Get("web_extract")
	if _, err := extractTool.Execute(ctx, json.RawMessage(`{"url":"https://example.com/uncached"}`)); err == nil || !strings.Contains(strings.ToLower(err.Error()), "offline") {
		t.Fatalf("offline uncached extraction error = %v", err)
	}

	// Default embedded state lives under FeatherAgent's application data
	// directory when web.cache_dir is omitted.
	defaultTools, err := newFeatherBrowserTools(config.Config{}, work)
	if err != nil {
		t.Fatalf("default FeatherBrowser tools: %v", err)
	}
	defer defaultTools.Close()
	capText, err = (&tools.WebCapabilitiesTool{Browser: defaultTools}).Execute(ctx, json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("default capabilities: %v", err)
	}
	var defaultReport map[string]any
	if err := json.Unmarshal([]byte(capText), &defaultReport); err != nil {
		t.Fatal(err)
	}
	defaultStorage, _ := defaultReport["storage"].(map[string]any)
	wantDefault := filepath.Join(configHome, "featheragent", "featherbrowser", "cache")
	if defaultStorage["directory"] != wantDefault {
		t.Fatalf("default storage directory = %v, want %s", defaultStorage["directory"], wantDefault)
	}
}
