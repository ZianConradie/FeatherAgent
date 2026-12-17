package cacheeconomics

import "math"

// Decision choices returned by Decide.
const (
	ChoicePreserve = "preserve"
	ChoiceRebuild  = "rebuild"
	ChoiceUnknown  = "unknown"
	ChoiceCapacity = "capacity"
)

// Candidate describes one context representation under economic evaluation.
// ContextTokens is the total input size for one model request; CacheableTokens
// is the subset eligible for provider cache matching. Extra requests represent
// retrieval or rebuild requests that do not carry the main context.
type Candidate struct {
	Name                string
	ContextTokens       int
	CacheableTokens     int
	Warm                bool
	CacheWriteTokens    int
	ExtraRequests       int
	ExtraInputTokens    int
	ExtraOutputTokens   int
	OneTimeInputTokens  int
	OneTimeOutputTokens int
}

// Forecast describes runtime-derived expectations. ExpectedRequests is not a
// fixed round count: callers should derive it from observed session behavior
// and expose uncertainty via ExpirationUncertainty and CacheHitProbability.
type Forecast struct {
	ExpectedRequests              float64
	GrowthTokensPerRequest        int
	CacheHitProbability           float64
	ExpirationUncertainty        float64
	CacheExpired                  bool
	ExpectedOutputTokensPerRequest int
}

// DecisionInput is the complete deterministic input for one comparison.
type DecisionInput struct {
	Capability    CacheCapability
	Price         Price
	ContextWindow int
	Forecast      Forecast
	Preserve      Candidate
	Rebuild       Candidate
}

// ExpectedCost contains estimated economics for one candidate. It is never a
// provider-reported invoice: USD is a local model estimate from normalized
// tokens and configured prices.
type ExpectedCost struct {
	USD                  float64
	Known                bool
	CapacityExceeded     bool
	Confidence           float64
	ExpectedRequests     float64
	UncachedInputTokens  float64
	CachedReadTokens     float64
	CacheCreationTokens  float64
	OutputTokens         float64
}

// Decision is the result of comparing preserve versus rebuild.
type Decision struct {
	Choice          string
	Preserve        ExpectedCost
	Rebuild         ExpectedCost
	Confidence      float64
	Reason          string
	CapacityBlocked bool
}

func clamp01(v float64) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func normalizeForecast(f Forecast) Forecast {
	if f.ExpectedRequests <= 0 || math.IsNaN(f.ExpectedRequests) {
		f.ExpectedRequests = 1
	}
	if f.GrowthTokensPerRequest < 0 {
		f.GrowthTokensPerRequest = 0
	}
	if f.ExpectedOutputTokensPerRequest < 0 {
		f.ExpectedOutputTokensPerRequest = 0
	}
	f.CacheHitProbability = clamp01(f.CacheHitProbability)
	f.ExpirationUncertainty = clamp01(f.ExpirationUncertainty)
	return f
}

func candidateMaxContext(c Candidate, f Forecast) int {
	rounds := int(math.Ceil(f.ExpectedRequests))
	if rounds < 1 {
		rounds = 1
	}
	max := c.ContextTokens + f.GrowthTokensPerRequest*(rounds-1)
	if max < 0 {
		max = 0
	}
	return max
}

func estimateCandidateCost(in DecisionInput, f Forecast, c Candidate, capability CacheCapability) ExpectedCost {
	requests := f.ExpectedRequests
	capacityExceeded := in.ContextWindow > 0 && candidateMaxContext(c, f) > in.ContextWindow
	result := ExpectedCost{
		ExpectedRequests: requests,
		CapacityExceeded: capacityExceeded,
	}
	if requests <= 0 {
		requests = 1
	}

	cacheable := c.CacheableTokens
	if cacheable < 0 {
		cacheable = 0
	}
	if cacheable > c.ContextTokens {
		cacheable = c.ContextTokens
	}

	// Unknown cache behavior cannot support a speculative reuse assumption.
	baseHit := f.CacheHitProbability
	if capability.Support == SupportUnknown || capability.Support == SupportUnsupported || cacheable == 0 {
		baseHit = 0
	}
	if !c.Warm && c.CacheWriteTokens <= 0 {
		baseHit = 0
	}
	if c.Warm && f.CacheExpired {
		baseHit = 0
	}
	uncertainty := f.ExpirationUncertainty
	hitProbability := baseHit * (1 - uncertainty)

	readRequests := requests
	writeTokens := float64(0)
	if c.Warm {
		// A warm cache may also require an explicit refresh write.
		writeTokens = float64(maxInt(c.CacheWriteTokens, 0))
	} else if c.CacheWriteTokens > 0 {
		// Building the cache happens on the first request; only subsequent
		// requests can benefit from cache reads.
		readRequests = math.Max(requests-1, 0)
		writeTokens = float64(c.CacheWriteTokens)
	}

	baselineInput := float64(c.ContextTokens)*requests +
		float64(f.GrowthTokensPerRequest)*requests*(requests-1)/2
	cachedRead := float64(cacheable) * hitProbability * readRequests
	if writeTokens > baselineInput {
		writeTokens = baselineInput
	}
	if cachedRead > baselineInput-writeTokens {
		cachedRead = math.Max(baselineInput-writeTokens, 0)
	}
	uncachedInput := baselineInput - cachedRead - writeTokens
	if uncachedInput < 0 {
		uncachedInput = 0
	}

	outputTokens := float64(f.ExpectedOutputTokensPerRequest) * requests
	extraRequests := maxInt(c.ExtraRequests, 0)
	if extraRequests > 0 {
		uncachedInput += float64(maxInt(c.ExtraInputTokens, 0)) * float64(extraRequests)
		outputTokens += float64(maxInt(c.ExtraOutputTokens, 0)) * float64(extraRequests)
	}
	uncachedInput += float64(maxInt(c.OneTimeInputTokens, 0))
	outputTokens += float64(maxInt(c.OneTimeOutputTokens, 0))

	result.UncachedInputTokens = uncachedInput
	result.CachedReadTokens = cachedRead
	result.CacheCreationTokens = writeTokens
	result.OutputTokens = outputTokens

	known := true
	var totalUSD float64
	if uncachedInput > 0 {
		if !in.Price.InputKnown {
			known = false
		} else {
			totalUSD += uncachedInput * in.Price.InputPerMillion
		}
	}
	if cachedRead > 0 {
		if !in.Price.CachedInputKnown {
			known = false
		} else {
			totalUSD += cachedRead * in.Price.CachedInputPerMillion
		}
	}
	if writeTokens > 0 {
		if !in.Price.CacheWriteKnown {
			known = false
		} else {
			totalUSD += writeTokens * in.Price.CacheWritePerMillion
		}
	}
	if outputTokens > 0 {
		if !in.Price.OutputKnown {
			known = false
		} else {
			totalUSD += outputTokens * in.Price.OutputPerMillion
		}
	}
	result.USD = totalUSD / 1_000_000
	result.Known = known
	if known {
		result.Confidence = clamp01(1 - uncertainty*0.5)
	} else {
		result.Confidence = 0
	}
	return result
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// Decide compares preserving the existing cache-compatible prefix against
// rebuilding a smaller context. Context capacity is enforced before monetary
// comparison: no cache discount can justify exceeding the model window.
func Decide(in DecisionInput) Decision {
	forecast := normalizeForecast(in.Forecast)
	preserve := estimateCandidateCost(in, forecast, in.Preserve, in.Capability)
	rebuild := estimateCandidateCost(in, forecast, in.Rebuild, in.Capability)
	decision := Decision{
		Preserve: preserve,
		Rebuild:  rebuild,
	}
	if in.ContextWindow > 0 {
		if preserve.CapacityExceeded && rebuild.CapacityExceeded {
			decision.Choice = ChoiceCapacity
			decision.Reason = "context_capacity_exceeded"
			decision.CapacityBlocked = true
			return decision
		}
		if preserve.CapacityExceeded {
			decision.Choice = ChoiceRebuild
			decision.Reason = "context_capacity"
			if rebuild.Known {
				decision.Confidence = rebuild.Confidence
			}
			return decision
		}
		if rebuild.CapacityExceeded {
			decision.Choice = ChoicePreserve
			decision.Reason = "context_capacity"
			if preserve.Known {
				decision.Confidence = preserve.Confidence
			}
			return decision
		}
	}
	if !preserve.Known || !rebuild.Known {
		decision.Choice = ChoiceUnknown
		decision.Reason = "pricing_unknown"
		decision.Confidence = 0
		return decision
	}
	decision.Confidence = math.Min(preserve.Confidence, rebuild.Confidence)
	if preserve.USD < rebuild.USD {
		decision.Choice = ChoicePreserve
		decision.Reason = "expected_cost_preserve"
	} else if rebuild.USD < preserve.USD {
		decision.Choice = ChoiceRebuild
		decision.Reason = "expected_cost_rebuild"
	} else {
		// Avoid rewriting a valid prefix for an economic tie.
		decision.Choice = ChoicePreserve
		decision.Reason = "expected_cost_tie"
	}
	return decision
}
