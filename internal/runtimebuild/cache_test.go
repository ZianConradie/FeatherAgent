package runtimebuild

import (
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/cacheeconomics"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/usage"
)

func TestRuntimeCacheCapabilityAndPricingResolution(t *testing.T) {
	if got := cacheCapabilityForProvider("openai", config.Provider{BaseURL: "https://api.openai.com/v1"}); got.Support != cacheeconomics.SupportAutomatic {
		t.Fatalf("official openai capability = %+v", got)
	}
	if got := cacheCapabilityForProvider("openai", config.Provider{BaseURL: "https://compatible.example/v1"}); got.Support != cacheeconomics.SupportUnknown {
		t.Fatalf("compatible endpoint must stay unknown: %+v", got)
	}
	refresh := true
	lifetime := 10 * time.Minute
	if got := cacheeconomics.ResolveCapability("proxy", "https://proxy.example/v1", capabilityOverride(config.ProviderCacheSpec{
		Profile: "custom", Support: "explicit", Matching: "prefix", RefreshSupported: &refresh, LifetimeSeconds: intPtr(600),
	})); got.Support != cacheeconomics.SupportExplicit || !got.RefreshSupported || got.Lifetime != lifetime {
		t.Fatalf("explicit provider capability = %+v", got)
	}
	cfg := config.Config{
		Providers: map[string]config.Provider{"p": {BaseURL: "https://api.example/v1", APIKeyEnv: "SECRET_KEY_ENV"}},
		Subagents: map[string]config.Subagent{
			"main": {
				Provider: "p", Model: "m", Description: "main",
				InputPerMTok: floatPtr(2), OutputPerMTok: floatPtr(8), CachedPerMTok: floatPtr(0.2), CacheWritePerMTok: floatPtr(2.5),
			},
		},
	}
	price := cachePriceFromConfig(cfg, "m")
	if !price.InputKnown || !price.CachedInputKnown || !price.CacheWriteKnown || price.CacheWritePerMillion != 2.5 {
		t.Fatalf("cache price = %+v", price)
	}
	pricing := pricingFromConfig(cfg)
	up := pricing["m"]
	if !up.Known || !up.HasCachedPrice || !up.HasCacheWritePrice || up.CacheWritePerMillion != 2.5 {
		t.Fatalf("usage pricing = %+v", up)
	}
	account := nonSecretAccountKey("p", cfg.Providers["p"])
	if account == "" || account == "SECRET_KEY_ENV" || len(account) != 16 {
		t.Fatalf("account key must be a bounded non-secret boundary: %q", account)
	}
	observer := observerForConfig(cfg)
	defer observer.Close()
	if got := observer; got == nil {
		t.Fatal("observer not created")
	}
}

func intPtr(v int) *int             { return &v }
func floatPtr(v float64) *float64   { return &v }

func TestUsagePricingFromConfigKeepsCacheWriteUnknownWhenAbsent(t *testing.T) {
	cfg := config.Config{Subagents: map[string]config.Subagent{"main": {Model: "m", InputPerMTok: floatPtr(1), OutputPerMTok: floatPtr(2)}}}
	pricing := usagePricingFromConfig(cfg)
	got := pricing["m"]
	if got == (usage.Pricing{}) || got.HasCacheWritePrice || !got.Known {
		t.Fatalf("pricing without cache prices = %+v", got)
	}
}
