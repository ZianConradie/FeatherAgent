package cacheeconomics

import (
	"math"
	"testing"
)

func testPrice(input, cached, write float64) Price {
	return Price{
		InputPerMillion: input, OutputPerMillion: 15, CachedInputPerMillion: cached, CacheWritePerMillion: write,
		InputKnown: true, OutputKnown: true, CachedInputKnown: true, CacheWriteKnown: true,
	}
}

func decisionInput(preserve, rebuild Candidate, forecast Forecast, price Price) DecisionInput {
	return DecisionInput{
		Capability: OpenAIAutomaticCapability(),
		Price:      price,
		Forecast:   forecast,
		Preserve:   preserve,
		Rebuild:    rebuild,
	}
}

func TestDecisionLargerCachedContextCanBeCheaper(t *testing.T) {
	in := decisionInput(
		Candidate{Name: "preserve", ContextTokens: 10000, CacheableTokens: 8000, Warm: true},
		Candidate{Name: "rebuild", ContextTokens: 5000},
		Forecast{ExpectedRequests: 5, CacheHitProbability: 1},
		testPrice(3, 0.3, 3.75),
	)
	got := Decide(in)
	if got.Choice != ChoicePreserve || got.Preserve.USD >= got.Rebuild.USD {
		t.Fatalf("larger cached context should be cheaper: %+v", got)
	}
}

func TestDecisionSmallerUncachedContextCanBeCheaper(t *testing.T) {
	in := decisionInput(
		Candidate{Name: "preserve", ContextTokens: 10000, CacheableTokens: 8000, Warm: true},
		Candidate{Name: "rebuild", ContextTokens: 5000},
		Forecast{ExpectedRequests: 5, CacheHitProbability: 1},
		testPrice(3, 2.7, 3.75),
	)
	got := Decide(in)
	if got.Choice != ChoiceRebuild || got.Rebuild.USD >= got.Preserve.USD {
		t.Fatalf("smaller uncached context should be cheaper with low discount: %+v", got)
	}
}

func TestDecisionExpiredCacheFavorsRebuild(t *testing.T) {
	in := decisionInput(
		Candidate{Name: "preserve", ContextTokens: 10000, CacheableTokens: 8000, Warm: true},
		Candidate{Name: "rebuild", ContextTokens: 5000},
		Forecast{ExpectedRequests: 5, CacheHitProbability: 1, CacheExpired: true},
		testPrice(3, 0.3, 3.75),
	)
	got := Decide(in)
	if got.Choice != ChoiceRebuild || got.Preserve.CachedReadTokens != 0 {
		t.Fatalf("expired cache should have no read savings and favor rebuild: %+v", got)
	}
}

func TestDecisionUncertainCacheStateUsesConservativeDiscount(t *testing.T) {
	price := testPrice(3, 0.3, 3.75)
	certain := Decide(decisionInput(
		Candidate{Name: "preserve", ContextTokens: 10000, CacheableTokens: 8000, Warm: true},
		Candidate{Name: "rebuild", ContextTokens: 5000},
		Forecast{ExpectedRequests: 5, CacheHitProbability: 1},
		price,
	))
	uncertain := Decide(decisionInput(
		Candidate{Name: "preserve", ContextTokens: 10000, CacheableTokens: 8000, Warm: true},
		Candidate{Name: "rebuild", ContextTokens: 5000},
		Forecast{ExpectedRequests: 5, CacheHitProbability: 1, ExpirationUncertainty: 0.9},
		price,
	))
	if uncertain.Preserve.USD <= certain.Preserve.USD || uncertain.Preserve.CachedReadTokens >= certain.Preserve.CachedReadTokens {
		t.Fatalf("uncertainty must discount expected hits: certain=%+v uncertain=%+v", certain.Preserve, uncertain.Preserve)
	}
	if uncertain.Choice != ChoiceRebuild {
		t.Fatalf("conservative estimate should remove speculative cache advantage: %+v", uncertain)
	}
}

func TestDecisionCacheWritePremiumChangesChoice(t *testing.T) {
	forecast := Forecast{ExpectedRequests: 5, CacheHitProbability: 1}
	preserve := Candidate{Name: "preserve", ContextTokens: 10000, CacheableTokens: 8000, Warm: true}
	rebuild := Candidate{Name: "rebuild", ContextTokens: 6000, CacheableTokens: 6000, CacheWriteTokens: 6000}
	lowPremium := Decide(decisionInput(preserve, rebuild, forecast, testPrice(3, 0.3, 3)))
	if lowPremium.Choice != ChoiceRebuild {
		t.Fatalf("expected rebuild with non-premium cache writes: %+v", lowPremium)
	}
	highPremium := Decide(decisionInput(preserve, rebuild, forecast, testPrice(3, 0.3, 10)))
	if highPremium.Choice != ChoicePreserve {
		t.Fatalf("expected preserve when cache write premium is high: %+v", highPremium)
	}
}

func TestDecisionFutureRoundsChangeBreakEven(t *testing.T) {
	price := testPrice(3, 1.5, 6)
	preserve := Candidate{Name: "preserve", ContextTokens: 10000, CacheableTokens: 8000, Warm: true}
	rebuild := Candidate{Name: "rebuild", ContextTokens: 5000, CacheableTokens: 4000, CacheWriteTokens: 4000}
	oneRound := Decide(decisionInput(preserve, rebuild, Forecast{ExpectedRequests: 1, CacheHitProbability: 1}, price))
	if oneRound.Choice != ChoicePreserve {
		t.Fatalf("one future round should favor warm preserved cache: %+v", oneRound)
	}
	manyRounds := Decide(decisionInput(preserve, rebuild, Forecast{ExpectedRequests: 6, CacheHitProbability: 1}, price))
	if manyRounds.Choice != ChoiceRebuild {
		t.Fatalf("many future rounds amortize smaller rebuild: %+v", manyRounds)
	}
}

func TestDecisionRetrievalOverheadEliminatesApparentSavings(t *testing.T) {
	price := testPrice(3, 1.2, 3.75)
	forecast := Forecast{ExpectedRequests: 5, CacheHitProbability: 1}
	preserve := Candidate{Name: "preserve", ContextTokens: 10000, CacheableTokens: 8000, Warm: true}
	rebuild := Candidate{Name: "rebuild", ContextTokens: 5000}
	withoutRetrieval := Decide(decisionInput(preserve, rebuild, forecast, price))
	if withoutRetrieval.Choice != ChoiceRebuild {
		t.Fatalf("smaller rebuild expected cheaper before retrieval overhead: %+v", withoutRetrieval)
	}
	withRetrieval := rebuild
	withRetrieval.ExtraRequests = 1
	withRetrieval.ExtraInputTokens = 4000
	decision := Decide(decisionInput(preserve, withRetrieval, forecast, price))
	if decision.Choice != ChoicePreserve {
		t.Fatalf("retrieval overhead should eliminate rebuild advantage: %+v", decision)
	}
}

func TestDecisionUnknownPricingPreventsMonetaryConclusion(t *testing.T) {
	price := testPrice(3, 0.3, 3.75)
	price.CachedInputKnown = false
	in := decisionInput(
		Candidate{Name: "preserve", ContextTokens: 10000, CacheableTokens: 8000, Warm: true},
		Candidate{Name: "rebuild", ContextTokens: 5000},
		Forecast{ExpectedRequests: 5, CacheHitProbability: 1},
		price,
	)
	got := Decide(in)
	if got.Choice != ChoiceUnknown || got.Reason != "pricing_unknown" || got.Preserve.Known || got.Confidence != 0 {
		t.Fatalf("unknown cached pricing must not produce a conclusion: %+v", got)
	}
	// Unknown capability is also not allowed to assume guaranteed cache hits.
	unknownCap := in
	unknownCap.Price = testPrice(3, 0.3, 3.75)
	unknownCap.Capability = UnknownCapability()
	res := Decide(unknownCap)
	if res.Preserve.CachedReadTokens != 0 || math.IsNaN(res.Preserve.USD) {
		t.Fatalf("unknown capability must not assume hits: %+v", res)
	}
}

func TestDecisionCapacityPrecedesEconomics(t *testing.T) {
	price := testPrice(3, 0.1, 3)
	in := decisionInput(
		Candidate{Name: "preserve", ContextTokens: 9000, CacheableTokens: 8000, Warm: true},
		Candidate{Name: "rebuild", ContextTokens: 5000},
		Forecast{ExpectedRequests: 5, CacheHitProbability: 1},
		price,
	)
	in.ContextWindow = 8000
	got := Decide(in)
	if got.Choice != ChoiceRebuild || got.Reason != "context_capacity" || got.CapacityBlocked {
		t.Fatalf("capacity violation must force rebuild despite cheaper cache: %+v", got)
	}
	bothTooLarge := in
	bothTooLarge.Rebuild.ContextTokens = 9000
	blocked := Decide(bothTooLarge)
	if blocked.Choice != ChoiceCapacity || !blocked.CapacityBlocked || blocked.Reason != "context_capacity_exceeded" {
		t.Fatalf("both candidates exceeding capacity must block economic decision: %+v", blocked)
	}
	// Growth over future rounds also counts against capacity.
	growth := in
	growth.ContextWindow = 11000
	growth.Preserve.ContextTokens = 9000
	growth.Forecast.GrowthTokensPerRequest = 1000
	growth.Forecast.ExpectedRequests = 4
	growthDecision := Decide(growth)
	if growthDecision.Choice != ChoiceRebuild || growthDecision.Reason != "context_capacity" {
		t.Fatalf("future growth beyond window must force capacity handling: %+v", growthDecision)
	}
}
