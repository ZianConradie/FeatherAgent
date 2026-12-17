package desktop

import (
	"testing"

	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/usage"
)

func TestDesktopUsageFieldsSurviveGatewayNetworkProjectionEndToEnd(t *testing.T) {
	b, gw, done := setupBackend(t)
	defer done()
	session, err := b.NewSession(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rt, err := gw.Get(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	tracker := rt.Usage
	if tracker == nil {
		t.Fatal("runtime usage tracker is nil")
	}
	tracker.SetPricing(map[string]usage.Pricing{
		"desktop-model": {
			InputPerMillion: 3, OutputPerMillion: 15, CachedPerMillion: 0.3, CacheWritePerMillion: 3.75,
			Known: true, HasCachedPrice: true, HasCacheWritePrice: true,
		},
	})
	providerCost := 0.0025
	if err := tracker.RecordCall(usage.Call{
		SessionID: session.ID, AgentID: "worker-1", Model: "desktop-model", Category: "main",
		InputTokens: 1000, OutputTokens: 50, CachedTokens: 600, CacheCreationTokens: 200, ReasoningTokens: 10,
		CachedKnown: true, CacheCreationKnown: true, ReasoningKnown: true, Reported: true,
		ProviderCostUSD: &providerCost,
	}); err != nil {
		t.Fatal(err)
	}
	keepaliveNet := 0.02
	if err := tracker.RecordCall(usage.Call{
		SessionID: session.ID, Model: "desktop-model", Category: "cache-keepalive",
		InputTokens: 800, OutputTokens: 1, CachedTokens: 800,
		CachedKnown: true, CacheCreationKnown: true, Reported: true,
		EstimatedNetKeepaliveSavingsUSD: &keepaliveNet,
	}); err != nil {
		t.Fatal(err)
	}
	records, err := b.Usage()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 {
		t.Fatalf("usage records = %d, want 2", len(records))
	}
	main := records[0]
	if main.SessionID != session.ID || main.AgentID != "worker-1" || main.Model != "desktop-model" ||
		main.Type != "call" || main.Category != "main" || main.InputTokens != 1000 || main.OutputTokens != 50 ||
		main.CachedTokens != 600 || main.CacheCreationTokens != 200 || main.ReasoningTokens != 10 ||
		!main.CachedKnown || !main.CacheCreationKnown || !main.ReasoningKnown || !main.Reported || !main.CostKnown {
		t.Fatalf("main usage projection = %+v", main)
	}
	if main.CostUSD == nil || *main.CostUSD <= 0 || main.ProviderCostUSD == nil || *main.ProviderCostUSD != providerCost {
		t.Fatalf("cost separation = %+v", main)
	}
	if main.EstimatedCacheSavingsUSD == nil || main.EstimatedPreserveCostUSD == nil || main.EstimatedRebuildCostUSD == nil {
		t.Fatalf("cache economics projection = %+v", main)
	}
	if *main.EstimatedCacheSavingsUSD <= 0 || *main.EstimatedRebuildCostUSD <= *main.EstimatedPreserveCostUSD || *main.EstimatedPreserveCostUSD != *main.CostUSD {
		t.Fatalf("cache economics values = preserve=%v rebuild=%v savings=%v cost=%v",
			main.EstimatedPreserveCostUSD, main.EstimatedRebuildCostUSD, main.EstimatedCacheSavingsUSD, main.CostUSD)
	}
	if main.CacheDecisionConfidence != 1 || main.At.IsZero() {
		t.Fatalf("confidence/time = %+v", main)
	}
	ka := records[1]
	if ka.Category != "cache-keepalive" || ka.Model != "desktop-model" || ka.InputTokens != 800 ||
		ka.EstimatedNetKeepaliveSavingsUSD == nil || *ka.EstimatedNetKeepaliveSavingsUSD != keepaliveNet ||
		ka.CostUSD == nil || *ka.CostUSD <= 0 {
		t.Fatalf("keepalive usage projection = %+v", ka)
	}
}

func TestDesktopManagedCacheConfigRoundTrip(t *testing.T) {
	b, _, done := setupBackend(t)
	defer done()
	if _, err := b.NewSession(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	enabled := config.Cache{Keepalive: config.CacheKeepalive{
		Enabled: true, MaxIdleSeconds: 600, MinIntervalSeconds: 60, MaxRequests: 2,
		MaxRequestsPerHour: 4, MaxSpendUSD: 0.5, ContinueProbability: 0.5, ExpectedOutputTokens: 1,
	}}
	if err := b.UpdateManagedConfig("project", config.ManagedPatch{Cache: &enabled}); err != nil {
		t.Fatal(err)
	}
	view, err := b.ManagedConfig("project")
	if err != nil {
		t.Fatal(err)
	}
	if !view.Cache.Keepalive.Enabled || view.Cache.Keepalive.MaxRequests != 2 || !view.Layer.Cache.Keepalive.Enabled {
		t.Fatalf("managed cache view = %+v layer=%+v", view.Cache, view.Layer.Cache)
	}
}
