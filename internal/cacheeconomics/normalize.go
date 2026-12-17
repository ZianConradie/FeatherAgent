package cacheeconomics

// RawUsage is a provider-neutral view of response usage fields. OpenAI-style
// reporting has a total prompt token count with cached tokens as a subset;
// Anthropic-style reporting has input_tokens excluding cache read/creation
// token categories. Report flags distinguish absent fields from reported zero.
type RawUsage struct {
	InputTokens  int
	OutputTokens int

	CachedInputTokens        int
	CacheReadInputTokens     int
	CacheCreationInputTokens int

	CachedReported        bool
	CacheReadReported     bool
	CacheCreationReported bool
}

// UsageSemantic explicitly identifies how input/cache fields are reported.
type UsageSemantic string

const (
	UsageSemanticUnknown      UsageSemantic = "unknown"
	UsageSemanticOpenAISubset UsageSemantic = "openai_subset"
	UsageSemanticAdditive     UsageSemantic = "additive"
)

// NormalizeUsage applies an explicit endpoint semantic. Ambiguous combinations
// remain unknown; raw values are not reinterpreted based on field presence.
func NormalizeUsage(raw RawUsage, semantic UsageSemantic) TokenUsage {
	if semantic == UsageSemanticUnknown || (raw.CachedReported && (raw.CacheReadReported || raw.CacheCreationReported)) {
		return TokenUsage{InputTokens: raw.InputTokens, OutputTokens: raw.OutputTokens}.Normalized()
	}
	if semantic == UsageSemanticAdditive {
		// Anthropic-style reporting: base input excludes cache categories.
		totalInput := raw.InputTokens + raw.CacheReadInputTokens + raw.CacheCreationInputTokens
		out := TokenUsage{
			InputTokens:         totalInput,
			CachedReadTokens:    raw.CacheReadInputTokens,
			CacheCreationTokens: raw.CacheCreationInputTokens,
			OutputTokens:        raw.OutputTokens,
			CachedKnown:         raw.CacheReadReported,
			CacheCreationKnown:  raw.CacheCreationReported,
		}
		if raw.CacheCreationReported && raw.CacheReadReported &&
			raw.CacheReadInputTokens+raw.CacheCreationInputTokens > totalInput {
			totalInput = raw.CacheReadInputTokens + raw.CacheCreationInputTokens
			out.InputTokens = totalInput
		}
		return out.Normalized()
	}

	// OpenAI-style reporting: prompt tokens are the total input and cached
	// prompt tokens are a subset.
	cached := 0
	cachedKnown := raw.CachedReported
	if raw.CachedReported {
		cached = raw.CachedInputTokens
	} else if raw.CacheReadReported || raw.CacheCreationReported {
		return TokenUsage{InputTokens: raw.InputTokens, OutputTokens: raw.OutputTokens}.Normalized()
	}
	out := TokenUsage{
		InputTokens:      raw.InputTokens,
		CachedReadTokens: cached,
		OutputTokens:     raw.OutputTokens,
		CachedKnown:      cachedKnown,
		// A provider using OpenAI-style prompt-token usage does not report a
		// separate cache creation category. Leave that state unknown rather
		// than claiming it was reported as zero.
		CacheCreationKnown: false,
	}
	return out.Normalized()
}

// NormalizeProviderUsage retains the legacy entry point while selecting semantics
// from an explicitly known capability, never from field presence.
func NormalizeProviderUsage(raw RawUsage, capability CacheCapability) TokenUsage {
	semantic := UsageSemanticUnknown
	if capability.Support == SupportAutomatic {
		semantic = UsageSemanticOpenAISubset
	} else if capability.Support == SupportExplicit {
		semantic = UsageSemanticAdditive
	}
	return NormalizeUsage(raw, semantic)
}
