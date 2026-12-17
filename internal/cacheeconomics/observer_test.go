package cacheeconomics

import (
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
)

func observerRequest(content string) agent.Request {
	return agent.Request{
		Model:  "m",
		Effort: "medium",
		Tools:  []agent.ToolSpec{{Name: "read", Description: "read", Parameters: json.RawMessage(`{"type":"object"}`)}},
		Messages: []agent.Message{
			{Role: "system", Content: "system"},
			{Role: "user", Content: content},
		},
	}
}

func testObserver(t *testing.T, now *time.Time, cap CacheCapability, maxPartitions int) *Observer {
	t.Helper()
	return NewObserver(ObserverOptions{
		Now:           func() time.Time { return *now },
		Capabilities:  func(provider, model string) CacheCapability { return cap },
		MaxPartitions: maxPartitions,
	})
}

func TestObserverDistinguishesConfirmedHitMissUnknownAndEstimate(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	capability := OpenAIAutomaticCapability()
	obs := testObserver(t, &now, capability, 8)
	part := Partition{Provider: "openai", Account: "acct", Model: "m", SessionID: "s"}

	first := obs.ObserveRequest(part, "", "main", observerRequest("hello"))
	if first.PrefixMatched {
		t.Fatal("first request has no local prefix evidence")
	}
	state := obs.ObserveUsage(first, RawUsage{InputTokens: 1000, OutputTokens: 10, CachedInputTokens: 600, CachedReported: true}, true, nil)
	if !state.ConfirmedHit || state.ConfirmedMiss || state.Unknown || state.LastCachedTokens != 600 || state.LastUncachedTokens != 400 {
		t.Fatalf("confirmed hit state = %+v", state)
	}
	if state.ExpirationKnown || !state.ExpirationUncertain {
		t.Fatalf("OpenAI best-effort lifetime must remain expiration-uncertain: %+v", state)
	}
	if !state.Reported || state.LastInputTokens != 1000 {
		t.Fatalf("usage fields = %+v", state)
	}

	req := observerRequest("hello")
	req.Messages = append(req.Messages, agent.Message{Role: "assistant", Content: "world"})
	second := obs.ObserveRequest(part, "", "main", req)
	if !second.PrefixMatched || !second.Fingerprint.Incremental {
		t.Fatalf("expected local prefix evidence on append: %+v", second)
	}
	// Local prefix evidence alone is not proof of a provider hit.
	matchedState := obs.State(part, "")
	if matchedState.LastCachedTokens != 600 {
		t.Fatalf("local request observation must not fabricate provider hit: %+v", matchedState)
	}
	miss := obs.ObserveUsage(second, RawUsage{InputTokens: 1200, OutputTokens: 5, CachedInputTokens: 0, CachedReported: true}, true, nil)
	if !miss.ConfirmedMiss || miss.ConfirmedHit || miss.EstimatedHit || miss.Status != CacheStatusConfirmedMiss {
		t.Fatalf("confirmed miss state = %+v", miss)
	}

	// Unreported usage leaves cache state unknown rather than a miss.
	req.Messages = append(req.Messages, agent.Message{Role: "user", Content: "again"})
	third := obs.ObserveRequest(part, "", "main", req)
	unknown := obs.ObserveUsage(third, RawUsage{InputTokens: 1300, OutputTokens: 5}, false, nil)
	if unknown.ConfirmedHit || unknown.ConfirmedMiss || !unknown.Unknown || unknown.CachedKnown {
		t.Fatalf("unreported usage must stay unknown: %+v", unknown)
	}
	if !unknown.ExpirationUncertain {
		t.Fatalf("unknown usage expiration = %+v", unknown)
	}
}

func TestObserverEstimatedHitAndExpiration(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	capability := AnthropicExplicitCapability()
	capability.RefreshSupported = true
	capability.RefreshKnown = true
	obs := testObserver(t, &now, capability, 8)
	part := Partition{Provider: "anthropic", Account: "acct", Model: "m", SessionID: "s"}
	first := obs.ObserveRequest(part, "", "main", observerRequest("hello"))
	state := obs.ObserveUsage(first, RawUsage{
		InputTokens: 100, OutputTokens: 20, CacheReadInputTokens: 700, CacheCreationInputTokens: 200,
		CacheReadReported: true, CacheCreationReported: true,
	}, true, nil)
	if !state.ConfirmedHit || !state.ExpirationKnown || state.ExpirationUncertain || state.LastInputTokens != 1000 || state.LastCacheCreationTokens != 200 || state.LastUncachedTokens != 100 || !state.CacheCreationKnown {
		t.Fatalf("anthropic normalization/state = %+v", state)
	}
	expires := state.EstimatedExpiresAt
	if !expires.Equal(now.Add(5 * time.Minute)) {
		t.Fatalf("expiration = %v want %v", expires, now.Add(5*time.Minute))
	}
	now = expires.Add(-time.Second)
	if s := obs.State(part, ""); !s.EstimatedHit || s.Expired || s.ExpirationUncertain {
		t.Fatalf("before expiration = %+v", s)
	}
	now = expires
	if s := obs.State(part, ""); !s.Expired || s.Status != CacheStatusExpectedExpiration || s.EstimatedHit {
		t.Fatalf("at expiration = %+v", s)
	}
	// A successful refresh extends the documented TTL without inventing one.
	state = obs.ExtendCache(part, "", now)
	if !state.ExpirationKnown || state.Expired || !state.EstimatedExpiresAt.Equal(now.Add(5*time.Minute)) {
		t.Fatalf("extended state = %+v", state)
	}
}

func TestObserverPartitionsSubagentsBoundedAndConcurrent(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	obs := testObserver(t, &now, AnthropicExplicitCapability(), 2)
	mainPart := Partition{Provider: "p1", Account: "a1", Model: "m1", SessionID: "s1"}
	mainObs := obs.ObserveRequest(mainPart, "", "main", observerRequest("main"))
	obs.ObserveUsage(mainObs, RawUsage{InputTokens: 100, CacheReadInputTokens: 500, CacheReadReported: true, CacheCreationReported: true}, true, nil)

	subPart := mainPart
	subObs := obs.ObserveRequest(subPart, "sub-1", "subagent", observerRequest("sub"))
	obs.ObserveUsage(subObs, RawUsage{InputTokens: 100, CacheReadInputTokens: 0, CacheReadReported: true, CacheCreationReported: true}, true, nil)
	if s := obs.State(mainPart, ""); !s.ConfirmedHit || s.ConfirmedMiss {
		t.Fatalf("subagent miss contaminated main state: %+v", s)
	}
	if s := obs.State(subPart, "sub-1"); !s.ConfirmedMiss {
		t.Fatalf("subagent state = %+v", s)
	}

	// Provider/model/session/account boundaries are independent and bounded.
	other := Partition{Provider: "p2", Account: "a2", Model: "m2", SessionID: "s2"}
	otherObs := obs.ObserveRequest(other, "", "main", observerRequest("other"))
	obs.ObserveUsage(otherObs, RawUsage{InputTokens: 100, CacheReadInputTokens: 50, CacheReadReported: true, CacheCreationReported: true}, true, nil)
	if obs.PartitionCount() > 2 {
		t.Fatalf("partition metadata not bounded: %d", obs.PartitionCount())
	}
	obs.ReleaseSession("s2")
	if obs.PartitionCount() > 1 {
		t.Fatalf("release session left metadata: %d", obs.PartitionCount())
	}
	obs.InvalidateAgent(mainPart, "")
	if s := obs.State(mainPart, ""); !s.Unknown || s.ConfirmedHit {
		t.Fatalf("invalidate left state: %+v", s)
	}

	// Concurrent observation remains thread-safe.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			part := Partition{Provider: "p", Account: "a", Model: "m", SessionID: "concurrent"}
			for j := 0; j < 20; j++ {
				o := obs.ObserveRequest(part, "agent", "main", observerRequest("x"))
				obs.ObserveUsage(o, RawUsage{InputTokens: 100, CachedInputTokens: 50, CachedReported: true}, true, nil)
				_ = obs.State(part, "agent")
			}
		}()
	}
	wg.Wait()
	obs.Close()
	if obs.PartitionCount() != 0 {
		t.Fatal("Close should release metadata")
	}
}

func TestObserverSameProviderModelSessionDifferentAccountsStayIndependent(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	obs := testObserver(t, &now, AnthropicExplicitCapability(), 4)
	acctA := Partition{Provider: "p", Account: "account-a", Model: "m", SessionID: "same-session"}
	acctB := Partition{Provider: "p", Account: "account-b", Model: "m", SessionID: "same-session"}
	obsA := obs.ObserveRequest(acctA, "", "main", observerRequest("a"))
	obs.ObserveUsage(obsA, RawUsage{CacheReadInputTokens: 700, CacheReadReported: true, CacheCreationReported: true}, true, nil)
	obsB := obs.ObserveRequest(acctB, "", "main", observerRequest("b"))
	obs.ObserveUsage(obsB, RawUsage{CacheReadInputTokens: 0, CacheReadReported: true, CacheCreationReported: true}, true, nil)
	if s := obs.State(acctA, ""); !s.ConfirmedHit || s.LastCachedTokens != 700 {
		t.Fatalf("account-a state changed by account-b: %+v", s)
	}
	if s := obs.State(acctB, ""); !s.ConfirmedMiss || s.LastCachedTokens != 0 {
		t.Fatalf("account-b state = %+v", s)
	}
	obs.InvalidateAgent(acctA, "")
	if s := obs.State(acctA, ""); !s.Unknown {
		t.Fatalf("account-a invalidation failed: %+v", s)
	}
	if s := obs.State(acctB, ""); !s.ConfirmedMiss {
		t.Fatalf("account-a invalidation leaked into account-b: %+v", s)
	}
}
