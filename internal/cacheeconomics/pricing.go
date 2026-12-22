package cacheeconomics

// Price contains per-million-token prices for one model/provider combination.
// Known flags are separate from the numeric values so an omitted price can
// never be mistaken for a free request.
type Price struct {
	InputPerMillion       float64
	OutputPerMillion      float64
	CachedInputPerMillion float64
	CacheWritePerMillion  float64

	InputKnown       bool
	OutputKnown      bool
	CachedInputKnown bool
	CacheWriteKnown  bool
}

// TokenUsage is the normalized accounting unit used by the cost engine.
// CachedReadTokens and CacheCreationTokens are subsets of InputTokens; they
// must never be added again as if they were independent prompt tokens.
type TokenUsage struct {
	InputTokens         int
	CachedReadTokens    int
	UncachedInputTokens int
	CacheCreationTokens int
	OutputTokens        int
	CachedKnown         bool
	CacheCreationKnown  bool
}

// Normalize guarantees cached/creation tokens never exceed total input and
// derives uncached input without double counting.
func (u TokenUsage) Normalized() TokenUsage {
	if u.InputTokens < 0 {
		u.InputTokens = 0
	}
	if u.CachedReadTokens < 0 {
		u.CachedReadTokens = 0
	}
	if u.CacheCreationTokens < 0 {
		u.CacheCreationTokens = 0
	}
	if u.CachedReadTokens+u.CacheCreationTokens > u.InputTokens {
		// Provider reporting can be inconsistent. Preserve the explicitly
		// reported cached subset first and clamp creation so the normalized
		// total never double counts input.
		if u.CachedReadTokens > u.InputTokens {
			u.CachedReadTokens = u.InputTokens
		}
		remaining := u.InputTokens - u.CachedReadTokens
		if u.CacheCreationTokens > remaining {
			u.CacheCreationTokens = remaining
		}
	}
	u.UncachedInputTokens = u.InputTokens - u.CachedReadTokens - u.CacheCreationTokens
	if u.OutputTokens < 0 {
		u.OutputTokens = 0
	}
	return u
}

// Cost computes the locally calculated monetary cost for normalized usage.
// known is false whenever a non-zero token category lacks a configured price.
func (p Price) Cost(usage TokenUsage) (usd float64, known bool) {
	usage = usage.Normalized()
	known = true
	var total float64
	if usage.UncachedInputTokens > 0 || usage.InputTokens > 0 {
		if !p.InputKnown {
			known = false
		} else {
			total += float64(usage.UncachedInputTokens) * p.InputPerMillion
		}
	}
	if usage.CachedReadTokens > 0 {
		if !p.CachedInputKnown {
			known = false
		} else {
			total += float64(usage.CachedReadTokens) * p.CachedInputPerMillion
		}
	}
	if usage.CacheCreationTokens > 0 {
		if !p.CacheWriteKnown {
			known = false
		} else {
			total += float64(usage.CacheCreationTokens) * p.CacheWritePerMillion
		}
	}
	if usage.OutputTokens > 0 {
		if !p.OutputKnown {
			known = false
		} else {
			total += float64(usage.OutputTokens) * p.OutputPerMillion
		}
	}
	return total / 1_000_000, known
}

// CostForTokens is a small helper for candidate cost estimation.
func (p Price) CostForTokens(input, cachedRead, cacheCreation, output int, needCached, needWrite bool) (float64, bool) {
	usage := TokenUsage{InputTokens: input, CachedReadTokens: cachedRead, CacheCreationTokens: cacheCreation, OutputTokens: output}
	usage = usage.Normalized()
	if !needCached && usage.CachedReadTokens > 0 {
		// Caller may intentionally evaluate a no-hit scenario; the token usage
		// should already reflect that.
		needCached = true
	}
	if !needWrite && usage.CacheCreationTokens > 0 {
		needWrite = true
	}
	known := true
	var total float64
	if usage.UncachedInputTokens > 0 || usage.InputTokens > 0 {
		if !p.InputKnown {
			known = false
		} else {
			total += float64(usage.UncachedInputTokens) * p.InputPerMillion
		}
	}
	if usage.CachedReadTokens > 0 || (needCached && usage.CachedReadTokens == 0) {
		if !p.CachedInputKnown {
			known = false
		} else {
			total += float64(usage.CachedReadTokens) * p.CachedInputPerMillion
		}
	}
	if usage.CacheCreationTokens > 0 || (needWrite && usage.CacheCreationTokens == 0) {
		if !p.CacheWriteKnown {
			known = false
		} else {
			total += float64(usage.CacheCreationTokens) * p.CacheWritePerMillion
		}
	}
	if usage.OutputTokens > 0 {
		if !p.OutputKnown {
			known = false
		} else {
			total += float64(usage.OutputTokens) * p.OutputPerMillion
		}
	}
	return total / 1_000_000, known
}
