package cacheeconomics

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

)

type kaFixture struct {
	clock     *FakeClock
	observer  *Observer
	scheduler *KeepaliveScheduler
	partition Partition
	records   []RefreshRecord
	mu        sync.Mutex
}

func refreshCapability() CacheCapability {
	return CacheCapability{
		Support: SupportAutomatic, Matching: MatchingPrefix, Automatic: true,
		Lifetime: 10 * time.Minute, LifetimeKnown: true, LifetimeBehavior: "ttl",
		RefreshSupported: true, RefreshKnown: true,
		UsageFields: []string{"usage.prompt_tokens_details.cached_tokens"},
		Source:      "synthetic test provider",
	}
}

func eligibleKeepaliveConfig() KeepaliveConfig {
	return KeepaliveConfig{
		Enabled: true, MaxIdle: 30 * time.Minute, MinInterval: time.Minute,
		MaxRequests: 3, MaxRequestsPerHour: 5, MaxSpendUSD: 1,
		ContinueProbability: 1, ExpectedOutputTokens: 1, RefreshLead: time.Minute,
	}
}

func newKAFixture(t *testing.T, cfg KeepaliveConfig, capability CacheCapability, price Price, refresh RefreshFunc) *kaFixture {
	t.Helper()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := NewFakeClock(start)
	observer := NewObserver(ObserverOptions{
		Now:          func() time.Time { return clock.Now() },
		Capabilities: func(provider, model string) CacheCapability { return capability },
	})
	part := Partition{Provider: "synthetic", Account: "acct", Model: "m", SessionID: "sess"}
	req := observerRequest("cacheable prompt")
	req.Model = "m"
	obs := observer.ObserveRequest(part, "", "main", req)
	observer.ObserveUsage(obs, RawUsage{InputTokens: 100000, OutputTokens: 20, CachedInputTokens: 80000, CachedReported: true}, true, nil)
	f := &kaFixture{clock: clock, observer: observer, partition: part}
	recorder := func(record RefreshRecord) {
		f.mu.Lock()
		f.records = append(f.records, record)
		f.mu.Unlock()
	}
	f.scheduler = NewKeepaliveScheduler(KeepaliveOptions{
		Config: cfg, Clock: clock, Observer: observer, Capability: capability, Price: price,
		Partition: part, Refresh: refresh, Recorder: recorder,
	})
	return f
}

func eligibleRefresh() RefreshFunc {
	return func(ctx context.Context, rc RefreshContext) (RefreshUsage, error) {
		return RefreshUsage{
			RawUsage: RawUsage{InputTokens: 100000, OutputTokens: 1, CachedInputTokens: 80000, CachedReported: true},
			Reported: true,
		}, nil
	}
}

func eligiblePrice() Price {
	return Price{
		InputPerMillion: 10, OutputPerMillion: 20, CachedInputPerMillion: 1, CacheWritePerMillion: 12,
		InputKnown: true, OutputKnown: true, CachedInputKnown: true, CacheWriteKnown: true,
	}
}

func TestKeepaliveDisabledByDefaultNoCallsOrTimers(t *testing.T) {
	cfg := eligibleKeepaliveConfig()
	cfg.Enabled = false
	var calls int
	f := newKAFixture(t, cfg, refreshCapability(), eligiblePrice(), func(ctx context.Context, rc RefreshContext) (RefreshUsage, error) {
		calls++
		return RefreshUsage{}, nil
	})
	f.scheduler.Observe()
	if _, scheduled := f.scheduler.NextRefreshAt(); scheduled {
		t.Fatal("disabled keepalive must not schedule timers")
	}
	f.clock.Advance(2 * time.Hour)
	f.scheduler.Wait()
	if calls != 0 || f.scheduler.Requests() != 0 || len(f.records) != 0 {
		t.Fatalf("disabled keepalive made provider calls: calls=%d requests=%d", calls, f.scheduler.Requests())
	}
	f.scheduler.Close()
}

func TestKeepaliveExplicitOptInSchedulesRefreshAndRecordsAttribution(t *testing.T) {
	f := newKAFixture(t, eligibleKeepaliveConfig(), refreshCapability(), eligiblePrice(), eligibleRefresh())
	defer f.scheduler.Close()
	f.scheduler.Observe()
	due, ok := f.scheduler.NextRefreshAt()
	if !ok || !due.Equal(time.Date(2026, 1, 1, 0, 9, 0, 0, time.UTC)) {
		t.Fatalf("next refresh due = %v, scheduled=%v", due, ok)
	}
	f.clock.Advance(8 * time.Minute)
	f.scheduler.Wait()
	if f.scheduler.Requests() != 0 {
		t.Fatal("refresh fired before expiration lead window")
	}
	f.clock.Advance(time.Minute)
	f.scheduler.Wait()
	if f.scheduler.Requests() != 1 || len(f.records) != 1 {
		t.Fatalf("expected one refresh, requests=%d records=%d decision=%+v", f.scheduler.Requests(), len(f.records), f.scheduler.LastDecision())
	}
	rec := f.records[0]
	if rec.SessionID != "sess" || rec.AgentID != "" || rec.Category != "cache-keepalive" || rec.Provider != "synthetic" || rec.CostKnown != true || rec.InputTokens != 100000 || rec.CachedReadTokens != 80000 {
		t.Fatalf("refresh record attribution/accounting = %+v", rec)
	}
	state := f.observer.State(f.partition, "")
	if !state.ConfirmedHit || state.Expired || !state.ExpirationKnown || !state.EstimatedExpiresAt.Equal(time.Date(2026, 1, 1, 0, 19, 0, 0, time.UTC)) {
		t.Fatalf("refresh did not extend estimated expiration: %+v", state)
	}
}

func TestKeepaliveProviderModelSwitchDisablesStaleRefresh(t *testing.T) {
	var calls int
	f := newKAFixture(t, eligibleKeepaliveConfig(), refreshCapability(), eligiblePrice(), func(ctx context.Context, rc RefreshContext) (RefreshUsage, error) {
		calls++
		return RefreshUsage{}, nil
	})
	defer f.scheduler.Close()
	f.scheduler.Observe()
	changed := f.partition
	changed.Model = "m2"
	f.scheduler.SetContext(changed, refreshCapability(), eligiblePrice())
	if _, scheduled := f.scheduler.NextRefreshAt(); scheduled {
		t.Fatal("provider/model switch must cancel pending refresh")
	}
	f.clock.Advance(time.Hour)
	f.scheduler.Wait()
	if calls != 0 || f.scheduler.Requests() != 0 {
		t.Fatalf("stale refresh made calls after model switch: %d", calls)
	}
	if f.scheduler.LastDecision().Reason != "" {
		t.Fatalf("unexpected decision after switch: %+v", f.scheduler.LastDecision())
	}
}

func TestKeepaliveUnknownBehaviorOrPricingDoesNotCall(t *testing.T) {
	// Unknown cache behavior: no timer or call.
	unknownCap := UnknownCapability()
	f := newKAFixture(t, eligibleKeepaliveConfig(), unknownCap, eligiblePrice(), eligibleRefresh())
	f.scheduler.Observe()
	if _, scheduled := f.scheduler.NextRefreshAt(); scheduled {
		t.Fatal("unknown cache behavior must not schedule")
	}
	f.clock.Advance(time.Hour)
	f.scheduler.Wait()
	if f.scheduler.Requests() != 0 {
		t.Fatal("unknown behavior refresh call")
	}
	f.scheduler.Close()

	// Missing pricing: timer may wake to evaluate, but no request is made.
	unknownPrice := eligiblePrice()
	unknownPrice.CachedInputKnown = false
	f2 := newKAFixture(t, eligibleKeepaliveConfig(), refreshCapability(), unknownPrice, eligibleRefresh())
	defer f2.scheduler.Close()
	f2.scheduler.Observe()
	f2.clock.Advance(9 * time.Minute)
	f2.scheduler.Wait()
	if f2.scheduler.Requests() != 0 || f2.scheduler.LastDecision().Reason != "pricing_unknown" {
		t.Fatalf("unknown pricing must block refresh: requests=%d decision=%+v", f2.scheduler.Requests(), f2.scheduler.LastDecision())
	}
}

func TestKeepaliveInsufficientSavingsIdleSpendBudgetAndRequestLimits(t *testing.T) {
	t.Run("insufficient_savings", func(t *testing.T) {
		price := eligiblePrice()
		price.CachedInputPerMillion = 9.9 // almost no cache discount
		f := newKAFixture(t, eligibleKeepaliveConfig(), refreshCapability(), price, eligibleRefresh())
		defer f.scheduler.Close()
		f.scheduler.Observe()
		f.clock.Advance(9 * time.Minute)
		f.scheduler.Wait()
		if f.scheduler.Requests() != 0 || f.scheduler.LastDecision().Reason != "insufficient_savings" {
			t.Fatalf("expected insufficient savings: requests=%d decision=%+v", f.scheduler.Requests(), f.scheduler.LastDecision())
		}
	})
	t.Run("idle_limit", func(t *testing.T) {
		cfg := eligibleKeepaliveConfig()
		cfg.MaxIdle = 5 * time.Minute
		f := newKAFixture(t, cfg, refreshCapability(), eligiblePrice(), eligibleRefresh())
		defer f.scheduler.Close()
		f.scheduler.Observe()
		f.clock.Advance(9 * time.Minute)
		f.scheduler.Wait()
		if f.scheduler.Requests() != 0 || f.scheduler.LastDecision().Reason != "idle_limit" {
			t.Fatalf("expected idle limit: requests=%d decision=%+v", f.scheduler.Requests(), f.scheduler.LastDecision())
		}
	})
	t.Run("spend_limit", func(t *testing.T) {
		cfg := eligibleKeepaliveConfig()
		cfg.MaxSpendUSD = 0.3 // first actual refresh cost ~0.28 leaves too little
		f := newKAFixture(t, cfg, refreshCapability(), eligiblePrice(), eligibleRefresh())
		defer f.scheduler.Close()
		f.scheduler.Observe()
		f.clock.Advance(9 * time.Minute)
		f.scheduler.Wait()
		if f.scheduler.Requests() != 1 {
			t.Fatalf("first refresh should succeed: %d", f.scheduler.Requests())
		}
		f.clock.Advance(9 * time.Minute)
		f.scheduler.Wait()
		if f.scheduler.Requests() != 1 || f.scheduler.LastDecision().Reason != "spend_limit" {
			t.Fatalf("spend limit not enforced: requests=%d decision=%+v", f.scheduler.Requests(), f.scheduler.LastDecision())
		}
	})
	t.Run("request_limit", func(t *testing.T) {
		cfg := eligibleKeepaliveConfig()
		cfg.MaxRequests = 1
		f := newKAFixture(t, cfg, refreshCapability(), eligiblePrice(), eligibleRefresh())
		defer f.scheduler.Close()
		f.scheduler.Observe()
		f.clock.Advance(9 * time.Minute)
		f.scheduler.Wait()
		if f.scheduler.Requests() != 1 {
			t.Fatalf("first refresh should succeed: %d", f.scheduler.Requests())
		}
		f.clock.Advance(9 * time.Minute)
		f.scheduler.Wait()
		if f.scheduler.Requests() != 1 || f.scheduler.LastDecision().Reason != "request_limit" {
			t.Fatalf("request limit not enforced: requests=%d decision=%+v", f.scheduler.Requests(), f.scheduler.LastDecision())
		}
	})
	t.Run("budget_callback", func(t *testing.T) {
		f := newKAFixture(t, eligibleKeepaliveConfig(), refreshCapability(), eligiblePrice(), eligibleRefresh())
		f.scheduler.mu.Lock()
		f.scheduler.budgetRemaining = func() (float64, bool) { return 0.01, true }
		f.scheduler.mu.Unlock()
		defer f.scheduler.Close()
		f.scheduler.Observe()
		f.clock.Advance(9 * time.Minute)
		f.scheduler.Wait()
		if f.scheduler.Requests() != 0 || f.scheduler.LastDecision().Reason != "budget_insufficient" {
			t.Fatalf("budget callback not enforced: requests=%d decision=%+v", f.scheduler.Requests(), f.scheduler.LastDecision())
		}
	})
}

func TestKeepaliveContradictedObservationsStopFurtherRefresh(t *testing.T) {
	cfg := eligibleKeepaliveConfig()
	var calls int
	refresh := func(ctx context.Context, rc RefreshContext) (RefreshUsage, error) {
		calls++
		if calls == 1 {
			return RefreshUsage{
				RawUsage: RawUsage{InputTokens: 100000, OutputTokens: 1, CachedInputTokens: 80000, CachedReported: true},
				Reported: true,
			}, nil
		}
		return RefreshUsage{
			RawUsage: RawUsage{InputTokens: 100000, OutputTokens: 1, CachedInputTokens: 0, CachedReported: true},
			Reported: true,
		}, nil
	}
	f := newKAFixture(t, cfg, refreshCapability(), eligiblePrice(), refresh)
	defer f.scheduler.Close()
	f.scheduler.Observe()
	f.clock.Advance(9 * time.Minute)
	f.scheduler.Wait()
	if calls != 1 {
		t.Fatalf("first refresh calls = %d", calls)
	}
	f.clock.Advance(9 * time.Minute)
	f.scheduler.Wait()
	if calls != 2 {
		t.Fatalf("second refresh calls = %d", calls)
	}
	// Contradicted observation must stop automatic further scheduling.
	f.clock.Advance(2 * time.Hour)
	f.scheduler.Wait()
	if calls != 2 {
		t.Fatalf("refresh continued after contradicting observation: calls=%d", calls)
	}
}

func TestKeepaliveDoesNotOverlapOrdinaryRequests(t *testing.T) {
	var calls int
	f := newKAFixture(t, eligibleKeepaliveConfig(), refreshCapability(), eligiblePrice(), func(ctx context.Context, rc RefreshContext) (RefreshUsage, error) {
		calls++
		return eligibleRefresh()(ctx, rc)
	})
	defer f.scheduler.Close()
	f.scheduler.Observe()
	f.scheduler.BeginRequest()
	if _, scheduled := f.scheduler.NextRefreshAt(); scheduled {
		t.Fatal("pending timer must be stopped while ordinary request is active")
	}
	f.clock.Advance(5 * time.Minute)
	f.scheduler.Wait()
	if calls != 0 {
		t.Fatalf("refresh overlapped ordinary request: %d", calls)
	}
	f.scheduler.EndRequest()
	f.clock.Advance(4 * time.Minute)
	f.scheduler.Wait()
	if calls != 1 {
		t.Fatalf("refresh did not resume after ordinary request: %d", calls)
	}
}

func TestKeepaliveCancellationAndCloseStopInFlightAndTimer(t *testing.T) {
	started := make(chan struct{})
	cfg := eligibleKeepaliveConfig()
	f := newKAFixture(t, cfg, refreshCapability(), eligiblePrice(), func(ctx context.Context, rc RefreshContext) (RefreshUsage, error) {
		close(started)
		<-ctx.Done()
		return RefreshUsage{}, ctx.Err()
	})
	f.scheduler.Observe()
	f.clock.Advance(9 * time.Minute)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("refresh did not start")
	}
	f.scheduler.Close()
	if f.scheduler.Requests() != 1 {
		t.Fatalf("cancelled attempt not counted: %d", f.scheduler.Requests())
	}
	f.mu.Lock()
	records := append([]RefreshRecord(nil), f.records...)
	f.mu.Unlock()
	if len(records) != 1 || records[0].Err == "" {
		t.Fatalf("cancelled refresh not attributed: %+v", records)
	}
	if _, scheduled := f.scheduler.NextRefreshAt(); scheduled {
		t.Fatal("closed scheduler left timer")
	}
	f.clock.Advance(time.Hour)
	f.scheduler.Wait()
	if f.scheduler.Requests() != 1 {
		t.Fatal("closed scheduler made extra refresh attempt")
	}
}

func TestKeepaliveRefreshErrorNoRetryLoop(t *testing.T) {
	var calls int
	f := newKAFixture(t, eligibleKeepaliveConfig(), refreshCapability(), eligiblePrice(), func(ctx context.Context, rc RefreshContext) (RefreshUsage, error) {
		calls++
		return RefreshUsage{}, errors.New("synthetic provider failed")
	})
	defer f.scheduler.Close()
	f.scheduler.Observe()
	f.clock.Advance(9 * time.Minute)
	f.scheduler.Wait()
	if calls != 1 {
		t.Fatalf("calls=%d", calls)
	}
	f.clock.Advance(2 * time.Hour)
	f.scheduler.Wait()
	if calls != 1 {
		t.Fatalf("failed refresh retried or unbounded timer: calls=%d", calls)
	}
	f.mu.Lock()
	records := append([]RefreshRecord(nil), f.records...)
	f.mu.Unlock()
	if len(records) != 1 || records[0].Err == "" {
		t.Fatalf("failed refresh record = %+v", records)
	}
}

