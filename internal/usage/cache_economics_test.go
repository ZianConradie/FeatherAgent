package usage

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/cacheeconomics"
	"github.com/featheragent/featheragent/internal/tokens"
)

type scriptedCacheProvider struct {
	mu       sync.Mutex
	requests []agent.Request
	calls    int
	usageFn  func(call int, req agent.Request) agent.Usage
}

func (p *scriptedCacheProvider) Stream(ctx context.Context, req agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	events := make(chan agent.StreamEvent, 4)
	errs := make(chan error, 1)
	go func() {
		defer close(events)
		defer close(errs)
		p.mu.Lock()
		p.calls++
		call := p.calls
		p.requests = append(p.requests, req)
		p.mu.Unlock()
		var usage agent.Usage
		if p.usageFn != nil {
			usage = p.usageFn(call, req)
		}
		select {
		case events <- agent.StreamEvent{Usage: &usage}:
		case <-ctx.Done():
			errs <- ctx.Err()
			return
		}
		select {
		case events <- agent.StreamEvent{Finish: true}:
		case <-ctx.Done():
			errs <- ctx.Err()
		}
	}()
	return events, errs
}

func (p *scriptedCacheProvider) Calls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func (p *scriptedCacheProvider) Requests() []agent.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]agent.Request(nil), p.requests...)
}

func drainStream(t *testing.T, provider agent.Provider, req agent.Request) {
	t.Helper()
	stream, errs := provider.Stream(context.Background(), req)
	for stream != nil || errs != nil {
		select {
		case ev, ok := <-stream:
			if !ok {
				stream = nil
				continue
			}
			if ev.Usage != nil {
				_ = ev.Usage
			}
		case err, ok := <-errs:
			if !ok {
				errs = nil
				continue
			}
			if err != nil {
				t.Fatalf("stream error: %v", err)
			}
		}
	}
}

func cacheRequest(model, prompt string) agent.Request {
	return agent.Request{
		Model:  model,
		Effort: "medium",
		Tools: []agent.ToolSpec{{
			Name: "read", Description: "read a file",
			Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`),
		}},
		Messages: []agent.Message{
			{Role: "system", Content: "system instructions"},
			{Role: "user", Content: prompt},
		},
	}
}

func TestUsageProviderCacheAccountingPayloadsAndObserverAgreement(t *testing.T) {
	now := time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)
	capability := cacheeconomics.AnthropicExplicitCapability()
	observer := cacheeconomics.NewObserver(cacheeconomics.ObserverOptions{
		Now:          func() time.Time { return now },
		Capabilities: func(provider, model string) cacheeconomics.CacheCapability { return capability },
	})
	tracker, err := NewTracker(nil)
	if err != nil {
		t.Fatal(err)
	}
	tracker.SetSession("sess-cache")
	tracker.SetPricing(map[string]Pricing{
		"m1": {
			InputPerMillion: 10, OutputPerMillion: 20, CachedPerMillion: 1, CacheWritePerMillion: 12.5,
			Known: true, HasCachedPrice: true, HasCacheWritePrice: true,
		},
	})
	providerCost := 0.012
	scripted := &scriptedCacheProvider{}
	scripted.usageFn = func(call int, req agent.Request) agent.Usage {
		if call == 1 {
			cost := providerCost
			return agent.Usage{
				InputTokens: 1000, OutputTokens: 100, CachedTokens: 700, CacheCreationTokens: 200,
				CachedKnown: true, CacheCreationKnown: true, Reported: true, ProviderCostUSD: &cost,
			}
		}
		return agent.Usage{InputTokens: 1100, OutputTokens: 50, CachedTokens: 800, CachedKnown: true, Reported: true}
	}
	provider := &Provider{
		Inner: scripted, Tracker: tracker, Counter: tokens.New(), Category: "main",
		CacheObserver: observer, CacheProvider: "synthetic", CacheAccount: "acct",
	}
	firstReq := cacheRequest("m1", "first")
	drainStream(t, provider, firstReq)
	state := observer.State(cacheeconomics.Partition{Provider: "synthetic", Account: "acct", Model: "m1", SessionID: "sess-cache"}, "")
	if !state.ConfirmedHit || !state.ExpirationKnown || state.LastCachedTokens != 700 || state.LastCacheCreationTokens != 200 || state.LastUncachedTokens != 100 {
		t.Fatalf("observer after first provider call = %+v", state)
	}

	secondReq := cacheRequest("m1", "first")
	secondReq.Messages = append(secondReq.Messages, agent.Message{Role: "assistant", Content: "answer"}, agent.Message{Role: "user", Content: "follow-up"})
	drainStream(t, provider, secondReq)
	state = observer.State(state.Partition, "")
	if !state.PrefixMatched || !state.ConfirmedHit || state.LastInputTokens != 1100 || state.LastCachedTokens != 800 {
		t.Fatalf("observer after second provider call = %+v", state)
	}
	if scripted.Calls() != 2 {
		t.Fatalf("payload calls=%d want 2", scripted.Calls())
	}
	reqs := scripted.Requests()
	if len(reqs) != 2 || reqs[0].Model != "m1" || len(reqs[0].Messages) != 2 || len(reqs[1].Messages) != 4 || len(reqs[0].Tools) != 1 || len(reqs[1].Tools) != 1 {
		t.Fatalf("provider payloads did not match requests/accounting: %+v", reqs)
	}

	netKeepalive := 0.02
	if err := tracker.RecordCall(Call{
		SessionID: "sess-cache", Model: "m1", Category: "cache-keepalive",
		InputTokens: 1000, OutputTokens: 1, CachedTokens: 800, CachedKnown: true, Reported: true,
		EstimatedNetKeepaliveSavingsUSD: &netKeepalive,
	}); err != nil {
		t.Fatal(err)
	}
	snap := tracker.Snapshot(now)
	s := snap.Session
	if s.Calls != 3 || s.InputTokens != 3100 || s.CachedTokens != 2300 || s.CacheCreationTokens != 200 || s.UncachedTokens != 600 || s.OutputTokens != 151 {
		t.Fatalf("cache usage totals = %+v", s)
	}
	if len(s.Models["m1"].Models) != 0 || s.Models["m1"] == nil || s.Models["m1"].CachedTokens != 2300 {
		t.Fatalf("model cache totals = %+v", s.Models["m1"])
	}
	wantCost := (100*10 + 700*1 + 200*12.5 + 100*20 +
		300*10 + 800*1 + 50*20 +
		200*10 + 800*1 + 1*20) / 1_000_000.0
	if !s.CostKnown || absFloat(s.CostUSD-wantCost) > 1e-12 {
		t.Fatalf("cost=%v known=%v want=%v", s.CostUSD, s.CostKnown, wantCost)
	}
	if s.ReportedCostCalls != 1 || absFloat(s.ReportedCostUSD-providerCost) > 1e-12 {
		t.Fatalf("provider-reported cost not distinguished: calls=%d usd=%v", s.ReportedCostCalls, s.ReportedCostUSD)
	}
	if s.EstimatedCacheSavingsUSD <= 0 || s.EstimatedRebuildCostUSD <= s.EstimatedPreserveCostUSD {
		t.Fatalf("estimated cache economics = %+v", s)
	}
	if absFloat(s.CacheHitRate-float64(2300)/3100) > 1e-9 || s.CacheDecisionConfidence != 1 {
		t.Fatalf("hit rate=%v confidence=%v", s.CacheHitRate, s.CacheDecisionConfidence)
	}
	if s.KeepaliveCalls != 1 || s.KeepaliveTokens != 1001 || s.EstimatedNetKeepaliveSavingsUSD != netKeepalive {
		t.Fatalf("keepalive accounting = %+v", s)
	}
	if _, ok := s.InternalCalls["cache-keepalive"]; !ok {
		t.Fatalf("keepalive category missing from internal calls: %+v", s.InternalCalls)
	}

	// Restart/load behavior preserves observed usage and estimates from disk.
	logPath := filepath.Join(t.TempDir(), "usage.jsonl")
	store := NewStore(logPath)
	persisted, err := NewTracker(store)
	if err != nil {
		t.Fatal(err)
	}
	persisted.SetSession("sess-cache")
	if err := persisted.RecordCall(Call{SessionID: "sess-cache", Model: "m1", Category: "main", InputTokens: 1000, OutputTokens: 100, CachedTokens: 700, CacheCreationTokens: 200, CachedKnown: true, CacheCreationKnown: true, Reported: true}); err != nil {
		t.Fatal(err)
	}
	reloaded, err := NewTracker(store)
	if err != nil {
		t.Fatal(err)
	}
	reloaded.SetSession("sess-cache")
	reloadedSnap := reloaded.Snapshot(now)
	if reloadedSnap.Lifetime.Calls != 1 || reloadedSnap.Lifetime.InputTokens != 1000 || reloadedSnap.Lifetime.CachedTokens != 700 || reloadedSnap.Lifetime.CacheCreationTokens != 200 {
		t.Fatalf("reloaded cache accounting = %+v", reloadedSnap.Lifetime)
	}
}

func TestUsageCacheSubagentIsolationModelSwitchConcurrentAndRestart(t *testing.T) {
	now := time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)
	capability := cacheeconomics.OpenAIAutomaticCapability()
	observer := cacheeconomics.NewObserver(cacheeconomics.ObserverOptions{
		Now:          func() time.Time { return now },
		Capabilities: func(provider, model string) cacheeconomics.CacheCapability { return capability },
	})
	tracker, _ := NewTracker(nil)
	tracker.SetSession("sess-isolated")
	tracker.SetPricing(map[string]Pricing{
		"m1": {InputPerMillion: 3, OutputPerMillion: 15, CachedPerMillion: 0.3, Known: true, HasCachedPrice: true},
		"m2": {InputPerMillion: 4, OutputPerMillion: 16, CachedPerMillion: 0.4, Known: true, HasCachedPrice: true},
	})
	scripted := &scriptedCacheProvider{usageFn: func(call int, req agent.Request) agent.Usage {
		if req.Model == "m1" && len(req.Messages) > 1 && req.Messages[1].Content == "main" {
			return agent.Usage{InputTokens: 1000, OutputTokens: 10, CachedTokens: 500, CachedKnown: true, Reported: true}
		}
		return agent.Usage{InputTokens: 1000, OutputTokens: 10, CachedTokens: 0, CachedKnown: true, Reported: true}
	}}
	main := &Provider{Inner: scripted, Tracker: tracker, Counter: tokens.New(), Category: "main", CacheObserver: observer, CacheProvider: "provider", CacheAccount: "acct"}
	drainStream(t, main, cacheRequest("m1", "main"))
	sub := &Provider{Inner: scripted, Tracker: tracker, Counter: tokens.New(), Category: "subagent", AgentID: "worker-1", CacheObserver: observer, CacheProvider: "provider", CacheAccount: "acct"}
	drainStream(t, sub, cacheRequest("m1", "sub"))
	mainPart := cacheeconomics.Partition{Provider: "provider", Account: "acct", Model: "m1", SessionID: "sess-isolated"}
	if s := observer.State(mainPart, ""); !s.ConfirmedHit {
		t.Fatalf("main state = %+v", s)
	}
	if s := observer.State(mainPart, "worker-1"); !s.ConfirmedMiss {
		t.Fatalf("subagent state = %+v", s)
	}
	// Model switch uses an independent partition and pricing.
	drainStream(t, main, cacheRequest("m2", "main"))
	m2Part := cacheeconomics.Partition{Provider: "provider", Account: "acct", Model: "m2", SessionID: "sess-isolated"}
	if s := observer.State(m2Part, ""); !s.ConfirmedMiss || s.LastCachedTokens != 0 {
		t.Fatalf("model switch state = %+v", s)
	}
	if s := observer.State(mainPart, ""); !s.ConfirmedHit || s.LastCachedTokens != 500 {
		t.Fatalf("model switch altered previous model state: %+v", s)
	}
	snap := tracker.Snapshot(now)
	if snap.Session.Calls != 3 || snap.Session.Models["m1"] == nil || snap.Session.Models["m2"] == nil {
		t.Fatalf("model/subagent totals = %+v", snap.Session)
	}
	if snap.Session.Subagents["worker-1"] == nil || snap.Session.Subagents["worker-1"].Calls != 1 || snap.Session.Subagents["worker-1"].CachedTokens != 0 {
		t.Fatalf("subagent totals = %+v", snap.Session.Subagents)
	}

	// Concurrent provider requests agree with call accounting.
	tracker2, _ := NewTracker(nil)
	tracker2.SetSession("sess-concurrent")
	tracker2.SetPricing(map[string]Pricing{"m1": {InputPerMillion: 3, OutputPerMillion: 15, CachedPerMillion: 0.3, Known: true, HasCachedPrice: true}})
	concProvider := &scriptedCacheProvider{usageFn: func(call int, req agent.Request) agent.Usage {
		return agent.Usage{InputTokens: 100, OutputTokens: 5, CachedTokens: 50, CachedKnown: true, Reported: true}
	}}
	conc := &Provider{Inner: concProvider, Tracker: tracker2, Counter: tokens.New(), Category: "main", CacheObserver: observer, CacheProvider: "provider", CacheAccount: "acct"}
	const goroutines, perGoroutine = 8, 5
	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < perGoroutine; j++ {
				drainStream(t, conc, cacheRequest("m1", fmt.Sprintf("concurrent-%d", j)))
			}
		}()
	}
	wg.Wait()
	if concProvider.Calls() != goroutines*perGoroutine {
		t.Fatalf("concurrent provider calls=%d", concProvider.Calls())
	}
	concSnap := tracker2.Snapshot(now)
	if concSnap.Lifetime.Calls != int64(goroutines*perGoroutine) || concSnap.Lifetime.InputTokens != int64(100*goroutines*perGoroutine) || concSnap.Lifetime.CachedTokens != int64(50*goroutines*perGoroutine) {
		t.Fatalf("concurrent cache accounting = %+v", concSnap.Lifetime)
	}
}

func absFloat(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
