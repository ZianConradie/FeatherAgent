package cacheeconomics

import "testing"

func TestExplicitNormalizationDoesNotInferFromFields(t *testing.T) {
	raw := RawUsage{InputTokens: 100, CacheReadInputTokens: 30, CacheReadReported: true}
	unknown := NormalizeUsage(raw, UsageSemanticUnknown)
	if unknown.InputTokens != 100 || unknown.CachedKnown {
		t.Fatalf("unknown semantics guessed: %+v", unknown)
	}
	additive := NormalizeUsage(raw, UsageSemanticAdditive)
	if additive.InputTokens != 130 || additive.CachedReadTokens != 30 {
		t.Fatalf("additive: %+v", additive)
	}
	ambiguous := NormalizeUsage(RawUsage{InputTokens: 100, CachedInputTokens: 20, CachedReported: true, CacheReadInputTokens: 30, CacheReadReported: true}, UsageSemanticOpenAISubset)
	if ambiguous.InputTokens != 100 || ambiguous.CachedKnown {
		t.Fatalf("ambiguous input inferred: %+v", ambiguous)
	}
}

func TestNormalizeOpenAICachedTokensAreSubsetNotAdditional(t *testing.T) {
	usage := NormalizeProviderUsage(RawUsage{
		InputTokens:       1000,
		OutputTokens:      20,
		CachedInputTokens: 800,
		CachedReported:    true,
	}, OpenAIAutomaticCapability())
	if usage.InputTokens != 1000 || usage.CachedReadTokens != 800 || usage.UncachedInputTokens != 200 || usage.CacheCreationTokens != 0 {
		t.Fatalf("normalized openai usage = %+v", usage)
	}
	if !usage.CachedKnown || usage.CacheCreationKnown {
		t.Fatalf("known flags = %+v", usage)
	}
}

func TestNormalizeAnthropicCacheReadAndCreationCategories(t *testing.T) {
	usage := NormalizeProviderUsage(RawUsage{
		InputTokens:              100,
		OutputTokens:             25,
		CacheReadInputTokens:     700,
		CacheCreationInputTokens: 200,
		CacheReadReported:        true,
		CacheCreationReported:    true,
	}, AnthropicExplicitCapability())
	if usage.InputTokens != 1000 || usage.CachedReadTokens != 700 || usage.CacheCreationTokens != 200 || usage.UncachedInputTokens != 100 {
		t.Fatalf("normalized anthropic usage = %+v", usage)
	}
	if !usage.CachedKnown || !usage.CacheCreationKnown {
		t.Fatalf("known flags = %+v", usage)
	}
	// Total input is not cached+creation+input again: it is already total.
	if usage.InputTokens != usage.CachedReadTokens+usage.CacheCreationTokens+usage.UncachedInputTokens {
		t.Fatalf("input double counting: %+v", usage)
	}
}

func TestNormalizeClampsInconsistentProviderCounts(t *testing.T) {
	usage := NormalizeProviderUsage(RawUsage{
		InputTokens:              100,
		CachedInputTokens:        90,
		CacheCreationInputTokens: 50,
		CachedReported:           true,
		CacheCreationReported:    true,
	}, AnthropicExplicitCapability()).Normalized()
	if usage.CachedReadTokens+usage.CacheCreationTokens > usage.InputTokens {
		t.Fatalf("normalized subsets exceed total: %+v", usage)
	}
	if usage.UncachedInputTokens < 0 {
		t.Fatalf("uncached negative: %+v", usage)
	}
}

func TestCostUsesReadAndWritePricesAndUnknownStaysUnknown(t *testing.T) {
	price := Price{
		InputPerMillion: 10, OutputPerMillion: 20, CachedInputPerMillion: 1, CacheWritePerMillion: 12.5,
		InputKnown: true, OutputKnown: true, CachedInputKnown: true, CacheWriteKnown: true,
	}
	cost, known := price.Cost(TokenUsage{InputTokens: 1000, CachedReadTokens: 700, CacheCreationTokens: 200, OutputTokens: 100})
	if !known {
		t.Fatal("expected known cost")
	}
	want := (100*10.0 + 700*1.0 + 200*12.5 + 100*20.0) / 1_000_000
	if diff := cost - want; diff > 1e-12 || diff < -1e-12 {
		t.Fatalf("cost=%v want=%v", cost, want)
	}

	unknownWrite := price
	unknownWrite.CacheWriteKnown = false
	if _, known := unknownWrite.Cost(TokenUsage{InputTokens: 1000, CacheCreationTokens: 200}); known {
		t.Fatal("missing cache write price must make cost unknown")
	}
	unknownRead := price
	unknownRead.CachedInputKnown = false
	if _, known := unknownRead.Cost(TokenUsage{InputTokens: 1000, CachedReadTokens: 10}); known {
		t.Fatal("missing cache read price must make cost unknown")
	}
}
