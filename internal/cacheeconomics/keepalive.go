package cacheeconomics

import (
	"context"
	"errors"
	"math"
	"sync"
	"time"
)

// Clock abstracts time so keepalive scheduling can be tested with fake clocks.
type Clock interface {
	Now() time.Time
	AfterFunc(d time.Duration, f func()) Timer
}

// Timer is the cancellable handle returned by Clock.AfterFunc.
type Timer interface {
	Stop()
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

func (realClock) AfterFunc(d time.Duration, f func()) Timer {
	return realTimer{timer: time.AfterFunc(d, f)}
}

type realTimer struct{ timer *time.Timer }

func (t realTimer) Stop() {
	if t.timer != nil {
		t.timer.Stop()
	}
}

// FakeClock is a deterministic clock for tests and simulations. Callbacks run
// synchronously from Advance after the clock reaches their due time.
type FakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
}

type fakeTimer struct {
	clock   *FakeClock
	due     time.Time
	fn      func()
	stopped bool
}

func (t *fakeTimer) Stop() {
	if t == nil || t.clock == nil {
		return
	}
	t.clock.mu.Lock()
	t.stopped = true
	t.clock.mu.Unlock()
}

// NewFakeClock returns a fake clock at start.
func NewFakeClock(start time.Time) *FakeClock {
	return &FakeClock{now: start}
}

func (c *FakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *FakeClock) AfterFunc(d time.Duration, f func()) Timer {
	if d < 0 {
		d = 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTimer{clock: c, due: c.now.Add(d), fn: f}
	c.timers = append(c.timers, t)
	return t
}

// Advance moves the clock forward and runs due callbacks in due-time order.
func (c *FakeClock) Advance(d time.Duration) {
	if d < 0 {
		d = 0
	}
	c.mu.Lock()
	target := c.now.Add(d)
	c.mu.Unlock()
	for {
		c.mu.Lock()
		var next *fakeTimer
		for _, t := range c.timers {
			if t.stopped || t.due.After(target) {
				continue
			}
			if next == nil || t.due.Before(next.due) {
				next = t
			}
		}
		if next == nil {
			c.now = target
			c.mu.Unlock()
			return
		}
		next.stopped = true
		if next.due.After(c.now) {
			c.now = next.due
		}
		fn := next.fn
		c.mu.Unlock()
		if fn != nil {
			fn()
		}
	}
}

// PendingTimers reports active timers (used by tests to assert bounded
// scheduling).
func (c *FakeClock) PendingTimers() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, t := range c.timers {
		if !t.stopped {
			n++
		}
	}
	return n
}

// KeepaliveConfig controls optional cache refresh requests. Disabled is the
// zero value; keepalive never runs unless explicitly enabled and every strict
// limit is configured.
type KeepaliveConfig struct {
	Enabled               bool
	MaxIdle               time.Duration
	MinInterval           time.Duration
	MaxRequests           int
	MaxRequestsPerHour    int
	MaxSpendUSD           float64
	MinExpectedSavingsUSD float64
	ContinueProbability   float64
	ExpectedOutputTokens  int
	RefreshLead           time.Duration
	RequestTimeout        time.Duration
}

// RefreshContext is passed to the provider refresh callback. It contains no
// conversation payload; the adapter captures only what it needs to resend the
// already-established prefix without mutating conversation state.
type RefreshContext struct {
	SessionID            string
	AgentID              string
	Partition            Partition
	Capability           CacheCapability
	EstimatedInputTokens int
}

// RefreshUsage is the normalized usage reported by a refresh request.
type RefreshUsage struct {
	RawUsage        RawUsage
	Reported        bool
	ProviderCostUSD *float64
	Normalized      TokenUsage
}

// RefreshFunc performs one provider-specific cache refresh request. It must be
// supplied by an adapter only when the provider reliably supports safe refresh
// semantics.
type RefreshFunc func(context.Context, RefreshContext) (RefreshUsage, error)

// RefreshAdapter is implemented by a provider that exposes a verified safe
// cache refresh mechanism. Providers that do not implement it are never
// refreshed, even if capability configuration claims refresh support.
type RefreshAdapter interface {
	RefreshCache(context.Context, RefreshContext) (RefreshUsage, error)
}

// RefreshRecord makes every attempted refresh attributable in usage
// accounting. SessionID and AgentID identify the originating session/worker;
// Category is always "cache-keepalive".
type RefreshRecord struct {
	At                     time.Time
	SessionID              string
	AgentID                string
	Provider               string
	Account                string
	Model                  string
	Category               string
	InputTokens            int
	CachedReadTokens       int
	CacheCreationTokens    int
	UncachedInputTokens    int
	OutputTokens           int
	CachedKnown            bool
	CacheCreationKnown     bool
	CostUSD                float64
	CostKnown              bool
	ProviderCostUSD        *float64
	Reported               bool
	EstimatedSavingsUSD    float64
	EstimatedNetSavingsUSD float64
	Err                    string
}

// KeepaliveOptions configures a scheduler bound to one session/agent/model.
type KeepaliveOptions struct {
	Config          KeepaliveConfig
	Clock           Clock
	Observer        *Observer
	Capability      CacheCapability
	Price           Price
	Partition       Partition
	AgentID         string
	Refresh         RefreshFunc
	Recorder        func(RefreshRecord)
	BudgetRemaining func() (float64, bool)
}

// KeepaliveDecision is the latest scheduler decision for observability/tests.
type KeepaliveDecision struct {
	At                 time.Time
	Allowed            bool
	Reason             string
	RefreshCostUSD     float64
	ExpectedSavingsUSD float64
}

// KeepaliveScheduler evaluates whether refreshing a confirmed warm cache is
// expected to cost less than allowing it to expire and rebuilding later.
type KeepaliveScheduler struct {
	mu              sync.Mutex
	cfg             KeepaliveConfig
	clock           Clock
	observer        *Observer
	capability      CacheCapability
	price           Price
	partition       Partition
	agentID         string
	refresh         RefreshFunc
	recorder        func(RefreshRecord)
	budgetRemaining func() (float64, bool)

	ctx          context.Context
	cancel       context.CancelFunc
	closed       bool
	disabled     bool
	changed      bool
	contradicted bool
	unverified   bool
	inflight     bool
	active       int
	timer        Timer
	timerToken   uint64
	nextToken    uint64
	requests     int
	spendUSD     float64
	lastRefresh  time.Time
	lastActivity time.Time
	attemptTimes []time.Time
	lastDecision KeepaliveDecision
	wg           sync.WaitGroup
}

// NewKeepaliveScheduler creates a disabled-by-default scheduler. The caller
// must explicitly set Config.Enabled after obtaining user opt-in.
func NewKeepaliveScheduler(opts KeepaliveOptions) *KeepaliveScheduler {
	clock := opts.Clock
	if clock == nil {
		clock = realClock{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &KeepaliveScheduler{
		cfg:             opts.Config,
		clock:           clock,
		observer:        opts.Observer,
		capability:      opts.Capability,
		price:           opts.Price,
		partition:       opts.Partition,
		agentID:         opts.AgentID,
		refresh:         opts.Refresh,
		recorder:        opts.Recorder,
		budgetRemaining: opts.BudgetRemaining,
		ctx:             ctx,
		cancel:          cancel,
		disabled:        !opts.Config.Enabled,
	}
}

// SetContext updates the active provider/model/capability/pricing boundary.
// A provider or model switch permanently disables this scheduler instance so
// a stale cache refresh can never be sent to the new model/provider.
func (s *KeepaliveScheduler) SetContext(partition Partition, capability CacheCapability, price Price) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.partition.Provider != "" || s.partition.Model != "" {
		if partition.Provider != s.partition.Provider || partition.Model != s.partition.Model {
			s.changed = true
			s.stopTimerLocked()
			return
		}
	}
	s.partition = partition
	s.capability = capability
	s.price = price
	if !s.capability.CacheSupported() || !s.capability.RefreshKnown || !s.capability.RefreshSupported {
		s.stopTimerLocked()
	}
}

// SetEnabled explicitly enables or disables keepalive (config opt-in).
func (s *KeepaliveScheduler) SetEnabled(enabled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.disabled = !enabled
	s.cfg.Enabled = enabled
	if !enabled {
		s.stopTimerLocked()
	}
}

// BeginRequest marks an ordinary request in progress. Pending keepalive
// timers are suspended so refresh and ordinary requests cannot overlap.
func (s *KeepaliveScheduler) BeginRequest() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.active++
	s.lastActivity = s.clock.Now()
	s.stopTimerLocked()
}

// EndRequest marks an ordinary request complete and reschedules if eligible.
func (s *KeepaliveScheduler) EndRequest() {
	s.mu.Lock()
	if s.active > 0 {
		s.active--
	}
	s.lastActivity = s.clock.Now()
	now := s.lastActivity
	s.mu.Unlock()
	s.Observe()
	s.mu.Lock()
	s.scheduleIfEligibleLocked(now)
	s.mu.Unlock()
}

// Observe updates activity state from the observer and schedules the next
// single keepalive timer when the cache is confirmed warm and eligible.
func (s *KeepaliveScheduler) Observe() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock.Now()
	s.lastActivity = now
	s.scheduleIfEligibleLocked(now)
}

func (s *KeepaliveScheduler) stopTimerLocked() {
	s.nextToken++
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
}

func (s *KeepaliveScheduler) scheduleIfEligibleLocked(now time.Time) {
	if s.closed || s.disabled || s.changed || s.contradicted || s.unverified || s.active > 0 || s.inflight {
		s.stopTimerLocked()
		return
	}
	if s.observer == nil || s.refresh == nil {
		s.stopTimerLocked()
		return
	}
	if !s.capability.CacheSupported() || !s.capability.RefreshKnown || !s.capability.RefreshSupported {
		s.stopTimerLocked()
		return
	}
	if !s.capability.LifetimeKnown || s.capability.Lifetime <= 0 {
		s.stopTimerLocked()
		return
	}
	state := s.observer.State(s.partition, s.agentID)
	if !state.Reported || !state.ConfirmedHit || state.Expired || !state.ExpirationKnown || state.ExpirationUncertain {
		s.stopTimerLocked()
		return
	}
	if !prefixUsable(state) {
		s.stopTimerLocked()
		return
	}
	expires := state.EstimatedExpiresAt
	if expires.IsZero() {
		s.stopTimerLocked()
		return
	}
	lead := s.cfg.RefreshLead
	if lead <= 0 {
		lead = s.capability.Lifetime / 4
		if lead > time.Minute {
			lead = time.Minute
		}
		if lead <= 0 {
			lead = s.capability.Lifetime / 2
		}
	}
	due := expires.Add(-lead)
	if !s.lastRefresh.IsZero() && s.lastRefresh.Add(s.cfg.MinInterval).After(due) {
		due = s.lastRefresh.Add(s.cfg.MinInterval)
	}
	if !due.After(now) {
		due = now.Add(time.Millisecond)
	}
	if !due.Before(expires) {
		s.stopTimerLocked()
		return
	}
	// If a prior timer is still pending for the same or earlier time, keep it.
	if s.timer != nil {
		return
	}
	s.nextToken++
	token := s.nextToken
	s.timerToken = token
	s.timer = s.clock.AfterFunc(due.Sub(now), func() {
		s.mu.Lock()
		if s.closed || s.timerToken != token {
			s.mu.Unlock()
			return
		}
		s.timer = nil
		s.mu.Unlock()
		s.fire()
	})
}

// NextRefreshAt returns the currently scheduled timer due time, if available
// through a fake clock. It is primarily useful in deterministic tests.
func (s *KeepaliveScheduler) NextRefreshAt() (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.timer == nil {
		return time.Time{}, false
	}
	if fake, ok := s.clock.(*FakeClock); ok {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		for _, t := range fake.timers {
			if !t.stopped {
				return t.due, true
			}
		}
	}
	return time.Time{}, false
}

func prefixUsable(state CacheState) bool {
	if state.PrefixMatched {
		return true
	}
	// A single observed request can prove a provider-side hit even though the
	// observer had no earlier local request to compare against (for example
	// after session restoration). Subsequent local prefix mismatches are not
	// usable.
	return state.ConfirmedHit && state.ObservedRequests <= 1
}

// LastDecision returns the most recent evaluation outcome.
func (s *KeepaliveScheduler) LastDecision() KeepaliveDecision {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastDecision
}

func (s *KeepaliveScheduler) fire() {
	s.mu.Lock()
	if s.closed || s.disabled || s.changed || s.contradicted || s.unverified || s.inflight || s.active > 0 {
		s.mu.Unlock()
		return
	}
	now := s.clock.Now()
	if s.observer == nil || s.refresh == nil {
		s.mu.Unlock()
		return
	}
	state := s.observer.State(s.partition, s.agentID)
	allowed, reason, cost, savings := s.evaluateLocked(now, state)
	d := KeepaliveDecision{At: now, Allowed: allowed, Reason: reason, RefreshCostUSD: cost, ExpectedSavingsUSD: savings}
	s.lastDecision = d
	if !allowed {
		s.mu.Unlock()
		return
	}
	s.inflight = true
	// Count the attempt before issuing it so total limits are strict even if a
	// provider call fails or is canceled.
	s.requests++
	s.attemptTimes = append(s.attemptTimes, now)
	s.trimAttemptsLocked(now)
	refresh := s.refresh
	expectedSavings := savings
	refreshCtx := RefreshContext{
		SessionID:            s.partition.SessionID,
		AgentID:              s.agentID,
		Partition:            s.partition,
		Capability:           s.capability,
		EstimatedInputTokens: state.LastInputTokens,
	}
	baseCtx, cancel := s.ctx, s.cancel
	_ = cancel
	timeout := s.cfg.RequestTimeout
	ctx := baseCtx
	var timeoutCancel context.CancelFunc
	if timeout > 0 {
		ctx, timeoutCancel = context.WithTimeout(baseCtx, timeout)
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		if timeoutCancel != nil {
			defer timeoutCancel()
		}
		outcome, err := refresh(ctx, refreshCtx)
		s.mu.Lock()
		s.inflight = false
		finished := s.clock.Now()
		normalized := outcome.Normalized
		if normalized.InputTokens == 0 && normalized.OutputTokens == 0 && normalized.CachedReadTokens == 0 && normalized.CacheCreationTokens == 0 {
			normalized = NormalizeProviderUsage(outcome.RawUsage, s.capability)
		}
		if !outcome.Reported {
			normalized.CachedKnown = false
			normalized.CacheCreationKnown = false
		}
		costUSD, costKnown := s.price.Cost(normalized)
		verified := false
		if err == nil {
			if !outcome.Reported || !normalized.CachedKnown {
				// Cache evidence is missing: never extend the estimated lifetime
				// or issue further refreshes from an unverified result.
				s.unverified = true
				s.stopTimerLocked()
			} else if normalized.CachedReadTokens == 0 && normalized.CacheCreationTokens == 0 {
				s.contradicted = true
			} else if !costKnown {
				s.unverified = true
				s.stopTimerLocked()
			} else if normalized.CachedReadTokens > 0 {
				verified = true
			} else {
				// A creation-only or other non-read result does not prove the
				// established cache prefix was refreshed.
				s.unverified = true
				s.stopTimerLocked()
			}
		}
		if err != nil {
			// Failed/cancelled requests are recorded for attribution but not
			// retried. No automatic retry loop exists.
			s.stopTimerLocked()
		} else if costKnown {
			s.spendUSD += costUSD
			s.lastRefresh = finished
		}
		if verified && s.observer != nil {
			s.observer.ExtendCache(s.partition, s.agentID, finished)
		}
		record := RefreshRecord{
			At:                  finished,
			SessionID:           s.partition.SessionID,
			AgentID:             s.agentID,
			Provider:            s.partition.Provider,
			Account:             s.partition.Account,
			Model:               s.partition.Model,
			Category:            "cache-keepalive",
			InputTokens:         normalized.InputTokens,
			CachedReadTokens:    normalized.CachedReadTokens,
			CacheCreationTokens: normalized.CacheCreationTokens,
			UncachedInputTokens: normalized.UncachedInputTokens,
			OutputTokens:        normalized.OutputTokens,
			CachedKnown:         normalized.CachedKnown,
			CacheCreationKnown:  normalized.CacheCreationKnown,
			CostUSD:             costUSD,
			CostKnown:           costKnown,
			ProviderCostUSD:     cloneFloatPointer(outcome.ProviderCostUSD),
			Reported:            outcome.Reported,
			EstimatedSavingsUSD: expectedSavings,
		}
		if err != nil {
			record.Err = err.Error()
		} else if verified && costKnown {
			record.EstimatedNetSavingsUSD = expectedSavings - costUSD
		}
		recorder := s.recorder
		s.mu.Unlock()
		if recorder != nil {
			recorder(record)
		}
		if err == nil {
			s.mu.Lock()
			resumeAt := s.clock.Now()
			s.scheduleIfEligibleLocked(resumeAt)
			s.mu.Unlock()
		}
	}()
	s.mu.Unlock()
}

func (s *KeepaliveScheduler) trimAttemptsLocked(now time.Time) {
	cutoff := now.Add(-time.Hour)
	kept := s.attemptTimes[:0]
	for _, at := range s.attemptTimes {
		if at.After(cutoff) {
			kept = append(kept, at)
		}
	}
	s.attemptTimes = kept
}

func (s *KeepaliveScheduler) evaluateLocked(now time.Time, state CacheState) (bool, string, float64, float64) {
	if s.closed {
		return false, "closed", 0, 0
	}
	if s.disabled {
		return false, "disabled", 0, 0
	}
	if s.changed {
		return false, "provider_model_changed", 0, 0
	}
	if s.contradicted {
		return false, "observations_contradict", 0, 0
	}
	if s.unverified {
		return false, "refresh_unverified", 0, 0
	}
	if s.refresh == nil || s.observer == nil {
		return false, "unavailable", 0, 0
	}
	if s.cfg.MaxRequests <= 0 || s.cfg.MaxSpendUSD <= 0 || s.cfg.MinInterval <= 0 || s.cfg.MaxRequestsPerHour <= 0 || s.cfg.MaxIdle <= 0 {
		return false, "limits_required", 0, 0
	}
	if !s.capability.CacheSupported() || !s.capability.RefreshKnown || !s.capability.RefreshSupported {
		return false, "refresh_unsupported", 0, 0
	}
	if !s.capability.LifetimeKnown || s.capability.Lifetime <= 0 {
		return false, "expiration_unknown", 0, 0
	}
	if !state.Reported || !state.ConfirmedHit || state.ConfirmedMiss || state.Unknown {
		return false, "cache_state_unknown", 0, 0
	}
	if state.Expired || !now.Before(state.EstimatedExpiresAt) {
		return false, "cache_expired", 0, 0
	}
	if !state.ExpirationKnown || state.ExpirationUncertain {
		return false, "expiration_uncertain", 0, 0
	}
	if !prefixUsable(state) {
		return false, "prefix_not_matched", 0, 0
	}
	if s.active > 0 {
		return false, "ordinary_request_active", 0, 0
	}
	if s.inflight {
		return false, "refresh_inflight", 0, 0
	}
	if s.cfg.MaxIdle > 0 && !s.lastActivity.IsZero() && now.Sub(s.lastActivity) > s.cfg.MaxIdle {
		return false, "idle_limit", 0, 0
	}
	if s.requests >= s.cfg.MaxRequests {
		return false, "request_limit", 0, 0
	}
	s.trimAttemptsLocked(now)
	if len(s.attemptTimes) >= s.cfg.MaxRequestsPerHour {
		return false, "rate_limit", 0, 0
	}
	if !s.lastRefresh.IsZero() && now.Sub(s.lastRefresh) < s.cfg.MinInterval {
		return false, "frequency_limit", 0, 0
	}
	if !s.price.InputKnown || !s.price.OutputKnown || !s.price.CachedInputKnown {
		return false, "pricing_unknown", 0, 0
	}
	if s.capability.Explicit && !s.price.CacheWriteKnown {
		return false, "pricing_unknown", 0, 0
	}

	inputTokens := state.LastInputTokens
	if inputTokens <= 0 {
		inputTokens = state.LastCachedTokens + state.LastUncachedTokens
	}
	if inputTokens <= 0 {
		return false, "usage_unknown", 0, 0
	}
	outputTokens := s.cfg.ExpectedOutputTokens
	if outputTokens <= 0 {
		outputTokens = state.LastOutputTokens
		if outputTokens <= 0 {
			// Conservatively include potential output charges instead of
			// assuming a refresh produces zero output.
			outputTokens = 1
		}
	}
	var inputRate float64
	if s.capability.Explicit {
		if !s.price.CacheWriteKnown {
			return false, "pricing_unknown", 0, 0
		}
		inputRate = s.price.CacheWritePerMillion
	} else if s.capability.Automatic {
		inputRate = s.price.CachedInputPerMillion
	} else {
		inputRate = s.price.InputPerMillion
	}
	refreshCost := (float64(inputTokens)*inputRate + float64(outputTokens)*s.price.OutputPerMillion) / 1_000_000

	cachedMass := state.LastCachedTokens
	if cachedMass <= 0 {
		return false, "cache_state_unknown", 0, 0
	}
	perRoundSavings := float64(cachedMass) * (s.price.InputPerMillion - s.price.CachedInputPerMillion) / 1_000_000
	if perRoundSavings <= 0 {
		return false, "insufficient_savings", refreshCost, 0
	}
	probability := s.cfg.ContinueProbability
	if probability <= 0 {
		// Conservative prior when the runtime has no stronger observation.
		probability = 0.5
	}
	if probability > 1 {
		probability = 1
	}
	futureRounds := 1.0
	if state.ObservedRequests > 0 {
		futureRounds = math.Max(1, float64(state.ObservedRequests)/2)
	}
	expectedSavings := perRoundSavings * futureRounds * probability
	if expectedSavings-refreshCost < s.cfg.MinExpectedSavingsUSD || expectedSavings <= refreshCost {
		return false, "insufficient_savings", refreshCost, expectedSavings
	}
	if s.spendUSD+refreshCost > s.cfg.MaxSpendUSD+1e-12 {
		return false, "spend_limit", refreshCost, expectedSavings
	}
	if s.budgetRemaining != nil {
		remaining, known := s.budgetRemaining()
		if !known || remaining < refreshCost {
			return false, "budget_insufficient", refreshCost, expectedSavings
		}
	}
	return true, "refresh_eligible", refreshCost, expectedSavings
}

// Close cancels pending refreshes/timers and releases resources. It is safe to
// call multiple times.
func (s *KeepaliveScheduler) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.stopTimerLocked()
	cancel := s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.wg.Wait()
}

// Wait blocks until any in-flight refresh attempt completes.
func (s *KeepaliveScheduler) Wait() {
	s.wg.Wait()
}

// Requests returns the number of refresh attempts made (bounded by
// MaxRequests).
func (s *KeepaliveScheduler) Requests() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests
}

// SpendUSD returns the locally estimated keepalive spend.
func (s *KeepaliveScheduler) SpendUSD() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.spendUSD
}

var errKeepaliveUnavailable = errors.New("cache keepalive is unavailable")
