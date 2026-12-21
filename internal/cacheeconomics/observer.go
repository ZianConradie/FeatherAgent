package cacheeconomics

import (
	"sync"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
)

// Partition identifies an independent cache-state boundary. Account is a
// non-secret account boundary identifier (for example a hash or configured
// label); raw credentials are never stored in observer state.
type Partition struct {
	Provider  string
	Account   string
	Model     string
	SessionID string
}

// CacheStateStatus distinguishes observed hits/misses from estimates and
// unknown provider behavior.
type CacheStateStatus string

const (
	CacheStatusConfirmedHit       CacheStateStatus = "confirmed_hit"
	CacheStatusConfirmedMiss      CacheStateStatus = "confirmed_miss"
	CacheStatusEstimatedHit       CacheStateStatus = "estimated_hit"
	CacheStatusExpectedExpiration CacheStateStatus = "expected_expiration"
	CacheStatusUnknown            CacheStateStatus = "unknown"
)

// CacheState is a bounded snapshot of cache state for one partition/agent.
type CacheState struct {
	Partition               Partition
	AgentID                 string
	Category                string
	Fingerprint             string
	ToolsFingerprint        string
	MessageCount            int
	ObservedRequests        int
	PrefixMatched           bool
	LastRequestAt           time.Time
	LastObservedAt          time.Time
	LastInputTokens         int
	LastCachedTokens        int
	LastUncachedTokens      int
	LastCacheCreationTokens int
	LastOutputTokens        int
	Reported                bool
	CachedKnown             bool
	CacheCreationKnown      bool
	ProviderCostUSD         *float64
	ConfirmedHit            bool
	ConfirmedMiss           bool
	EstimatedHit            bool
	Unknown                 bool
	Expired                 bool
	EstimatedExpiresAt      time.Time
	ExpirationKnown         bool
	ExpirationUncertain     bool
	Status                  CacheStateStatus
}

// RequestObservation is returned by ObserveRequest and must be passed to
// ObserveUsage so actual response usage is associated with this exact request.
type RequestObservation struct {
	Partition     Partition
	AgentID       string
	Category      string
	At            time.Time
	Fingerprint   PrefixFingerprint
	PrefixMatched bool
	capability    CacheCapability
}

// Observer tracks actual cache behavior and local prefix evidence without
// retaining full request contexts. State is bounded by MaxPartitions and each
// partition retains only one latest observation snapshot.
type Observer struct {
	mu            sync.Mutex
	now           func() time.Time
	capabilities  func(provider, model string) CacheCapability
	maxPartitions int
	order         []partitionKey
	partitions    map[partitionKey]*partitionState
	closed        bool
}

type partitionKey struct {
	Partition
	AgentID string
}

type partitionState struct {
	fingerprinter    *PrefixFingerprinter
	observedRequests int
	state            CacheState
	lastExpires      time.Time
	lastExpKnown     bool
	lastCached       int
	lastCachedKnown  bool
	hadHit           bool
}

// ObserverOptions configures an Observer. Capabilities may be nil, in which
// case every provider/model is treated as unknown.
type ObserverOptions struct {
	Now           func() time.Time
	Capabilities  func(provider, model string) CacheCapability
	MaxPartitions int
}

// NewObserver creates a bounded thread-safe observer.
func NewObserver(opts ObserverOptions) *Observer {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	maxPartitions := opts.MaxPartitions
	if maxPartitions <= 0 {
		maxPartitions = 64
	}
	return &Observer{
		now:           now,
		capabilities:  opts.Capabilities,
		maxPartitions: maxPartitions,
		partitions:    make(map[partitionKey]*partitionState),
	}
}

func (o *Observer) capabilityFor(provider, model string) CacheCapability {
	if o.capabilities == nil {
		return UnknownCapability()
	}
	return o.capabilities(provider, model)
}

func (o *Observer) getOrCreateLocked(key partitionKey) *partitionState {
	if state, ok := o.partitions[key]; ok {
		return state
	}
	if len(o.partitions) >= o.maxPartitions && len(o.order) > 0 {
		oldest := o.order[0]
		o.order = o.order[1:]
		delete(o.partitions, oldest)
	}
	state := &partitionState{fingerprinter: NewPrefixFingerprinter()}
	o.partitions[key] = state
	o.order = append(o.order, key)
	return state
}

// ObserveRequest records local prefix evidence before a provider request. A
// matching local prefix is only evidence of potential reuse, never proof of a
// provider-side cache hit.
func (o *Observer) ObserveRequest(partition Partition, agentID, category string, req agent.Request) RequestObservation {
	at := o.now()
	capability := o.capabilityFor(partition.Provider, partition.Model)
	fp := PrefixFingerprint{}
	prefixMatched := false
	o.mu.Lock()
	if !o.closed {
		key := partitionKey{Partition: partition, AgentID: agentID}
		state := o.getOrCreateLocked(key)
		fp = state.fingerprinter.Fingerprint(req)
		if state.state.Fingerprint != "" && capability.Support != SupportUnsupported {
			prefixMatched = fp.Incremental || (fp.Fingerprint == state.state.Fingerprint && fp.Tools == state.state.ToolsFingerprint)
		}
		state.state.Partition = partition
		state.state.AgentID = agentID
		state.state.Category = category
		state.state.Fingerprint = fp.Fingerprint
		state.state.ToolsFingerprint = fp.Tools
		state.observedRequests++
		state.state.ObservedRequests = state.observedRequests
		state.state.MessageCount = fp.MessageCount
		state.state.PrefixMatched = prefixMatched
		state.state.LastRequestAt = at
		// Mark expired state based on the new request time.
		o.refreshExpirationLocked(state, capability, at)
	}
	o.mu.Unlock()
	return RequestObservation{
		Partition:     partition,
		AgentID:       agentID,
		Category:      category,
		At:            at,
		Fingerprint:   fp,
		PrefixMatched: prefixMatched,
		capability:    capability,
	}
}

// ObserveUsage records actual provider usage for a request observation. When
// reported is false the cache state remains unknown rather than being treated
// as a confirmed miss.
func (o *Observer) ObserveUsage(obs RequestObservation, raw RawUsage, reported bool, providerCost *float64) CacheState {
	capability := obs.capability
	if capability.Support == "" {
		capability = o.capabilityFor(obs.Partition.Provider, obs.Partition.Model)
	}
	normalized := NormalizeProviderUsage(raw, capability)
	return o.ObserveNormalizedUsage(obs, normalized, reported, providerCost)
}

// ObserveNormalizedUsage records already-normalized usage produced by a
// provider adapter or the usage accounting layer.
func (o *Observer) ObserveNormalizedUsage(obs RequestObservation, normalized TokenUsage, reported bool, providerCost *float64) CacheState {
	at := o.now()
	capability := obs.capability
	if capability.Support == "" {
		capability = o.capabilityFor(obs.Partition.Provider, obs.Partition.Model)
	}
	normalized = normalized.Normalized()
	if !reported {
		normalized.CachedKnown = false
		normalized.CacheCreationKnown = false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	key := partitionKey{Partition: obs.Partition, AgentID: obs.AgentID}
	state := o.getOrCreateLocked(key)
	state.state.Partition = obs.Partition
	state.state.AgentID = obs.AgentID
	state.state.Category = obs.Category
	state.state.Fingerprint = obs.Fingerprint.Fingerprint
	state.state.ToolsFingerprint = obs.Fingerprint.Tools
	state.state.MessageCount = obs.Fingerprint.MessageCount
	state.state.PrefixMatched = obs.PrefixMatched
	state.state.LastRequestAt = obs.At
	state.state.LastObservedAt = at
	state.state.Reported = reported
	state.state.LastInputTokens = normalized.InputTokens
	state.state.LastCachedTokens = normalized.CachedReadTokens
	state.state.LastUncachedTokens = normalized.UncachedInputTokens
	state.state.LastCacheCreationTokens = normalized.CacheCreationTokens
	state.state.LastOutputTokens = normalized.OutputTokens
	state.state.CachedKnown = normalized.CachedKnown
	state.state.CacheCreationKnown = normalized.CacheCreationKnown
	state.state.ProviderCostUSD = cloneFloatPointer(providerCost)

	state.state.ConfirmedHit = false
	state.state.ConfirmedMiss = false
	state.state.Unknown = true
	state.lastCached = normalized.CachedReadTokens
	state.lastCachedKnown = normalized.CachedKnown

	if normalized.CachedKnown {
		if normalized.CachedReadTokens > 0 {
			state.state.ConfirmedHit = true
			state.state.Unknown = false
			state.hadHit = true
			if capability.LifetimeKnown && capability.Lifetime > 0 {
				state.lastExpires = at.Add(capability.Lifetime)
				state.lastExpKnown = true
			} else {
				state.lastExpires = time.Time{}
				state.lastExpKnown = false
			}
		} else {
			state.state.ConfirmedMiss = true
			state.state.Unknown = false
			// A confirmed miss means there is no confirmed warm cache to
			// expire, although an older estimated expiration may explain it.
			if state.lastExpKnown && !at.Before(state.lastExpires) {
				state.state.Expired = true
			}
			state.lastExpKnown = false
			state.lastExpires = time.Time{}
		}
	} else {
		// Provider does not report cache usage: retain uncertainty, but a
		// provider that is known unsupported/unknown has no estimated hit.
		state.lastExpKnown = false
		state.lastExpires = time.Time{}
	}
	o.refreshExpirationLocked(state, capability, at)
	o.populateDerivedLocked(state, capability, at)
	return state.state
}

func cloneFloatPointer(v *float64) *float64 {
	if v == nil {
		return nil
	}
	copy := *v
	return &copy
}

func (o *Observer) refreshExpirationLocked(state *partitionState, capability CacheCapability, now time.Time) {
	state.state.Expired = false
	state.state.ExpirationKnown = false
	state.state.ExpirationUncertain = true
	state.state.EstimatedExpiresAt = time.Time{}

	if !capability.CacheSupported() {
		state.state.ExpirationUncertain = true
		return
	}
	if state.lastExpKnown {
		state.state.ExpirationKnown = true
		state.state.ExpirationUncertain = false
		state.state.EstimatedExpiresAt = state.lastExpires
		if !now.Before(state.lastExpires) {
			state.state.Expired = true
		}
		return
	}
	if state.state.CachedKnown && state.state.LastCachedTokens == 0 && state.state.ConfirmedMiss {
		// Explicitly observed miss has no pending TTL.
		state.state.ExpirationKnown = true
		state.state.ExpirationUncertain = false
		return
	}
	// Lifetime unknown: locally matching prefixes cannot establish a safe
	// expiration time.
	state.state.ExpirationKnown = false
	state.state.ExpirationUncertain = true
}

func (o *Observer) populateDerivedLocked(state *partitionState, capability CacheCapability, now time.Time) {
	o.refreshExpirationLocked(state, capability, now)
	state.state.EstimatedHit = false
	switch {
	case !capability.CacheSupported():
		state.state.Unknown = true
		state.state.Status = CacheStatusUnknown
	case state.state.Expired:
		state.state.EstimatedHit = false
		state.state.Status = CacheStatusExpectedExpiration
	case state.state.ConfirmedHit:
		state.state.EstimatedHit = (state.state.PrefixMatched || state.state.ObservedRequests <= 1) && !state.state.ConfirmedMiss
		state.state.Status = CacheStatusConfirmedHit
	case state.state.ConfirmedMiss:
		state.state.EstimatedHit = false
		state.state.Status = CacheStatusConfirmedMiss
	case state.state.PrefixMatched:
		state.state.EstimatedHit = true
		state.state.Unknown = true
		state.state.Status = CacheStatusEstimatedHit
	default:
		state.state.Unknown = true
		state.state.Status = CacheStatusUnknown
	}
}

// State returns the current cache-state snapshot for a partition/agent. Time
// advancement can change status to expected_expiration even without a new
// observation.
func (o *Observer) State(partition Partition, agentID string) CacheState {
	o.mu.Lock()
	defer o.mu.Unlock()
	key := partitionKey{Partition: partition, AgentID: agentID}
	state, ok := o.partitions[key]
	if !ok {
		return CacheState{
			Partition:           partition,
			AgentID:             agentID,
			Unknown:             true,
			ExpirationUncertain: true,
			Status:              CacheStatusUnknown,
		}
	}
	capability := o.capabilityFor(partition.Provider, partition.Model)
	o.populateDerivedLocked(state, capability, o.now())
	return cloneCacheState(state.state)
}

func cloneCacheState(in CacheState) CacheState {
	in.ProviderCostUSD = cloneFloatPointer(in.ProviderCostUSD)
	return in
}

// InvalidateAgent clears prefix-matching state after compaction, a provider
// control change or other prefix rewrite. Actual usage history remains in the
// usage store; only cache-state observations for the boundary are reset.
func (o *Observer) InvalidateAgent(partition Partition, agentID string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	key := partitionKey{Partition: partition, AgentID: agentID}
	if state, ok := o.partitions[key]; ok {
		state.fingerprinter.Invalidate()
		state.observedRequests = 0
		state.state = CacheState{Partition: partition, AgentID: agentID, Unknown: true, ExpirationUncertain: true, Status: CacheStatusUnknown}
		state.lastExpires = time.Time{}
		state.lastExpKnown = false
		state.lastCached = 0
		state.lastCachedKnown = false
		state.hadHit = false
	}
}

// InvalidateSession clears cache state for every agent in a session.
func (o *Observer) InvalidateSession(sessionID string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for key, state := range o.partitions {
		if key.SessionID != sessionID {
			continue
		}
		state.fingerprinter.Invalidate()
		state.observedRequests = 0
		state.state = CacheState{Partition: key.Partition, AgentID: key.AgentID, Unknown: true, ExpirationUncertain: true, Status: CacheStatusUnknown}
		state.lastExpires = time.Time{}
		state.lastExpKnown = false
		state.lastCached = 0
		state.lastCachedKnown = false
		state.hadHit = false
	}
}

// ExtendCache records a successful provider cache refresh and extends the
// estimated expiration using the provider's documented TTL. It does not invent
// a TTL when the capability lifetime is unknown.
func (o *Observer) ExtendCache(partition Partition, agentID string, at time.Time) CacheState {
	o.mu.Lock()
	defer o.mu.Unlock()
	key := partitionKey{Partition: partition, AgentID: agentID}
	state, ok := o.partitions[key]
	if !ok {
		return CacheState{Partition: partition, AgentID: agentID, Unknown: true, ExpirationUncertain: true, Status: CacheStatusUnknown}
	}
	capability := o.capabilityFor(partition.Provider, partition.Model)
	if capability.CacheSupported() && capability.RefreshSupported && capability.LifetimeKnown && capability.Lifetime > 0 {
		state.lastExpires = at.Add(capability.Lifetime)
		state.lastExpKnown = true
		state.state.ConfirmedHit = true
		state.state.ConfirmedMiss = false
		state.state.Unknown = false
		if state.lastCached <= 0 {
			state.lastCached = state.state.LastCachedTokens
		}
	}
	o.populateDerivedLocked(state, capability, at)
	return cloneCacheState(state.state)
}

// ReleaseSession frees retained metadata for a closed/inactive session.
func (o *Observer) ReleaseSession(sessionID string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for key := range o.partitions {
		if key.SessionID != sessionID {
			continue
		}
		delete(o.partitions, key)
		o.removeOrderLocked(key)
	}
}

func (o *Observer) removeOrderLocked(key partitionKey) {
	for i, existing := range o.order {
		if existing == key {
			o.order = append(o.order[:i], o.order[i+1:]...)
			return
		}
	}
}

// PartitionCount reports retained metadata partitions (bounded by
// MaxPartitions).
func (o *Observer) PartitionCount() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.partitions)
}

// Close releases all observer state and stops future observations. It is safe
// to call multiple times.
func (o *Observer) Close() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.closed = true
	o.partitions = make(map[partitionKey]*partitionState)
	o.order = nil
}
