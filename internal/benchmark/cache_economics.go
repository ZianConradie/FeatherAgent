package benchmark

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/cacheeconomics"
	"github.com/featheragent/featheragent/internal/usage"
)

// CacheEconomicsMetrics is one deterministic scripted cache simulation. These
// are NOT real provider measurements and do not claim real-world savings.
// Expected* fields are calculated independently from the production
// keepalive scheduler path and verified against the observed totals.
type CacheEconomicsMetrics struct {
	Scenario                           string             `json:"scenario"`
	Description                        string             `json:"description"`
	ScriptedSimulation                 bool               `json:"scripted_simulation"`
	SimulationNote                     string             `json:"simulation_note"`
	MainRequests                       int                `json:"main_requests"`
	SubagentRequests                   int                `json:"subagent_requests"`
	AdditionalRequests                 int                `json:"additional_request_overhead"`
	ProviderCalls                      int                `json:"provider_calls"`
	InputTokens                        int64              `json:"input_tokens"`
	OutputTokens                       int64              `json:"output_tokens"`
	CachedInputTokens                  int64              `json:"cached_input_tokens"`
	UncachedInputTokens                int64              `json:"uncached_input_tokens"`
	CacheCreationTokens                int64              `json:"cache_creation_tokens"`
	SimulatedCostUSD                   float64            `json:"simulated_cost_usd"`
	CostKnown                          bool               `json:"cost_known"`
	EstimatedSavingsUSD                float64            `json:"estimated_cache_savings_usd"`
	SavingsKnown                       bool               `json:"savings_known"`
	KeepaliveRequests                  int                `json:"keepalive_requests"`
	KeepaliveCostUSD                   float64            `json:"keepalive_cost_usd"`
	EstimatedNetKeepaliveSavings       float64            `json:"estimated_net_keepalive_savings_usd"`
	DecisionChecks                     int                `json:"decision_checks"`
	DecisionMatches                    int                `json:"decision_matches"`
	DecisionAccuracy                   float64            `json:"decision_accuracy"`
	CumulativeStrategyCostsUSD         map[string]float64 `json:"cumulative_strategy_costs_usd"`
	ExpectedProviderCalls              int                `json:"expected_provider_calls"`
	ExpectedInputTokens                int64              `json:"expected_input_tokens"`
	ExpectedOutputTokens               int64              `json:"expected_output_tokens"`
	ExpectedCachedInputTokens          int64              `json:"expected_cached_input_tokens"`
	ExpectedUncachedInputTokens        int64              `json:"expected_uncached_input_tokens"`
	ExpectedCacheCreationTokens        int64              `json:"expected_cache_creation_tokens"`
	ExpectedSimulatedCostUSD           float64            `json:"expected_simulated_cost_usd"`
	ExpectedCostKnown                  bool               `json:"expected_cost_known"`
	ExpectedEstimatedSavingsUSD        float64            `json:"expected_estimated_cache_savings_usd"`
	ExpectedSavingsKnown               bool               `json:"expected_savings_known"`
	ExpectedKeepaliveRequests          int                `json:"expected_keepalive_requests"`
	ExpectedKeepaliveCostUSD           float64            `json:"expected_keepalive_cost_usd"`
	ExpectedNetKeepaliveSavings        float64            `json:"expected_net_keepalive_savings_usd"`
	ExpectedCumulativeStrategyCostsUSD map[string]float64 `json:"expected_cumulative_strategy_costs_usd"`
	ExpectedMatchesActual              bool               `json:"expected_matches_actual"`
	LocalProcessingLatency             time.Duration      `json:"local_processing_latency"`
	LocalProcessingLatencyMicros       int64              `json:"local_processing_latency_micros"`
	IncrementalAllocBytes              uint64             `json:"incremental_alloc_bytes"`
	RetainedHeapDeltaBytes             int64              `json:"retained_heap_delta_bytes"`
}

type cacheEconomicsScenario struct {
	Name           string
	Description    string
	Price          cacheeconomics.Price
	Capability     cacheeconomics.CacheCapability
	Rounds         int
	PrefixTokens   int
	WorkingTokens  int
	GrowthPerRound int
	RoundInterval  time.Duration
	Lifetime       time.Duration
	RebuildEvery   int
	IdleAfter      int
	IdlePeriod     time.Duration
	Keepalive      bool
	SubagentRounds int
	Decision       cacheeconomics.DecisionInput
	ExpectedChoice string
}

func benchmarkPrice(input, cached, write float64, cachedKnown, writeKnown bool) cacheeconomics.Price {
	return cacheeconomics.Price{
		InputPerMillion: input, OutputPerMillion: 20,
		CachedInputPerMillion: cached, CacheWritePerMillion: write,
		InputKnown: true, OutputKnown: true,
		CachedInputKnown: cachedKnown, CacheWriteKnown: writeKnown,
	}
}

func benchmarkCapability(lifetime time.Duration, refreshSupported bool) cacheeconomics.CacheCapability {
	return cacheeconomics.CacheCapability{
		Support: cacheeconomics.SupportExplicit, Matching: cacheeconomics.MatchingPrefix,
		Explicit: true, Lifetime: lifetime, LifetimeKnown: lifetime > 0, LifetimeBehavior: "ttl",
		RefreshSupported: refreshSupported, RefreshKnown: true,
		UsageFields: []string{"usage.cache_read_input_tokens", "usage.cache_creation_input_tokens"},
		Source:      "synthetic scripted benchmark capability (not a real provider)",
	}
}

func decisionPreset(kind string, price cacheeconomics.Price) (cacheeconomics.DecisionInput, string) {
	capability := benchmarkCapability(10*time.Minute, false)
	preserve := cacheeconomics.Candidate{Name: "preserve", ContextTokens: 10000, CacheableTokens: 8000, Warm: true}
	rebuild := cacheeconomics.Candidate{Name: "rebuild", ContextTokens: 5000}
	forecast := cacheeconomics.Forecast{ExpectedRequests: 5, CacheHitProbability: 1}
	switch kind {
	case "expired":
		forecast.CacheExpired = true
		return cacheeconomics.DecisionInput{Capability: capability, Price: price, Forecast: forecast, Preserve: preserve, Rebuild: rebuild}, cacheeconomics.ChoiceRebuild
	case "write_premium":
		rebuild = cacheeconomics.Candidate{Name: "rebuild", ContextTokens: 6000, CacheableTokens: 6000, CacheWriteTokens: 6000}
		return cacheeconomics.DecisionInput{Capability: capability, Price: price, Forecast: forecast, Preserve: preserve, Rebuild: rebuild}, cacheeconomics.ChoicePreserve
	default:
		in := cacheeconomics.DecisionInput{Capability: capability, Price: price, Forecast: forecast, Preserve: preserve, Rebuild: rebuild}
		return in, cacheeconomics.Decide(in).Choice
	}
}

func cacheEconomicsScenarios() []cacheEconomicsScenario {
	high := benchmarkPrice(10, 1, 12.5, true, true)
	low := benchmarkPrice(10, 9, 12.5, true, true)
	writePremium := benchmarkPrice(10, 1, 30, true, true)
	keepalivePrice := benchmarkPrice(10, 1, 2, true, true)
	unknown := benchmarkPrice(10, 0, 0, false, false)
	highDecision, _ := decisionPreset("high", high)
	lowDecision, _ := decisionPreset("low", low)
	expiredDecision, _ := decisionPreset("expired", high)
	writeDecision, _ := decisionPreset("write_premium", writePremium)
	unknownDecision, _ := decisionPreset("unknown", unknown)
	keepDecision, _ := decisionPreset("high", keepalivePrice)
	return []cacheEconomicsScenario{
		{Name: "stable_cached_prefix", Description: "Stable warm prefix with incremental appended messages", Price: high, Capability: benchmarkCapability(10*time.Minute, false), Rounds: 6, PrefixTokens: 10000, WorkingTokens: 2000, GrowthPerRound: 100, RoundInterval: time.Minute, Lifetime: 10 * time.Minute, Decision: highDecision, ExpectedChoice: cacheeconomics.ChoicePreserve},
		{Name: "growing_conversation", Description: "Growing conversation with high cache discount", Price: high, Capability: benchmarkCapability(10*time.Minute, false), Rounds: 8, PrefixTokens: 6000, WorkingTokens: 1000, GrowthPerRound: 800, RoundInterval: time.Minute, Lifetime: 10 * time.Minute, Decision: highDecision, ExpectedChoice: cacheeconomics.ChoicePreserve},
		{Name: "frequent_context_rebuilding", Description: "Periodic compaction/rebuild invalidates warm prefixes", Price: high, Capability: benchmarkCapability(10*time.Minute, false), Rounds: 8, PrefixTokens: 8000, WorkingTokens: 1000, GrowthPerRound: 300, RoundInterval: time.Minute, Lifetime: 10 * time.Minute, RebuildEvery: 2, Decision: expiredDecision, ExpectedChoice: cacheeconomics.ChoiceRebuild},
		{Name: "cache_expiration", Description: "Requests spaced beyond cache lifetime force rewrites", Price: high, Capability: benchmarkCapability(3*time.Minute, false), Rounds: 5, PrefixTokens: 9000, WorkingTokens: 1000, GrowthPerRound: 200, RoundInterval: 4 * time.Minute, Lifetime: 3 * time.Minute, Decision: expiredDecision, ExpectedChoice: cacheeconomics.ChoiceRebuild},
		{Name: "high_cache_discount", Description: "High cache read discount favors preserving a larger cached prefix", Price: high, Capability: benchmarkCapability(10*time.Minute, false), Rounds: 6, PrefixTokens: 9000, WorkingTokens: 1000, GrowthPerRound: 150, RoundInterval: time.Minute, Lifetime: 10 * time.Minute, Decision: highDecision, ExpectedChoice: cacheeconomics.ChoicePreserve},
		{Name: "low_cache_discount", Description: "Low cache read discount favors rebuilding smaller context", Price: low, Capability: benchmarkCapability(10*time.Minute, false), Rounds: 6, PrefixTokens: 9000, WorkingTokens: 1000, GrowthPerRound: 150, RoundInterval: time.Minute, Lifetime: 10 * time.Minute, Decision: lowDecision, ExpectedChoice: cacheeconomics.ChoiceRebuild},
		{Name: "cache_write_premium", Description: "High cache write price penalizes rebuilding/recreating cache", Price: writePremium, Capability: benchmarkCapability(10*time.Minute, false), Rounds: 5, PrefixTokens: 8000, WorkingTokens: 1000, GrowthPerRound: 100, RoundInterval: time.Minute, Lifetime: 10 * time.Minute, Decision: writeDecision, ExpectedChoice: cacheeconomics.ChoicePreserve},
		{Name: "unknown_pricing", Description: "Missing cache pricing prevents unsupported monetary conclusions", Price: unknown, Capability: benchmarkCapability(10*time.Minute, false), Rounds: 4, PrefixTokens: 7000, WorkingTokens: 1000, GrowthPerRound: 100, RoundInterval: time.Minute, Lifetime: 10 * time.Minute, Decision: unknownDecision, ExpectedChoice: cacheeconomics.ChoiceUnknown},
		{Name: "optional_keepalive", Description: "Explicitly enabled production scheduler refreshes before expiration across an idle gap", Price: keepalivePrice, Capability: benchmarkCapability(5*time.Minute, true), Rounds: 4, PrefixTokens: 8000, WorkingTokens: 1000, GrowthPerRound: 100, RoundInterval: time.Minute, Lifetime: 5 * time.Minute, IdleAfter: 1, IdlePeriod: 7 * time.Minute, Keepalive: true, Decision: keepDecision, ExpectedChoice: cacheeconomics.ChoicePreserve},
		{Name: "long_idle_period", Description: "Long idle gap lets cache expire without refresh", Price: high, Capability: benchmarkCapability(5*time.Minute, false), Rounds: 4, PrefixTokens: 8000, WorkingTokens: 1000, GrowthPerRound: 100, RoundInterval: time.Minute, Lifetime: 5 * time.Minute, IdleAfter: 1, IdlePeriod: 20 * time.Minute, Decision: expiredDecision, ExpectedChoice: cacheeconomics.ChoiceRebuild},
		{Name: "subagent_requests", Description: "Main and isolated subagent request streams share no cache state", Price: high, Capability: benchmarkCapability(10*time.Minute, false), Rounds: 4, PrefixTokens: 7000, WorkingTokens: 1000, GrowthPerRound: 100, RoundInterval: time.Minute, Lifetime: 10 * time.Minute, SubagentRounds: 3, Decision: highDecision, ExpectedChoice: cacheeconomics.ChoicePreserve},
	}
}

func simulationRequest(partition string, depth int, growth int) agent.Request {
	prefix := "stable-prefix:" + strings.Repeat("p", 2048)
	msgs := []agent.Message{{Role: "system", Content: prefix}, {Role: "user", Content: "start"}}
	for i := 0; i < depth; i++ {
		msgs = append(msgs, agent.Message{Role: "assistant", Content: fmt.Sprintf("step-%d", i)}, agent.Message{Role: "user", Content: strings.Repeat("g", 128+growth%64)})
	}
	return agent.Request{Model: "bench", Effort: "medium", Messages: msgs, Tools: []agent.ToolSpec{{Name: "tool", Description: partition, Parameters: json.RawMessage(`{"type":"object"}`)}}}
}

func usagePricingFromCachePrice(price cacheeconomics.Price) usage.Pricing {
	return usage.Pricing{
		InputPerMillion: price.InputPerMillion, OutputPerMillion: price.OutputPerMillion,
		CachedPerMillion: price.CachedInputPerMillion, CacheWritePerMillion: price.CacheWritePerMillion,
		Known:          price.InputKnown && price.OutputKnown,
		HasCachedPrice: price.CachedInputKnown, HasCacheWritePrice: price.CacheWriteKnown,
	}
}

func scenarioLifetime(scenario cacheEconomicsScenario) time.Duration {
	if scenario.Lifetime > 0 {
		return scenario.Lifetime
	}
	if scenario.Capability.Lifetime > 0 {
		return scenario.Capability.Lifetime
	}
	return 10 * time.Minute
}

func scenarioKeepaliveConfig(scenario cacheEconomicsScenario) cacheeconomics.KeepaliveConfig {
	lifetime := scenarioLifetime(scenario)
	lead := lifetime / 4
	if lead > time.Minute {
		lead = time.Minute
	}
	if lead <= 0 {
		lead = lifetime / 2
	}
	minInterval := lifetime / 5
	if minInterval <= 0 {
		minInterval = time.Second
	}
	return cacheeconomics.KeepaliveConfig{
		Enabled:              scenario.Keepalive && scenario.Capability.RefreshSupported,
		MaxIdle:              10 * lifetime,
		MinInterval:          minInterval,
		MaxRequests:          3,
		MaxRequestsPerHour:   4,
		MaxSpendUSD:          1.0,
		ContinueProbability:  1,
		ExpectedOutputTokens: 1,
		RefreshLead:          lead,
		RequestTimeout:       time.Second,
	}
}

func rawRefreshUsage(prefixTokens int) cacheeconomics.RawUsage {
	return cacheeconomics.RawUsage{
		InputTokens:              0,
		OutputTokens:             1,
		CacheReadInputTokens:     prefixTokens,
		CacheReadReported:        true,
		CacheCreationInputTokens: 0,
		CacheCreationReported:    true,
	}
}

func runCacheEconomicsScenario(t *testing.T, scenario cacheEconomicsScenario) CacheEconomicsMetrics {
	t.Helper()
	var before runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	started := time.Now()

	start := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	clock := cacheeconomics.NewFakeClock(start)
	observer := cacheeconomics.NewObserver(cacheeconomics.ObserverOptions{
		Now:          func() time.Time { return clock.Now() },
		Capabilities: func(provider, model string) cacheeconomics.CacheCapability { return scenario.Capability },
	})
	defer observer.Close()
	tracker, err := usage.NewTracker(nil)
	if err != nil {
		t.Fatal(err)
	}
	tracker.SetSession(scenario.Name)
	tracker.SetPricing(map[string]usage.Pricing{"bench": usagePricingFromCachePrice(scenario.Price)})
	partition := cacheeconomics.Partition{Provider: "scripted", Account: "simulated", Model: "bench", SessionID: scenario.Name}
	decisionChecks, decisionMatches := 0, 0
	contextTokens := scenario.PrefixTokens + scenario.WorkingTokens
	prefixTokens := scenario.PrefixTokens
	warm := false
	var expires time.Time
	interval := scenario.RoundInterval
	if interval <= 0 {
		interval = time.Minute
	}
	lifetime := scenarioLifetime(scenario)
	additionalRequests := 0
	refreshPrefixTokens := prefixTokens
	keepaliveRecords := 0

	scheduler := cacheeconomics.NewKeepaliveScheduler(cacheeconomics.KeepaliveOptions{
		Config:     scenarioKeepaliveConfig(scenario),
		Clock:      clock,
		Observer:   observer,
		Capability: scenario.Capability,
		Price:      scenario.Price,
		Partition:  partition,
		Refresh: func(ctx context.Context, rc cacheeconomics.RefreshContext) (cacheeconomics.RefreshUsage, error) {
			prefix := refreshPrefixTokens
			return cacheeconomics.RefreshUsage{RawUsage: rawRefreshUsage(prefix), Reported: true}, nil
		},
		Recorder: func(record cacheeconomics.RefreshRecord) {
			keepaliveRecords++
			additionalRequests++
			if record.Err == "" && record.CachedReadTokens > 0 && record.CostKnown {
				warm = true
				if lifetime > 0 {
					expires = record.At.Add(lifetime)
				}
			}
			net := record.EstimatedNetSavingsUSD
			if err := tracker.RecordCall(usage.Call{
				SessionID: scenario.Name, AgentID: record.AgentID, Model: "bench", Category: "cache-keepalive",
				InputTokens: record.InputTokens, OutputTokens: record.OutputTokens,
				CachedTokens: record.CachedReadTokens, CacheCreationTokens: record.CacheCreationTokens,
				CachedKnown: record.CachedKnown, CacheCreationKnown: record.CacheCreationKnown, Reported: record.Reported,
				ProviderCostUSD:                 record.ProviderCostUSD,
				EstimatedNetKeepaliveSavingsUSD: &net,
			}); err != nil {
				t.Errorf("record keepalive usage: %v", err)
			}
		},
	})
	defer scheduler.Close()

	advanceTo := func(target time.Time) {
		for i := 0; i < 16; i++ {
			due, ok := scheduler.NextRefreshAt()
			if !ok || due.After(target) {
				break
			}
			now := clock.Now()
			if due.After(now) {
				clock.Advance(due.Sub(now))
			}
			scheduler.Wait()
		}
		now := clock.Now()
		if target.After(now) {
			clock.Advance(target.Sub(now))
			scheduler.Wait()
		}
	}

	for round := 0; round < scenario.Rounds; round++ {
		if round > 0 {
			target := clock.Now().Add(interval)
			if scenario.IdleAfter > 0 && round == scenario.IdleAfter+1 {
				target = target.Add(scenario.IdlePeriod)
			}
			advanceTo(target)
			if scenario.RebuildEvery > 0 && round%scenario.RebuildEvery == 0 {
				if err := tracker.RecordCall(usage.Call{SessionID: scenario.Name, Model: "bench", Category: "compaction", InputTokens: 1200, OutputTokens: 120, Reported: true}); err != nil {
					t.Fatal(err)
				}
				additionalRequests++
				observer.InvalidateAgent(partition, "")
				// Keep the production scheduler informed of invalidation so a
				// pending timer is cancelled (matching runtime hooks).
				scheduler.Observe()
				contextTokens = scenario.PrefixTokens/2 + scenario.WorkingTokens/2
				prefixTokens = scenario.PrefixTokens / 2
				warm = false
				expires = time.Time{}
			}
			contextTokens += scenario.GrowthPerRound
			prefixTokens += scenario.GrowthPerRound / 10
			if prefixTokens > contextTokens {
				prefixTokens = contextTokens
			}
		}
		now := clock.Now()
		if warm && !now.Before(expires) {
			warm = false
		}
		scheduler.BeginRequest()
		refreshPrefixTokens = prefixTokens
		req := simulationRequest(scenario.Name, round, scenario.GrowthPerRound)
		obs := observer.ObserveRequest(partition, "", "main", req)
		cached, creation := 0, 0
		if warm {
			cached = prefixTokens
		} else {
			creation = prefixTokens
		}
		if cached+creation > contextTokens {
			cached = contextTokens
			creation = 0
		}
		uncached := contextTokens - cached - creation
		if uncached < 0 {
			uncached = 0
		}
		output := 80
		normalized := cacheeconomics.TokenUsage{
			InputTokens: contextTokens, CachedReadTokens: cached, CacheCreationTokens: creation,
			UncachedInputTokens: uncached, OutputTokens: output, CachedKnown: true, CacheCreationKnown: true,
		}
		observer.ObserveNormalizedUsage(obs, normalized, true, nil)
		warm = cached > 0 || creation > 0
		if lifetime > 0 && warm {
			expires = now.Add(lifetime)
		} else {
			expires = time.Time{}
		}
		if err := tracker.RecordCall(usage.Call{
			SessionID: scenario.Name, Model: "bench", Category: "main",
			InputTokens: contextTokens, OutputTokens: output, CachedTokens: cached,
			CacheCreationTokens: creation, CachedKnown: true, CacheCreationKnown: true, Reported: true,
		}); err != nil {
			t.Fatal(err)
		}
		scheduler.EndRequest()
		decisionChecks++
		if cacheeconomics.Decide(scenario.Decision).Choice == scenario.ExpectedChoice {
			decisionMatches++
		}
	}

	for round := 0; round < scenario.SubagentRounds; round++ {
		advanceTo(clock.Now().Add(interval))
		subReq := simulationRequest(scenario.Name+"-sub", round, 0)
		subObs := observer.ObserveRequest(partition, "worker-1", "subagent", subReq)
		subPrefix := scenario.PrefixTokens / 2
		subContext := subPrefix + 500 + round*100
		subCached, subCreation := 0, 0
		if round == 0 {
			subCreation = subPrefix
		} else {
			subCached = subPrefix
		}
		subUncached := subContext - subCached - subCreation
		if subUncached < 0 {
			subUncached = 0
		}
		observer.ObserveNormalizedUsage(subObs, cacheeconomics.TokenUsage{
			InputTokens: subContext, CachedReadTokens: subCached, CacheCreationTokens: subCreation,
			UncachedInputTokens: subUncached, OutputTokens: 60, CachedKnown: true, CacheCreationKnown: true,
		}, true, nil)
		if err := tracker.RecordCall(usage.Call{
			SessionID: scenario.Name, AgentID: "worker-1", Model: "bench", Category: "subagent",
			InputTokens: subContext, OutputTokens: 60, CachedTokens: subCached,
			CacheCreationTokens: subCreation, CachedKnown: true, CacheCreationKnown: true, Reported: true,
		}); err != nil {
			t.Fatal(err)
		}
	}

	now := clock.Now()
	snapshot := tracker.Snapshot(now)
	session := snapshot.Session
	expected := expectedCacheEconomicsScenario(scenario)
	metrics := CacheEconomicsMetrics{
		Scenario: scenario.Name, Description: scenario.Description,
		ScriptedSimulation: true, SimulationNote: "Deterministic scripted cache simulation with synthetic pricing using the production keepalive scheduler; not a real provider measurement and not a claim of real-world savings",
		MainRequests: scenario.Rounds, SubagentRequests: scenario.SubagentRounds,
		AdditionalRequests: additionalRequests,
		ProviderCalls:      int(session.Calls),
		InputTokens:        session.InputTokens, OutputTokens: session.OutputTokens,
		CachedInputTokens: session.CachedTokens, UncachedInputTokens: session.UncachedTokens,
		CacheCreationTokens: session.CacheCreationTokens,
		SimulatedCostUSD:    session.CostUSD, CostKnown: session.CostKnown && session.Calls > 0,
		EstimatedSavingsUSD: session.EstimatedCacheSavingsUSD,
		SavingsKnown:        session.CacheEconomicsUnknownCalls == 0 && session.Calls > 0,
		KeepaliveRequests:   int(session.KeepaliveCalls), KeepaliveCostUSD: session.KeepaliveCostUSD,
		EstimatedNetKeepaliveSavings: session.EstimatedNetKeepaliveSavingsUSD,
		DecisionChecks:               decisionChecks, DecisionMatches: decisionMatches,
		CumulativeStrategyCostsUSD: map[string]float64{
			"actual":           session.CostUSD,
			"preserve_context": session.EstimatedPreserveCostUSD,
			"rebuild_context":  session.EstimatedRebuildCostUSD,
		},
		ExpectedProviderCalls:       expected.providerCalls,
		ExpectedInputTokens:         expected.inputTokens,
		ExpectedOutputTokens:        expected.outputTokens,
		ExpectedCachedInputTokens:   expected.cachedInputTokens,
		ExpectedUncachedInputTokens: expected.uncachedInputTokens,
		ExpectedCacheCreationTokens: expected.cacheCreationTokens,
		ExpectedSimulatedCostUSD:    expected.costUSD,
		ExpectedCostKnown:           expected.costKnown,
		ExpectedEstimatedSavingsUSD: expected.savingsUSD,
		ExpectedSavingsKnown:        expected.savingsKnown,
		ExpectedKeepaliveRequests:   expected.keepaliveRequests,
		ExpectedKeepaliveCostUSD:    expected.keepaliveCostUSD,
		ExpectedNetKeepaliveSavings: expected.netKeepaliveSavingsUSD,
		ExpectedCumulativeStrategyCostsUSD: map[string]float64{
			"actual":           expected.costUSD,
			"preserve_context": expected.preserveCostUSD,
			"rebuild_context":  expected.rebuildCostUSD,
		},
	}
	if keepaliveRecords != int(session.KeepaliveCalls) {
		t.Errorf("%s: recorded keepalive calls=%d tracker=%d", scenario.Name, keepaliveRecords, session.KeepaliveCalls)
	}
	if expected.decisionChecks != decisionChecks || expected.decisionMatches != decisionMatches {
		t.Errorf("%s: decision checks=%d matches=%d, expected %d/%d", scenario.Name, decisionChecks, decisionMatches, expected.decisionChecks, expected.decisionMatches)
	}
	metrics.ExpectedMatchesActual = expectedMatchesMetrics(metrics, expected, t, scenario.Name)
	if metrics.DecisionChecks > 0 {
		metrics.DecisionAccuracy = float64(metrics.DecisionMatches) / float64(metrics.DecisionChecks)
	}
	latency := time.Since(started)
	var after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&after)
	if after.TotalAlloc > before.TotalAlloc {
		metrics.IncrementalAllocBytes = after.TotalAlloc - before.TotalAlloc
	}
	metrics.RetainedHeapDeltaBytes = int64(after.HeapAlloc) - int64(before.HeapAlloc)
	metrics.LocalProcessingLatency = latency
	metrics.LocalProcessingLatencyMicros = latency.Microseconds()
	return metrics
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func approxEqual(a, b float64) bool {
	return math.Abs(a-b) <= 1e-9
}

type expectedCacheEconomics struct {
	providerCalls          int
	inputTokens            int64
	outputTokens           int64
	cachedInputTokens      int64
	uncachedInputTokens    int64
	cacheCreationTokens    int64
	costUSD                float64
	costKnown              bool
	savingsUSD             float64
	savingsKnown           bool
	preserveCostUSD        float64
	rebuildCostUSD         float64
	keepaliveRequests      int
	keepaliveCostUSD       float64
	netKeepaliveSavingsUSD float64
	decisionChecks         int
	decisionMatches        int
}

func rawCost(price cacheeconomics.Price, input, cached, creation, output int64) (float64, bool) {
	if !price.InputKnown || !price.OutputKnown {
		return 0, false
	}
	if cached > 0 && !price.CachedInputKnown {
		return 0, false
	}
	if creation > 0 && !price.CacheWriteKnown {
		return 0, false
	}
	uncached := input - cached - creation
	if uncached < 0 {
		uncached = 0
	}
	return (float64(uncached)*price.InputPerMillion +
		float64(cached)*price.CachedInputPerMillion +
		float64(creation)*price.CacheWritePerMillion +
		float64(output)*price.OutputPerMillion) / 1_000_000, true
}

// expectedCacheEconomicsScenario independently replays the deterministic
// scenario timeline with simple arithmetic. It does not call the production
// keepalive scheduler, so comparing its results against the scheduler path
// catches scheduling and accounting regressions.
func expectedCacheEconomicsScenario(scenario cacheEconomicsScenario) expectedCacheEconomics {
	var out expectedCacheEconomics
	price := scenario.Price
	cfg := scenarioKeepaliveConfig(scenario)
	lifetime := scenarioLifetime(scenario)
	interval := scenario.RoundInterval
	if interval <= 0 {
		interval = time.Minute
	}
	start := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	now := start
	contextTokens := scenario.PrefixTokens + scenario.WorkingTokens
	prefixTokens := scenario.PrefixTokens
	warm := false
	var expires time.Time
	var lastRefresh time.Time
	var attemptTimes []time.Time
	refreshSpend := 0.0
	refreshCount := 0
	observedMain := 0
	lastInputTokens, lastCachedTokens := 0, 0
	lastActivity := start
	allPricingKnown := price.InputKnown && price.OutputKnown
	costUnknownCalls := 0
	savingsUnknownCalls := 0

	addCall := func(input, cached, creation, output int) {
		uncached := input - cached - creation
		if uncached < 0 {
			uncached = 0
		}
		out.providerCalls++
		out.inputTokens += int64(input)
		out.outputTokens += int64(output)
		out.cachedInputTokens += int64(cached)
		out.uncachedInputTokens += int64(uncached)
		out.cacheCreationTokens += int64(creation)
		cost, known := rawCost(price, int64(input), int64(cached), int64(creation), int64(output))
		if !known {
			costUnknownCalls++
		} else {
			out.costUSD += cost
		}
		if known && allPricingKnown {
			rebuild := (float64(input)*price.InputPerMillion + float64(output)*price.OutputPerMillion) / 1_000_000
			out.preserveCostUSD += cost
			out.rebuildCostUSD += rebuild
			out.savingsUSD += rebuild - cost
		} else {
			savingsUnknownCalls++
		}
	}

	// advance processes production-scheduler-equivalent refresh opportunities
	// up to target using simple independent state transitions.
	advanceTo := func(target time.Time) {
		if !cfg.Enabled {
			now = target
			return
		}
		for step := 0; step < 16; step++ {
			if !warm || lastCachedTokens <= 0 || expires.IsZero() {
				break
			}
			lead := cfg.RefreshLead
			if lead <= 0 {
				lead = lifetime / 4
				if lead > time.Minute {
					lead = time.Minute
				}
				if lead <= 0 {
					lead = lifetime / 2
				}
			}
			due := expires.Add(-lead)
			if !lastRefresh.IsZero() && lastRefresh.Add(cfg.MinInterval).After(due) {
				due = lastRefresh.Add(cfg.MinInterval)
			}
			if !due.After(now) {
				due = now.Add(time.Millisecond)
			}
			if !due.Before(expires) || due.After(target) {
				break
			}
			now = due
			// Re-evaluate scheduler eligibility without calling the scheduler.
			cutoff := now.Add(-time.Hour)
			attemptsLastHour := 0
			for _, at := range attemptTimes {
				if at.After(cutoff) {
					attemptsLastHour++
				}
			}
			allowed := cfg.MaxRequests > 0 && cfg.MaxSpendUSD > 0 && cfg.MinInterval > 0 &&
				cfg.MaxRequestsPerHour > 0 && cfg.MaxIdle > 0 &&
				refreshCount < cfg.MaxRequests && attemptsLastHour < cfg.MaxRequestsPerHour &&
				(lastRefresh.IsZero() || now.Sub(lastRefresh) >= cfg.MinInterval) &&
				now.Sub(lastActivity) <= cfg.MaxIdle &&
				now.Before(expires) &&
				scenario.Capability.CacheSupported() && scenario.Capability.RefreshKnown && scenario.Capability.RefreshSupported &&
				scenario.Capability.LifetimeKnown && scenario.Capability.Lifetime > 0 &&
				price.InputKnown && price.OutputKnown && price.CachedInputKnown &&
				(!scenario.Capability.Explicit || price.CacheWriteKnown)
			if !allowed {
				break
			}
			output := cfg.ExpectedOutputTokens
			if output <= 0 {
				output = 1
			}
			var inputRate float64
			if scenario.Capability.Explicit {
				inputRate = price.CacheWritePerMillion
			} else if scenario.Capability.Automatic {
				inputRate = price.CachedInputPerMillion
			} else {
				inputRate = price.InputPerMillion
			}
			refreshCostEstimate := (float64(lastInputTokens)*inputRate + float64(output)*price.OutputPerMillion) / 1_000_000
			perRoundSavings := float64(lastCachedTokens) * (price.InputPerMillion - price.CachedInputPerMillion) / 1_000_000
			if perRoundSavings <= 0 {
				break
			}
			prob := cfg.ContinueProbability
			if prob <= 0 {
				prob = 0.5
			}
			if prob > 1 {
				prob = 1
			}
			futureRounds := math.Max(1, float64(observedMain)/2)
			expectedSavings := perRoundSavings * futureRounds * prob
			if expectedSavings-refreshCostEstimate < cfg.MinExpectedSavingsUSD || expectedSavings <= refreshCostEstimate {
				break
			}
			if refreshSpend+refreshCostEstimate > cfg.MaxSpendUSD+1e-12 {
				break
			}
			actualCost, costKnown := rawCost(price, int64(prefixTokens), int64(prefixTokens), 0, int64(output))
			if !costKnown {
				break
			}
			refreshCount++
			out.keepaliveRequests++
			attemptTimes = append(attemptTimes, now)
			refreshSpend += actualCost
			out.keepaliveCostUSD += actualCost
			out.netKeepaliveSavingsUSD += expectedSavings - actualCost
			addCall(prefixTokens, prefixTokens, 0, output)
			lastRefresh = now
			expires = now.Add(lifetime)
		}
		if target.After(now) {
			now = target
		}
	}

	for round := 0; round < scenario.Rounds; round++ {
		if round > 0 {
			target := now.Add(interval)
			if scenario.IdleAfter > 0 && round == scenario.IdleAfter+1 {
				target = target.Add(scenario.IdlePeriod)
			}
			advanceTo(target)
			if scenario.RebuildEvery > 0 && round%scenario.RebuildEvery == 0 {
				addCall(1200, 0, 0, 120)
				contextTokens = scenario.PrefixTokens/2 + scenario.WorkingTokens/2
				prefixTokens = scenario.PrefixTokens / 2
				warm = false
				expires = time.Time{}
				observedMain = 0
				lastInputTokens, lastCachedTokens = 0, 0
			}
			contextTokens += scenario.GrowthPerRound
			prefixTokens += scenario.GrowthPerRound / 10
			if prefixTokens > contextTokens {
				prefixTokens = contextTokens
			}
		}
		if warm && !now.Before(expires) {
			warm = false
		}
		cached, creation := 0, 0
		if warm {
			cached = prefixTokens
		} else {
			cached = 0
			creation = prefixTokens
		}
		if cached+creation > contextTokens {
			cached = contextTokens
			creation = 0
		}
		addCall(contextTokens, cached, creation, 80)
		observedMain++
		warm = cached > 0 || creation > 0
		if lifetime > 0 && warm {
			expires = now.Add(lifetime)
		} else {
			expires = time.Time{}
		}
		lastInputTokens = contextTokens
		lastCachedTokens = cached
		lastActivity = now
		out.decisionChecks++
		if cacheeconomics.Decide(scenario.Decision).Choice == scenario.ExpectedChoice {
			out.decisionMatches++
		}
	}

	for round := 0; round < scenario.SubagentRounds; round++ {
		advanceTo(now.Add(interval))
		subPrefix := scenario.PrefixTokens / 2
		subContext := subPrefix + 500 + round*100
		subCached, subCreation := 0, 0
		if round == 0 {
			subCreation = subPrefix
		} else {
			subCached = subPrefix
		}
		addCall(subContext, subCached, subCreation, 60)
	}
	out.costKnown = out.providerCalls > 0 && costUnknownCalls == 0
	out.savingsKnown = out.providerCalls > 0 && savingsUnknownCalls == 0
	return out
}

func expectedMatchesMetrics(m CacheEconomicsMetrics, e expectedCacheEconomics, t *testing.T, name string) bool {
	ok := true
	checkInt := func(field string, got, want int64) {
		if got != want {
			t.Errorf("%s: %s actual=%d expected=%d", name, field, got, want)
			ok = false
		}
	}
	checkFloat := func(field string, got, want float64) {
		if !approxEqual(got, want) {
			t.Errorf("%s: %s actual=%.12f expected=%.12f", name, field, got, want)
			ok = false
		}
	}
	checkInt("provider_calls", int64(m.ProviderCalls), int64(e.providerCalls))
	checkInt("input_tokens", m.InputTokens, e.inputTokens)
	checkInt("output_tokens", m.OutputTokens, e.outputTokens)
	checkInt("cached_input_tokens", m.CachedInputTokens, e.cachedInputTokens)
	checkInt("uncached_input_tokens", m.UncachedInputTokens, e.uncachedInputTokens)
	checkInt("cache_creation_tokens", m.CacheCreationTokens, e.cacheCreationTokens)
	checkInt("keepalive_requests", int64(m.KeepaliveRequests), int64(e.keepaliveRequests))
	if m.CostKnown != e.costKnown {
		t.Errorf("%s: cost_known actual=%v expected=%v", name, m.CostKnown, e.costKnown)
		ok = false
	}
	if m.SavingsKnown != e.savingsKnown {
		t.Errorf("%s: savings_known actual=%v expected=%v", name, m.SavingsKnown, e.savingsKnown)
		ok = false
	}
	checkFloat("simulated_cost_usd", m.SimulatedCostUSD, e.costUSD)
	checkFloat("estimated_cache_savings_usd", m.EstimatedSavingsUSD, e.savingsUSD)
	checkFloat("keepalive_cost_usd", m.KeepaliveCostUSD, e.keepaliveCostUSD)
	checkFloat("estimated_net_keepalive_savings_usd", m.EstimatedNetKeepaliveSavings, e.netKeepaliveSavingsUSD)
	checkFloat("preserve_context_cost", m.CumulativeStrategyCostsUSD["preserve_context"], e.preserveCostUSD)
	checkFloat("rebuild_context_cost", m.CumulativeStrategyCostsUSD["rebuild_context"], e.rebuildCostUSD)
	checkFloat("actual_strategy_cost", m.CumulativeStrategyCostsUSD["actual"], e.costUSD)
	return ok
}

// RunCacheEconomicsScenarios runs the separate deterministic scripted cache
// simulation suite without modifying the frozen eighteen workload fixtures.
func RunCacheEconomicsScenarios(t *testing.T) []CacheEconomicsMetrics {
	t.Helper()
	scenarios := cacheEconomicsScenarios()
	out := make([]CacheEconomicsMetrics, 0, len(scenarios))
	for _, scenario := range scenarios {
		out = append(out, runCacheEconomicsScenario(t, scenario))
	}
	return out
}

// GenerateCacheEconomicsProfiles writes the scripted simulation profiles to
// dir/cache_economics. It never touches the original profile files.
func GenerateCacheEconomicsProfiles(t *testing.T, dir string) []CacheEconomicsMetrics {
	t.Helper()
	outDir := filepath.Join(dir, "cache_economics")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	metrics := RunCacheEconomicsScenarios(t)
	for _, m := range metrics {
		data, err := json.MarshalIndent(m, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(outDir, m.Scenario+".json"), append(data, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return metrics
}
