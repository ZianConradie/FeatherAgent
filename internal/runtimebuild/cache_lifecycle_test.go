package runtimebuild

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/cacheeconomics"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/tokens"
	"github.com/featheragent/featheragent/internal/usage"
)

type scriptedCacheProvider struct {
	requests   atomic.Int32
	refreshes  atomic.Int32
	mu         sync.Mutex
	usage      agent.Usage
	refresh    cacheeconomics.RefreshUsage
	refreshErr error
	lastReq    agent.Request
	lastCtx    cacheeconomics.RefreshContext
}

func (p *scriptedCacheProvider) Stream(_ context.Context, req agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.requests.Add(1)
	p.mu.Lock()
	u := p.usage
	p.lastReq = req
	p.mu.Unlock()
	out := make(chan agent.StreamEvent, 2)
	errs := make(chan error)
	out <- agent.StreamEvent{Usage: &u}
	out <- agent.StreamEvent{Finish: true}
	close(out)
	close(errs)
	return out, errs
}

func (p *scriptedCacheProvider) RefreshCache(_ context.Context, rc cacheeconomics.RefreshContext) (cacheeconomics.RefreshUsage, error) {
	p.refreshes.Add(1)
	p.mu.Lock()
	p.lastCtx = rc
	out, err := p.refresh, p.refreshErr
	p.mu.Unlock()
	if err != nil {
		return cacheeconomics.RefreshUsage{}, err
	}
	return out, nil
}

// plainCacheProvider deliberately does not implement RefreshAdapter.
type plainCacheProvider struct{ requests atomic.Int32 }

func (p *plainCacheProvider) Stream(_ context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.requests.Add(1)
	out := make(chan agent.StreamEvent, 2)
	errs := make(chan error)
	u := agent.Usage{InputTokens: 100000, OutputTokens: 20, CachedTokens: 80000, CachedKnown: true, Reported: true}
	out <- agent.StreamEvent{Usage: &u}
	out <- agent.StreamEvent{Finish: true}
	close(out)
	close(errs)
	return out, errs
}

func lifecycleConfig() config.Config {
	explicitFalse := false
	refresh := true
	lifetime := 600
	write := 12.0
	return config.Config{
		Providers: map[string]config.Provider{
			"p": {
				BaseURL:   "https://cache.example.test/v1",
				APIKeyEnv: "TEST_KEY",
				Cache: config.ProviderCacheSpec{
					Support:          "automatic",
					Matching:         "prefix",
					LifetimeSeconds:  &lifetime,
					RefreshSupported: &refresh,
					Automatic:        boolPtr(true),
					Explicit:         &explicitFalse,
					UsageFields:      []string{"usage.cached_tokens"},
					Source:           "scripted lifecycle test provider",
				},
			},
		},
		Subagents: map[string]config.Subagent{
			"main": {
				Provider: "p", Model: "m", Description: "main",
				InputPerMTok: floatPtr(10), OutputPerMTok: floatPtr(20),
				CachedPerMTok: floatPtr(1), CacheWritePerMTok: &write,
			},
		},
		Cache: config.Cache{Keepalive: config.CacheKeepalive{
			Enabled: true, MaxIdleSeconds: 1800, MinIntervalSeconds: 60,
			MaxRequests: 3, MaxRequestsPerHour: 5, MaxSpendUSD: 1,
			MinExpectedSavingsUSD: 0, ContinueProbability: 1,
			ExpectedOutputTokens: 1, RefreshLeadSeconds: 60,
		}},
		Budget: config.Budget{MaxCostUSD: 10},
	}
}

func boolPtr(v bool) *bool { return &v }

func drainProvider(t *testing.T, provider *usage.Provider, req agent.Request) {
	t.Helper()
	stream, errs := provider.Stream(context.Background(), req)
	for range stream {
	}
	for err := range errs {
		if err != nil {
			t.Fatalf("stream error: %v", err)
		}
	}
}

func cacheRequest(model string) agent.Request {
	return agent.Request{
		Model: model, Effort: "medium",
		Messages: []agent.Message{{Role: "system", Content: "stable"}, {Role: "user", Content: "hello"}},
		Tools:    []agent.ToolSpec{{Name: "read", Description: "read", Parameters: []byte(`{"type":"object"}`)}},
	}
}

func newLifecycleFixture(t *testing.T, cfg config.Config) (*cacheRuntime, *usage.Tracker, *cacheeconomics.FakeClock) {
	t.Helper()
	clock := cacheeconomics.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	tracker, err := usage.NewTracker(nil)
	if err != nil {
		t.Fatal(err)
	}
	tracker.SetSession("sess")
	tracker.SetPricing(usagePricingFromConfig(cfg))
	cr := newCacheRuntime(cfg, "sess", tracker, tokens.New(), cacheRuntimeOptions{Clock: clock})
	return cr, tracker, clock
}

func TestKeepaliveLifecycleUsesScriptedRefreshAdapterAndAccountsRefreshes(t *testing.T) {
	cr, tracker, clock := newLifecycleFixture(t, lifecycleConfig())
	defer cr.Close()
	provider := &scriptedCacheProvider{
		usage: agent.Usage{InputTokens: 100000, OutputTokens: 20, CachedTokens: 80000, CachedKnown: true, Reported: true},
		refresh: cacheeconomics.RefreshUsage{
			Normalized: cacheeconomics.TokenUsage{
				InputTokens: 100000, CachedReadTokens: 80000, OutputTokens: 1,
				CachedKnown: true, CacheCreationKnown: true,
			},
			Reported: true,
		},
	}
	wrapped := cr.wrap(provider, "main", "", "", "p", "m")
	if wrapped.RequestLifecycle == nil {
		t.Fatal("production provider wrapper has no request lifecycle")
	}
	if _, ok := wrapped.RequestLifecycle.(*providerKeepalive); !ok {
		t.Fatalf("unexpected lifecycle type %T", wrapped.RequestLifecycle)
	}
	drainProvider(t, wrapped, cacheRequest("m"))
	if provider.requests.Load() != 1 {
		t.Fatalf("provider requests = %d", provider.requests.Load())
	}
	lifecycle := wrapped.RequestLifecycle.(*providerKeepalive)
	due, scheduled := lifecycle.scheduler.NextRefreshAt()
	if !scheduled || !due.Equal(time.Date(2026, 1, 1, 0, 9, 0, 0, time.UTC)) {
		t.Fatalf("keepalive due = %v scheduled=%v", due, scheduled)
	}
	clock.Advance(time.Minute)
	lifecycle.scheduler.Wait()
	if provider.refreshes.Load() != 0 {
		t.Fatal("refresh fired before due time")
	}
	clock.Advance(8 * time.Minute)
	lifecycle.scheduler.Wait()
	if provider.refreshes.Load() != 1 {
		t.Fatalf("scripted refresh calls = %d, decision=%+v", provider.refreshes.Load(), lifecycle.scheduler.LastDecision())
	}
	snapshot := tracker.Snapshot(time.Now()).Session
	if snapshot.Calls != 2 || snapshot.KeepaliveCalls != 1 || snapshot.KeepaliveTokens != 100001 {
		t.Fatalf("usage snapshot after refresh = %+v", snapshot)
	}
	if !snapshot.CostKnown || snapshot.CostUSD <= 0 || snapshot.EstimatedNetKeepaliveSavingsUSD <= 0 {
		t.Fatalf("keepalive cost/savings not accounted: %+v", snapshot)
	}
	if snapshot.ReportedCostCalls != 0 {
		t.Fatalf("provider-reported cost fabricated: %+v", snapshot)
	}
	provider.mu.Lock()
	reqForRefresh := provider.lastCtx
	provider.mu.Unlock()
	if reqForRefresh.SessionID != "sess" || reqForRefresh.Partition.Model != "m" || reqForRefresh.EstimatedInputTokens != 100000 {
		t.Fatalf("refresh context = %+v", reqForRefresh)
	}
	state := cr.observer.State(cacheeconomics.Partition{Provider: "p", Account: cr.accountFor("p"), Model: "m", SessionID: "sess"}, "")
	if !state.ConfirmedHit || state.Expired || !state.EstimatedExpiresAt.Equal(time.Date(2026, 1, 1, 0, 19, 0, 0, time.UTC)) {
		t.Fatalf("cache state after refresh = %+v", state)
	}
}

func TestKeepaliveLifecycleDoesNotRefreshProvidersWithoutVerifiedAdapter(t *testing.T) {
	cfg := lifecycleConfig()
	cr, tracker, clock := newLifecycleFixture(t, cfg)
	defer cr.Close()
	provider := &plainCacheProvider{}
	wrapped := cr.wrap(provider, "main", "", "", "p", "m")
	drainProvider(t, wrapped, cacheRequest("m"))
	lifecycle := wrapped.RequestLifecycle.(*providerKeepalive)
	if _, scheduled := lifecycle.scheduler.NextRefreshAt(); scheduled {
		t.Fatal("provider without verified refresh adapter scheduled a refresh")
	}
	clock.Advance(2 * time.Hour)
	lifecycle.scheduler.Wait()
	if provider.requests.Load() != 1 {
		t.Fatalf("unexpected provider calls: %d", provider.requests.Load())
	}
	if calls := tracker.Snapshot(time.Now()).Session.KeepaliveCalls; calls != 0 {
		t.Fatalf("keepalive calls without adapter = %d", calls)
	}
}

func TestKeepaliveLifecycleInvalidationCancelsPendingRefresh(t *testing.T) {
	cr, tracker, clock := newLifecycleFixture(t, lifecycleConfig())
	defer cr.Close()
	provider := &scriptedCacheProvider{
		usage: agent.Usage{InputTokens: 100000, OutputTokens: 20, CachedTokens: 80000, CachedKnown: true, Reported: true},
	}
	wrapped := cr.wrap(provider, "main", "", "", "p", "m")
	drainProvider(t, wrapped, cacheRequest("m"))
	lifecycle := wrapped.RequestLifecycle.(*providerKeepalive)
	if _, scheduled := lifecycle.scheduler.NextRefreshAt(); !scheduled {
		t.Fatal("expected pending keepalive timer before invalidation")
	}
	cr.invalidateSession("sess")
	if _, scheduled := lifecycle.scheduler.NextRefreshAt(); scheduled {
		t.Fatal("invalidation left a pending keepalive timer")
	}
	clock.Advance(time.Hour)
	lifecycle.scheduler.Wait()
	if provider.refreshes.Load() != 0 || tracker.Snapshot(time.Now()).Session.KeepaliveCalls != 0 {
		t.Fatal("invalidated cache state still refreshed")
	}
	state := cr.observer.State(cacheeconomics.Partition{Provider: "p", Account: cr.accountFor("p"), Model: "m", SessionID: "sess"}, "")
	if !state.Unknown || state.ConfirmedHit {
		t.Fatalf("invalidation did not clear cache state: %+v", state)
	}
}

func TestKeepaliveLifecycleModelSwitchDisablesStaleRefresh(t *testing.T) {
	cr, _, clock := newLifecycleFixture(t, lifecycleConfig())
	defer cr.Close()
	provider := &scriptedCacheProvider{
		usage: agent.Usage{InputTokens: 100000, OutputTokens: 20, CachedTokens: 80000, CachedKnown: true, Reported: true},
	}
	wrapped := cr.wrap(provider, "main", "", "", "p", "m")
	drainProvider(t, wrapped, cacheRequest("m"))
	lifecycle := wrapped.RequestLifecycle.(*providerKeepalive)
	if _, scheduled := lifecycle.scheduler.NextRefreshAt(); !scheduled {
		t.Fatal("expected pending keepalive timer")
	}
	drainProvider(t, wrapped, cacheRequest("m2"))
	if _, scheduled := lifecycle.scheduler.NextRefreshAt(); scheduled {
		t.Fatal("model switch left a pending keepalive timer")
	}
	clock.Advance(time.Hour)
	lifecycle.scheduler.Wait()
	if provider.refreshes.Load() != 0 {
		t.Fatal("stale refresh ran after model switch")
	}
}

func TestRoleProvidersUseSeparateCacheScopes(t *testing.T) {
	cr, _, _ := newLifecycleFixture(t, lifecycleConfig())
	defer cr.Close()
	mainProvider := &scriptedCacheProvider{
		usage: agent.Usage{InputTokens: 100000, OutputTokens: 20, CachedTokens: 80000, CachedKnown: true, Reported: true},
	}
	sideProvider := &scriptedCacheProvider{
		usage: agent.Usage{InputTokens: 50000, OutputTokens: 10, CachedTokens: 0, CachedKnown: true, Reported: true},
	}
	main := cr.wrap(mainProvider, "main", "", "", "p", "m")
	side := cr.wrap(sideProvider, "btw", "", "role:btw", "p", "m")
	drainProvider(t, main, cacheRequest("m"))
	drainProvider(t, side, cacheRequest("m"))
	part := cacheeconomics.Partition{Provider: "p", Account: cr.accountFor("p"), Model: "m", SessionID: "sess"}
	mainState := cr.observer.State(part, "")
	sideState := cr.observer.State(part, "role:btw")
	if !mainState.ConfirmedHit || mainState.LastCachedTokens != 80000 {
		t.Fatalf("side request clobbered main cache state: %+v", mainState)
	}
	if !sideState.ConfirmedMiss || sideState.LastCachedTokens != 0 {
		t.Fatalf("side cache state = %+v", sideState)
	}
}
