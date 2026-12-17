package runtimebuild

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/cacheeconomics"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/tokens"
	"github.com/featheragent/featheragent/internal/usage"
)

func capabilityOverride(spec config.ProviderCacheSpec) cacheeconomics.CapabilityOverride {
	override := cacheeconomics.CapabilityOverride{
		Profile:     spec.Profile,
		Controls:    append([]string(nil), spec.Controls...),
		UsageFields: append([]string(nil), spec.UsageFields...),
		Source:      spec.Source,
	}
	if strings.TrimSpace(spec.Support) != "" {
		support := cacheeconomics.Support(strings.ToLower(strings.TrimSpace(spec.Support)))
		override.Support = &support
	}
	if strings.TrimSpace(spec.Matching) != "" {
		matching := cacheeconomics.Matching(strings.ToLower(strings.TrimSpace(spec.Matching)))
		override.Matching = &matching
	}
	if spec.MinPrefixTokens != nil {
		v := *spec.MinPrefixTokens
		override.MinPrefixTokens = &v
	}
	if spec.BlockGranularityTokens != nil {
		v := *spec.BlockGranularityTokens
		override.BlockGranularityTokens = &v
	}
	if spec.LifetimeSeconds != nil {
		v := time.Duration(*spec.LifetimeSeconds) * time.Second
		override.Lifetime = &v
	}
	if spec.RefreshSupported != nil {
		v := *spec.RefreshSupported
		override.RefreshSupported = &v
	}
	if spec.Automatic != nil {
		v := *spec.Automatic
		override.Automatic = &v
	}
	if spec.Explicit != nil {
		v := *spec.Explicit
		override.Explicit = &v
	}
	return override
}

func cacheCapabilityForProvider(providerName string, provider config.Provider) cacheeconomics.CacheCapability {
	return cacheeconomics.ResolveCapability(providerName, provider.BaseURL, capabilityOverride(provider.Cache))
}

func observerForConfig(cfg config.Config) *cacheeconomics.Observer {
	return cacheeconomics.NewObserver(cacheeconomics.ObserverOptions{
		Capabilities: func(providerName, model string) cacheeconomics.CacheCapability {
			provider, ok := cfg.Providers[providerName]
			if !ok {
				return cacheeconomics.UnknownCapability()
			}
			return cacheCapabilityForProvider(providerName, provider)
		},
	})
}

func nonSecretAccountKey(providerName string, provider config.Provider) string {
	// Account boundary uses endpoint/config identifiers, never raw credentials.
	sum := sha256.Sum256([]byte(providerName + "\x00" + provider.BaseURL + "\x00" + provider.APIKeyEnv))
	return hex.EncodeToString(sum[:8])
}

func cachePriceFromConfig(cfg config.Config, model string) cacheeconomics.Price {
	price := cfg.PriceFor(model)
	return cacheeconomics.Price{
		InputPerMillion:       price.InputPerMillion,
		OutputPerMillion:      price.OutputPerMillion,
		CachedInputPerMillion: price.CachedPerMillion,
		CacheWritePerMillion:  price.CacheWritePerMillion,
		InputKnown:            price.Known,
		OutputKnown:           price.Known,
		CachedInputKnown:      price.HasCached,
		CacheWriteKnown:       price.HasCacheWrite,
	}
}

func usagePricingFromConfig(cfg config.Config) map[string]usage.Pricing {
	pricing := map[string]usage.Pricing{}
	for _, profile := range cfg.Subagents {
		if profile.Model == "" {
			continue
		}
		price := cfg.PriceFor(profile.Model)
		pricing[profile.Model] = usage.Pricing{
			InputPerMillion:      price.InputPerMillion,
			OutputPerMillion:     price.OutputPerMillion,
			CachedPerMillion:     price.CachedPerMillion,
			CacheWritePerMillion: price.CacheWritePerMillion,
			Known:                price.Known,
			HasCachedPrice:       price.HasCached,
			HasCacheWritePrice:   price.HasCacheWrite,
		}
	}
	return pricing
}

func providerNameForRole(cfg config.Config, role string) string {
	_, profile, ok := cfg.ProfileForRole(role)
	if !ok {
		return ""
	}
	providerName, _, ok := cfg.ProviderFor(profile)
	if !ok {
		return ""
	}
	return providerName
}

func providerNameForProfile(cfg config.Config, profile config.Subagent) string {
	providerName, _, ok := cfg.ProviderFor(profile)
	if !ok {
		return ""
	}
	return providerName
}

func observedUsageProvider(inner agent.Provider, tracker *usage.Tracker, counter *tokens.Counter, category, agentID string, cfg config.Config, providerName string, observer *cacheeconomics.Observer) *usage.Provider {
	account := ""
	if provider, ok := cfg.Providers[providerName]; ok {
		account = nonSecretAccountKey(providerName, provider)
	}
	return &usage.Provider{
		Inner:         inner,
		Tracker:       tracker,
		Counter:       counter,
		Category:      category,
		AgentID:       agentID,
		CacheObserver: observer,
		CacheProvider: providerName,
		CacheAccount:  account,
	}
}

// cacheRuntimeOptions allows deterministic lifecycle tests to inject a fake
// clock. RefreshFor can be supplied by tests; production uses the provider
// adapter allowlist below.
type cacheRuntimeOptions struct {
	Clock      cacheeconomics.Clock
	RefreshFor func(agent.Provider) cacheeconomics.RefreshFunc
	Observer   *cacheeconomics.Observer
}

// cacheRuntime owns the cache observer and every keepalive scheduler created
// for one runtime tree. Child subagent runtimes share the observer but own a
// separate scheduler set so workers can close their timers independently.
type cacheRuntime struct {
	cfg        config.Config
	sessionID  string
	tracker    *usage.Tracker
	counter    *tokens.Counter
	observer   *cacheeconomics.Observer
	ownsObs    bool
	clock      cacheeconomics.Clock
	refreshFor func(agent.Provider) cacheeconomics.RefreshFunc

	mu         sync.Mutex
	schedulers []*cacheeconomics.KeepaliveScheduler
	closed     bool
}

func verifiedRefreshForProvider(inner agent.Provider) cacheeconomics.RefreshFunc {
	if inner == nil {
		return nil
	}
	// Only providers that explicitly implement the verified refresh adapter
	// interface can be refreshed. Capability configuration alone never enables
	// real refresh execution.
	adapter, ok := inner.(cacheeconomics.RefreshAdapter)
	if !ok {
		return nil
	}
	return func(ctx context.Context, refreshCtx cacheeconomics.RefreshContext) (cacheeconomics.RefreshUsage, error) {
		return adapter.RefreshCache(ctx, refreshCtx)
	}
}

func keepaliveConfigFromConfig(cfg config.CacheKeepalive) cacheeconomics.KeepaliveConfig {
	timeout := time.Duration(cfg.RequestTimeoutSeconds) * time.Second
	if cfg.Enabled && timeout <= 0 {
		timeout = 30 * time.Second
	}
	return cacheeconomics.KeepaliveConfig{
		Enabled:               cfg.Enabled,
		MaxIdle:               time.Duration(cfg.MaxIdleSeconds) * time.Second,
		MinInterval:           time.Duration(cfg.MinIntervalSeconds) * time.Second,
		MaxRequests:           cfg.MaxRequests,
		MaxRequestsPerHour:    cfg.MaxRequestsPerHour,
		MaxSpendUSD:           cfg.MaxSpendUSD,
		MinExpectedSavingsUSD: cfg.MinExpectedSavingsUSD,
		ContinueProbability:   cfg.ContinueProbability,
		ExpectedOutputTokens:  cfg.ExpectedOutputTokens,
		RefreshLead:           time.Duration(cfg.RefreshLeadSeconds) * time.Second,
		RequestTimeout:        timeout,
	}
}

func newCacheRuntime(cfg config.Config, sessionID string, tracker *usage.Tracker, counter *tokens.Counter, opts cacheRuntimeOptions) *cacheRuntime {
	now := time.Now
	if opts.Clock != nil {
		now = opts.Clock.Now
	}
	c := &cacheRuntime{
		cfg:        cfg,
		sessionID:  sessionID,
		tracker:    tracker,
		counter:    counter,
		clock:      opts.Clock,
		refreshFor: opts.RefreshFor,
	}
	if c.refreshFor == nil {
		c.refreshFor = verifiedRefreshForProvider
	}
	if opts.Observer != nil {
		c.observer = opts.Observer
		c.ownsObs = false
	} else {
		c.observer = cacheeconomics.NewObserver(cacheeconomics.ObserverOptions{
			Now: now,
			Capabilities: func(providerName, model string) cacheeconomics.CacheCapability {
				provider, ok := cfg.Providers[providerName]
				if !ok {
					return cacheeconomics.UnknownCapability()
				}
				return cacheCapabilityForProvider(providerName, provider)
			},
		})
		c.ownsObs = true
	}
	return c
}

// child shares the observer/configuration but gets its own schedulers and
// close lifecycle, preventing subagent timers from leaking into the parent.
func (c *cacheRuntime) child() *cacheRuntime {
	if c == nil {
		return nil
	}
	return &cacheRuntime{
		cfg:        c.cfg,
		sessionID:  c.sessionID,
		tracker:    c.tracker,
		counter:    c.counter,
		observer:   c.observer,
		ownsObs:    false,
		clock:      c.clock,
		refreshFor: c.refreshFor,
	}
}

func (c *cacheRuntime) accountFor(providerName string) string {
	if provider, ok := c.cfg.Providers[providerName]; ok {
		return nonSecretAccountKey(providerName, provider)
	}
	return ""
}

func (c *cacheRuntime) capabilityFor(providerName string) cacheeconomics.CacheCapability {
	provider, ok := c.cfg.Providers[providerName]
	if !ok {
		return cacheeconomics.UnknownCapability()
	}
	return cacheCapabilityForProvider(providerName, provider)
}

func (c *cacheRuntime) session() string {
	if c.tracker != nil {
		if id := c.tracker.Session(); id != "" {
			return id
		}
	}
	return c.sessionID
}

func (c *cacheRuntime) budgetRemaining() func() (float64, bool) {
	maxCost := c.cfg.Budget.MaxCostUSD
	if maxCost <= 0 {
		return nil
	}
	return func() (float64, bool) {
		if c.tracker == nil {
			return 0, false
		}
		snapshot := c.tracker.Snapshot(time.Now()).Session
		if !snapshot.CostKnown {
			return 0, false
		}
		remaining := maxCost - snapshot.CostUSD
		if remaining < 0 {
			remaining = 0
		}
		return remaining, true
	}
}

type providerKeepalive struct {
	runtime      *cacheRuntime
	scheduler    *cacheeconomics.KeepaliveScheduler
	providerName string
	account      string
	partition    cacheeconomics.Partition
	scope        string
	agentID      string
	model        string
	category     string
	mu           sync.Mutex
}

func (k *providerKeepalive) BeginRequest() {
	if k.scheduler != nil {
		k.scheduler.BeginRequest()
	}
}

func (k *providerKeepalive) EndRequest() {
	if k.scheduler != nil {
		k.scheduler.EndRequest()
	}
}

// SetModel detects a session model switch. The scheduler permanently disables
// itself on a provider/model boundary change, so an old refresh can never be
// sent to a new model. A fresh runtime re-enables keepalive for that model.
func (k *providerKeepalive) SetModel(model string) {
	if model == "" {
		return
	}
	k.mu.Lock()
	modelChanged := model != k.model
	if modelChanged {
		k.model = model
	}
	k.mu.Unlock()
	if !modelChanged || k.runtime == nil || k.scheduler == nil {
		return
	}
	partition := k.partition
	partition.Model = model
	k.scheduler.SetContext(partition, k.runtime.capabilityFor(k.providerName), cachePriceFromConfig(k.runtime.cfg, model))
}

func (k *providerKeepalive) record(record cacheeconomics.RefreshRecord) {
	if k.runtime == nil || k.runtime.tracker == nil {
		return
	}
	sessionID := record.SessionID
	if sessionID == "" {
		sessionID = k.runtime.session()
	}
	var net *float64
	if record.Err == "" && record.CostKnown && record.Reported && record.CachedKnown && record.CachedReadTokens > 0 {
		value := record.EstimatedNetSavingsUSD
		net = &value
	}
	_ = k.runtime.tracker.RecordCall(usage.Call{
		SessionID:                       sessionID,
		AgentID:                         k.agentID,
		Model:                           record.Model,
		Category:                        record.Category,
		InputTokens:                     record.InputTokens,
		OutputTokens:                    record.OutputTokens,
		CachedTokens:                    record.CachedReadTokens,
		CacheCreationTokens:             record.CacheCreationTokens,
		CachedKnown:                     record.CachedKnown,
		CacheCreationKnown:              record.CacheCreationKnown,
		Reported:                        record.Reported,
		ProviderCostUSD:                 record.ProviderCostUSD,
		EstimatedNetKeepaliveSavingsUSD: net,
	})
}

func (c *cacheRuntime) wrap(inner agent.Provider, category, agentID, cacheScope, providerName, model string) *usage.Provider {
	scope := cacheScope
	if scope == "" {
		scope = agentID
	}
	account := c.accountFor(providerName)
	partition := cacheeconomics.Partition{
		Provider:  providerName,
		Account:   account,
		Model:     model,
		SessionID: c.session(),
	}
	var refresh cacheeconomics.RefreshFunc
	if inner != nil && c.refreshFor != nil {
		refresh = c.refreshFor(inner)
	}
	lifecycle := &providerKeepalive{
		runtime:      c,
		providerName: providerName,
		account:      account,
		partition:    partition,
		scope:        scope,
		agentID:      agentID,
		model:        model,
		category:     category,
	}
	scheduler := cacheeconomics.NewKeepaliveScheduler(cacheeconomics.KeepaliveOptions{
		Config:          keepaliveConfigFromConfig(c.cfg.Cache.Keepalive),
		Clock:           c.clock,
		Observer:        c.observer,
		Capability:      c.capabilityFor(providerName),
		Price:           cachePriceFromConfig(c.cfg, model),
		Partition:       partition,
		AgentID:         scope,
		Refresh:         refresh,
		Recorder:        lifecycle.record,
		BudgetRemaining: c.budgetRemaining(),
	})
	lifecycle.scheduler = scheduler
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		scheduler.Close()
	} else {
		c.schedulers = append(c.schedulers, scheduler)
		c.mu.Unlock()
	}
	return &usage.Provider{
		Inner:            inner,
		Tracker:          c.tracker,
		Counter:          c.counter,
		Category:         category,
		AgentID:          agentID,
		CacheObserver:    c.observer,
		CacheProvider:    providerName,
		CacheAccount:     account,
		CacheScope:       cacheScope,
		RequestLifecycle: lifecycle,
	}
}

func (c *cacheRuntime) invalidateSession(sessionID string) {
	if c == nil || c.observer == nil {
		return
	}
	c.observer.InvalidateSession(sessionID)
	c.mu.Lock()
	schedulers := append([]*cacheeconomics.KeepaliveScheduler(nil), c.schedulers...)
	c.mu.Unlock()
	for _, s := range schedulers {
		s.Observe()
	}
}

func (c *cacheRuntime) invalidateAgent(partition cacheeconomics.Partition, agentID string) {
	if c == nil || c.observer == nil {
		return
	}
	c.observer.InvalidateAgent(partition, agentID)
	c.mu.Lock()
	schedulers := append([]*cacheeconomics.KeepaliveScheduler(nil), c.schedulers...)
	c.mu.Unlock()
	for _, s := range schedulers {
		s.Observe()
	}
}

func (c *cacheRuntime) Close() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	schedulers := c.schedulers
	c.schedulers = nil
	c.mu.Unlock()
	for _, scheduler := range schedulers {
		scheduler.Close()
	}
	if c.ownsObs && c.observer != nil {
		c.observer.Close()
	}
	return nil
}

// Close releases shared observers last so parent and child runtime cleanup
// remains safe regardless of shutdown order.
func (c *cacheRuntime) closeOwnedObserver() {
	if c != nil && c.ownsObs && c.observer != nil {
		c.observer.Close()
	}
}
