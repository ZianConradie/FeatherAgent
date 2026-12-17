package usage

import (
	"context"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/cacheeconomics"
)

func TestKeepaliveRefreshVisibleInUsageAccountingAndAttributable(t *testing.T) {
	now := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	clock := cacheeconomics.NewFakeClock(now)
	capability := cacheeconomics.CacheCapability{
		Support: cacheeconomics.SupportAutomatic, Matching: cacheeconomics.MatchingPrefix, Automatic: true,
		Lifetime: 10 * time.Minute, LifetimeKnown: true, LifetimeBehavior: "ttl",
		RefreshSupported: true, RefreshKnown: true,
	}
	observer := cacheeconomics.NewObserver(cacheeconomics.ObserverOptions{
		Now:          func() time.Time { return clock.Now() },
		Capabilities: func(provider, model string) cacheeconomics.CacheCapability { return capability },
	})
	part := cacheeconomics.Partition{Provider: "synthetic", Account: "acct", Model: "m", SessionID: "sess-ka"}
	obs := observer.ObserveRequest(part, "", "main", cacheRequest("m", "prefix"))
	observer.ObserveUsage(obs, cacheeconomics.RawUsage{InputTokens: 100000, OutputTokens: 20, CachedInputTokens: 80000, CachedReported: true}, true, nil)

	tracker, _ := NewTracker(nil)
	tracker.SetSession("sess-ka")
	tracker.SetPricing(map[string]Pricing{
		"m": {
			InputPerMillion: 10, OutputPerMillion: 20, CachedPerMillion: 1, CacheWritePerMillion: 12,
			Known: true, HasCachedPrice: true, HasCacheWritePrice: true,
		},
	})
	if err := tracker.RecordCall(Call{
		SessionID: "sess-ka", Model: "m", Category: "main",
		InputTokens: 100000, OutputTokens: 20, CachedTokens: 80000, CachedKnown: true, Reported: true,
	}); err != nil {
		t.Fatal(err)
	}

	var refreshCalls int
	scheduler := cacheeconomics.NewKeepaliveScheduler(cacheeconomics.KeepaliveOptions{
		Config: cacheeconomics.KeepaliveConfig{
			Enabled: true, MaxIdle: 30 * time.Minute, MinInterval: time.Minute,
			MaxRequests: 2, MaxRequestsPerHour: 4, MaxSpendUSD: 1,
			ContinueProbability: 1, ExpectedOutputTokens: 1, RefreshLead: time.Minute,
		},
		Clock: clock, Observer: observer, Capability: capability,
		Price: cacheeconomics.Price{
			InputPerMillion: 10, OutputPerMillion: 20, CachedInputPerMillion: 1, CacheWritePerMillion: 12,
			InputKnown: true, OutputKnown: true, CachedInputKnown: true, CacheWriteKnown: true,
		},
		Partition: part,
		Refresh: func(ctx context.Context, rc cacheeconomics.RefreshContext) (cacheeconomics.RefreshUsage, error) {
			refreshCalls++
			if rc.SessionID != "sess-ka" || rc.Capability.Support != cacheeconomics.SupportAutomatic {
				t.Errorf("refresh context mismatch: %+v", rc)
			}
			return cacheeconomics.RefreshUsage{
				RawUsage: cacheeconomics.RawUsage{InputTokens: 100000, OutputTokens: 1, CachedInputTokens: 80000, CachedReported: true},
				Reported: true,
			}, nil
		},
		Recorder: func(record cacheeconomics.RefreshRecord) {
			if record.SessionID != "sess-ka" || record.Category != "cache-keepalive" {
				t.Errorf("refresh attribution = %+v", record)
			}
			net := record.EstimatedNetSavingsUSD
			if err := tracker.RecordCall(Call{
				SessionID: record.SessionID, AgentID: record.AgentID, Model: record.Model, Category: record.Category,
				InputTokens: record.InputTokens, OutputTokens: record.OutputTokens,
				CachedTokens: record.CachedReadTokens, CacheCreationTokens: record.CacheCreationTokens,
				CachedKnown: true, CacheCreationKnown: true, Reported: record.Reported,
				ProviderCostUSD: record.ProviderCostUSD, EstimatedNetKeepaliveSavingsUSD: &net,
			}); err != nil {
				t.Errorf("record keepalive usage: %v", err)
			}
		},
	})
	defer scheduler.Close()
	scheduler.Observe()
	clock.Advance(9 * time.Minute)
	scheduler.Wait()
	if refreshCalls != 1 {
		t.Fatalf("refresh calls=%d decision=%+v", refreshCalls, scheduler.LastDecision())
	}
	snap := tracker.Snapshot(clock.Now())
	s := snap.Session
	if s.KeepaliveCalls != 1 || s.KeepaliveTokens != 100001 || s.EstimatedNetKeepaliveSavingsUSD <= 0 {
		t.Fatalf("keepalive usage totals = %+v", s)
	}
	if s.Calls != 2 || s.TotalTokens != 100000+20+100000+1 {
		t.Fatalf("keepalive request not included in usage accounting: %+v", s)
	}
	state := observer.State(part, "")
	if !state.ConfirmedHit || state.Expired || state.MessageCount != 2 {
		t.Fatalf("refresh changed conversation prefix or failed to extend cache: %+v", state)
	}
}
