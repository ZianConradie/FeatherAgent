// Package cacheeconomics implements provider-aware prompt-cache capabilities,
// structured prefix fingerprints, expected-cost decisions and optional
// cache-keepalive scheduling. The engine is deliberately independent from
// provider wire adapters so a provider-specific control or pricing assumption
// cannot leak into universal cache economics.
package cacheeconomics

import (
	"net/url"
	"strings"
	"time"
)

// Support describes how a provider enables prompt caching.
type Support string

const (
	SupportUnknown    Support = "unknown"
	SupportAutomatic  Support = "automatic"
	SupportExplicit   Support = "explicit"
	SupportUnsupported Support = "unsupported"
)

// Matching describes how a provider matches cached prefixes.
type Matching string

const (
	MatchingUnknown Matching = "unknown"
	MatchingPrefix  Matching = "prefix"
	MatchingExact   Matching = "exact"
)

// CacheCapability represents only provider behavior that is explicitly
// configured or reliably documented for the selected provider endpoint.
// Unknown fields remain unknown: false Known flags are never treated as zero
// lifetime, zero price or guaranteed cache hits.
type CacheCapability struct {
	Support                 Support
	Matching                Matching
	MinPrefixTokens         int
	MinPrefixKnown          bool
	BlockGranularityTokens  int
	GranularityKnown        bool
	Lifetime                time.Duration
	LifetimeKnown           bool
	LifetimeBehavior        string // "ttl", "best-effort" or "unknown"
	Automatic               bool
	Explicit                bool
	RefreshSupported        bool
	RefreshKnown            bool
	Controls                []string
	UsageFields             []string
	Source                  string
}

// UnknownCapability is the conservative default for any endpoint whose cache
// behavior is not explicitly configured or reliably identified.
func UnknownCapability() CacheCapability {
	return CacheCapability{
		Support:          SupportUnknown,
		Matching:         MatchingUnknown,
		LifetimeBehavior: "unknown",
	}
}

// OpenAIAutomaticCapability returns the documented automatic prompt-cache
// behavior of the official OpenAI API. Source: OpenAI Prompt Caching guide
// (https://platform.openai.com/docs/guides/prompt-caching): caching is
// automatic for eligible prompts, uses prefix matching, requires at least 1024
// prompt tokens, matches in 128-token increments, and cache retention is
// best-effort rather than a guaranteed TTL. No separate refresh endpoint is
// assumed. Only the official api.openai.com host is identified automatically;
// compatible third-party endpoints require explicit configuration.
func OpenAIAutomaticCapability() CacheCapability {
	return CacheCapability{
		Support:                SupportAutomatic,
		Matching:               MatchingPrefix,
		MinPrefixTokens:        1024,
		MinPrefixKnown:         true,
		BlockGranularityTokens: 128,
		GranularityKnown:       true,
		LifetimeBehavior:       "best-effort",
		Automatic:              true,
		Explicit:               false,
		RefreshSupported:       false,
		RefreshKnown:           true,
		UsageFields:            []string{"usage.prompt_tokens_details.cached_tokens"},
		Source:                 "OpenAI Prompt Caching guide (platform.openai.com/docs/guides/prompt-caching); official api.openai.com endpoint only",
	}
}

// AnthropicExplicitCapability returns the documented explicit prompt-cache
// behavior of the official Anthropic API. Source: Anthropic Prompt Caching
// docs (https://docs.anthropic.com/en/docs/build-with-claude/prompt-caching):
// callers mark cache breakpoints with cache_control, matching is prefix based,
// the default TTL is 5 minutes (optional 1-hour TTL), and minimum cacheable
// prefix length depends on the model. Pricing is not embedded here; configure
// it per model. A separate refresh request is not assumed because resending a
// prompt can produce output charges and provider semantics are model-specific.
func AnthropicExplicitCapability() CacheCapability {
	return CacheCapability{
		Support:          SupportExplicit,
		Matching:         MatchingPrefix,
		Lifetime:         5 * time.Minute,
		LifetimeKnown:    true,
		LifetimeBehavior: "ttl",
		Automatic:        false,
		Explicit:         true,
		RefreshSupported: false,
		RefreshKnown:     true,
		Controls:         []string{"cache_control"},
		UsageFields:      []string{"usage.cache_read_input_tokens", "usage.cache_creation_input_tokens"},
		Source:           "Anthropic Prompt Caching docs (docs.anthropic.com/en/docs/build-with-claude/prompt-caching); official api.anthropic.com endpoint only",
	}
}

// CapabilityOverride carries explicit configuration. Pointer fields preserve
// the distinction between omitted (unknown/inherited) and explicit values.
type CapabilityOverride struct {
	Profile                string
	Support                *Support
	Matching               *Matching
	MinPrefixTokens        *int
	BlockGranularityTokens *int
	Lifetime               *time.Duration
	RefreshSupported       *bool
	Automatic              *bool
	Explicit               *bool
	Controls               []string
	UsageFields            []string
	Source                 string
}

// ResolveCapability identifies conservative built-ins only for official
// providers, then applies explicit overrides. Provider names and arbitrary
// OpenAI-compatible base URLs are intentionally not assumed to match OpenAI.
func ResolveCapability(providerName, baseURL string, override CapabilityOverride) CacheCapability {
	capability := UnknownCapability()
	switch strings.ToLower(strings.TrimSpace(override.Profile)) {
	case "openai", "openai-automatic":
		capability = OpenAIAutomaticCapability()
	case "anthropic", "anthropic-explicit":
		capability = AnthropicExplicitCapability()
	case "", "unknown":
		if host := endpointHost(baseURL); host != "" {
			switch host {
			case "api.openai.com":
				capability = OpenAIAutomaticCapability()
			case "api.anthropic.com":
				capability = AnthropicExplicitCapability()
			}
		}
	}
	if override.Support != nil {
		capability.Support = *override.Support
		capability.Automatic = *override.Support == SupportAutomatic
		capability.Explicit = *override.Support == SupportExplicit
	}
	if override.Matching != nil {
		capability.Matching = *override.Matching
	}
	if override.MinPrefixTokens != nil {
		capability.MinPrefixTokens = *override.MinPrefixTokens
		capability.MinPrefixKnown = *override.MinPrefixTokens > 0
	}
	if override.BlockGranularityTokens != nil {
		capability.BlockGranularityTokens = *override.BlockGranularityTokens
		capability.GranularityKnown = *override.BlockGranularityTokens > 0
	}
	if override.Lifetime != nil {
		capability.Lifetime = *override.Lifetime
		capability.LifetimeKnown = *override.Lifetime > 0
		if capability.LifetimeKnown {
			capability.LifetimeBehavior = "ttl"
		}
	}
	if override.RefreshSupported != nil {
		capability.RefreshSupported = *override.RefreshSupported
		capability.RefreshKnown = true
	}
	if override.Automatic != nil {
		capability.Automatic = *override.Automatic
		if *override.Automatic {
			capability.Support = SupportAutomatic
		}
	}
	if override.Explicit != nil {
		capability.Explicit = *override.Explicit
		if *override.Explicit {
			capability.Support = SupportExplicit
		}
	}
	if override.Controls != nil {
		capability.Controls = append([]string(nil), override.Controls...)
	}
	if override.UsageFields != nil {
		capability.UsageFields = append([]string(nil), override.UsageFields...)
	}
	if override.Source != "" {
		capability.Source = override.Source
	}
	if capability.Support == SupportUnsupported {
		capability.Automatic = false
		capability.Explicit = false
		capability.RefreshSupported = false
		capability.RefreshKnown = true
	}
	return capability
}

func endpointHost(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// CacheSupported reports whether the provider is known to support caching.
func (c CacheCapability) CacheSupported() bool {
	return c.Support == SupportAutomatic || c.Support == SupportExplicit
}

// KnownPricingSupported reports whether both cache behavior and refresh
// behavior are known. Unknown capability state must not produce a guaranteed
// hit or a refresh request.
func (c CacheCapability) Known() bool {
	return c.Support != SupportUnknown
}
