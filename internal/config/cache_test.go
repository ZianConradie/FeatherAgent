package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadProviderCacheConfigAndWritePricing(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "user-config"))
	project := filepath.Join(root, "project")
	if err := os.MkdirAll(filepath.Join(project, ".featheragent"), 0o700); err != nil {
		t.Fatal(err)
	}
	contents := `providers:
  proxy:
    base_url: https://proxy.example/v1
    api_key_env: PROXY_KEY
    cache:
      profile: custom
      support: explicit
      matching: prefix
      min_prefix_tokens: 2048
      block_granularity_tokens: 64
      lifetime_seconds: 600
      refresh_supported: true
      controls: [cache_control]
      usage_fields: [usage.cache_read_input_tokens]
      source: explicit test provider docs
subagents:
  main:
    model: model-a
    description: main
    provider: proxy
    input_per_mtok: 2
    output_per_mtok: 8
    cached_per_mtok: 0.2
    cache_write_per_mtok: 2.5
`
	if err := os.WriteFile(filepath.Join(project, ".featheragent", "config.yaml"), []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(project)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Cache.Keepalive.Enabled {
		t.Fatal("keepalive must be disabled by default")
	}
	spec := cfg.Providers["proxy"].Cache
	if spec.Profile != "custom" || spec.Support != "explicit" || spec.Matching != "prefix" || spec.MinPrefixTokens == nil || *spec.MinPrefixTokens != 2048 || spec.LifetimeSeconds == nil || *spec.LifetimeSeconds != 600 || spec.RefreshSupported == nil || !*spec.RefreshSupported || spec.Source != "explicit test provider docs" {
		t.Fatalf("provider cache spec = %+v", spec)
	}
	price := cfg.PriceFor("model-a")
	if !price.Known || !price.HasCached || !price.HasCacheWrite || price.CacheWritePerMillion != 2.5 || price.CachedPerMillion != 0.2 {
		t.Fatalf("price = %+v", price)
	}
}

func TestKeepaliveConfigRequiresExplicitOptInAndStrictLimits(t *testing.T) {
	base := []byte("providers:\n  p:\n    base_url: https://api.example/v1\n    api_key_env: P_KEY\nsubagents:\n  main:\n    model: m\n    description: main\n    provider: p\n")
	write := func(t *testing.T, extra string) error {
		t.Helper()
		root := t.TempDir()
		t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "user-config"))
		project := filepath.Join(root, "project")
		if err := os.MkdirAll(filepath.Join(project, ".featheragent"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(project, ".featheragent", "config.yaml"), append(base, []byte(extra)...), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Load(project)
		return err
	}
	if err := write(t, "cache:\n  keepalive:\n    enabled: true\n"); err == nil || !strings.Contains(err.Error(), "cache.keepalive") {
		t.Fatalf("enabled keepalive without limits must fail: %v", err)
	}
	if err := write(t, "cache:\n  keepalive:\n    enabled: false\n    max_requests: -1\n"); err == nil {
		t.Fatal("negative disabled keepalive limit must fail")
	}
	if err := write(t, "cache:\n  keepalive:\n    enabled: true\n    max_idle_seconds: 60\n    min_interval_seconds: 30\n    max_requests: 2\n    max_requests_per_hour: 2\n    max_spend_usd: 0.1\n    continue_probability: 0.5\n"); err != nil {
		t.Fatalf("valid keepalive config rejected: %v", err)
	}
}

func TestProviderCacheValidationAndSavePreservesConfig(t *testing.T) {
	base := "providers:\n  p:\n    base_url: https://api.example/v1\n    api_key_env: P_KEY\nsubagents:\n  main:\n    model: m\n    description: main\n    provider: p\n"
	for name, body := range map[string]string{
		"invalid profile":   "providers:\n  p:\n    base_url: https://api.example/v1\n    api_key_env: P_KEY\n    cache:\n      profile: mystery\n",
		"invalid support":   "providers:\n  p:\n    base_url: https://api.example/v1\n    api_key_env: P_KEY\n    cache:\n      support: maybe\n",
		"conflicting flags": "providers:\n  p:\n    base_url: https://api.example/v1\n    api_key_env: P_KEY\n    cache:\n      automatic: true\n      explicit: true\n",
		"negative lifetime": "providers:\n  p:\n    base_url: https://api.example/v1\n    api_key_env: P_KEY\n    cache:\n      lifetime_seconds: -5\n",
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "user-config"))
			project := filepath.Join(root, "project")
			if err := os.MkdirAll(filepath.Join(project, ".featheragent"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(project, ".featheragent", "config.yaml"), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(project); err == nil {
				t.Fatal("expected invalid cache config error")
			}
		})
	}

	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "user-config"))
	project := filepath.Join(root, "project")
	if err := os.MkdirAll(filepath.Join(project, ".featheragent"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".featheragent", "config.yaml"), []byte(base), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(project)
	if err != nil {
		t.Fatal(err)
	}
	enabled := true
	minPrefix := 512
	provider := cfg.Providers["p"]
	provider.Cache = ProviderCacheSpec{
		Profile: "openai", Support: "automatic", Matching: "prefix", MinPrefixTokens: &minPrefix,
		RefreshSupported: &enabled, Controls: []string{"prompt_cache_key"},
	}
	for name, p := range cfg.Providers {
		if name != "p" {
			continue
		}
		_ = p
	}
	providers := map[string]Provider{"p": provider}
	if err := SaveProviders(project, providers); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Load(project)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Providers["p"].Cache; got.Profile != "openai" || got.MinPrefixTokens == nil || *got.MinPrefixTokens != 512 || got.RefreshSupported == nil || !*got.RefreshSupported || len(got.Controls) != 1 {
		t.Fatalf("provider cache config not preserved: %+v", got)
	}
}
