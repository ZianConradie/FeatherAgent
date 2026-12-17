package cacheeconomics

import (
	"testing"
	"time"
)

func TestCapabilityBuiltinsOnlyForOfficialEndpointsAndUnknownFallback(t *testing.T) {
	openai := ResolveCapability("custom-openai-compatible", "https://api.openai.com/v1", CapabilityOverride{})
	if openai.Support != SupportAutomatic || !openai.MinPrefixKnown || openai.MinPrefixTokens != 1024 || !openai.GranularityKnown || openai.BlockGranularityTokens != 128 {
		t.Fatalf("official openai capability = %+v", openai)
	}
	if openai.LifetimeKnown || openai.LifetimeBehavior != "best-effort" {
		t.Fatalf("openai lifetime must remain best-effort/unknown, got %+v", openai)
	}
	if openai.RefreshSupported {
		t.Fatalf("openai has no assumed refresh endpoint: %+v", openai)
	}
	if openai.Source == "" || len(openai.UsageFields) == 0 {
		t.Fatalf("capability must document source and usage fields: %+v", openai)
	}

	anthropic := ResolveCapability("claude", "https://api.anthropic.com/v1", CapabilityOverride{})
	if anthropic.Support != SupportExplicit || !anthropic.Explicit || anthropic.Automatic || !anthropic.LifetimeKnown || anthropic.Lifetime != 5*time.Minute {
		t.Fatalf("anthropic capability = %+v", anthropic)
	}
	if anthropic.RefreshSupported {
		t.Fatalf("anthropic refresh must not be assumed by default: %+v", anthropic)
	}

	compat := ResolveCapability("openai", "https://compatible.example.test/v1", CapabilityOverride{})
	if compat.Support != SupportUnknown || compat.CacheSupported() || compat.LifetimeKnown || compat.RefreshSupported {
		t.Fatalf("compatible endpoint must stay unknown without explicit config: %+v", compat)
	}

	overrideEnabled := true
	overrideLifetime := 12 * time.Minute
	override := CapabilityOverride{
		Profile:          "openai",
		MinPrefixTokens:  intPtr(512),
		Lifetime:         &overrideLifetime,
		RefreshSupported: &overrideEnabled,
		Controls:         []string{"prompt_cache_key"},
	}
	custom := ResolveCapability("proxy", "https://proxy.example.test/v1", override)
	if custom.Support != SupportAutomatic || custom.MinPrefixTokens != 512 || !custom.MinPrefixKnown || custom.Lifetime != 12*time.Minute || !custom.LifetimeKnown || !custom.RefreshSupported {
		t.Fatalf("explicit override not applied: %+v", custom)
	}
	if len(custom.Controls) != 1 || custom.Controls[0] != "prompt_cache_key" {
		t.Fatalf("controls = %+v", custom.Controls)
	}
}

func intPtr(v int) *int { return &v }
