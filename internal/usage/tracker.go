package usage

import (
	"sync"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
)

// Pricing is the configured per-million-token cost for a model. Known is false
// when the configuration does not provide enough information to estimate cost.
type Pricing struct {
	InputPerMillion      float64
	OutputPerMillion     float64
	CachedPerMillion     float64
	CacheWritePerMillion float64
	Known                bool
	HasCachedPrice       bool
	HasCacheWritePrice   bool
}

// Call is one completed model request.
type Call struct {
	SessionID                       string
	AgentID                         string // per-worker attribution for subagent usage
	Model                           string
	Category                        string
	InputTokens                     int
	OutputTokens                    int
	CachedTokens                    int // cache read tokens; subset of InputTokens
	CacheCreationTokens             int // cache write tokens; subset of InputTokens
	ReasoningTokens                 int
	CachedKnown                     bool
	CacheCreationKnown              bool
	ReasoningKnown                  bool
	Reported                        bool
	ProviderCostUSD                 *float64
	EstimatedNetKeepaliveSavingsUSD *float64
	PromptTokens                    int
	ToolTokens                      int
	HistoryTokens                   int
	ToolResultTokens                int
	OverheadTokens                  int
}

// Totals is one usage scope (session, today or lifetime).
type Totals struct {
	InputTokens                     int64
	OutputTokens                    int64
	CachedTokens                    int64
	CacheCreationTokens             int64
	UncachedTokens                  int64
	ReasoningTokens                 int64
	TotalTokens                     int64
	CachedUnknown                   int64
	CacheCreationUnknown            int64
	ReasoningUnknown                int64
	EstimatedCalls                  int64
	ReportedCalls                   int64
	Calls                           int64
	CostUSD                         float64
	CostKnown                       bool
	CostUnknownCalls                int64
	ReportedCostUSD                 float64
	ReportedCostCalls               int64
	JudgeCalls                      int64
	JudgeInputTokens                int64
	JudgeOutputTokens               int64
	JudgeCachedTokens               int64
	JudgeTokens                     int64
	JudgeCostUSD                    float64
	JudgeCostKnown                  bool
	JudgeCostUnknownCalls           int64
	KeepaliveCalls                  int64
	KeepaliveTokens                 int64
	KeepaliveCostUSD                float64
	EstimatedCacheSavingsUSD        float64
	EstimatedRebuildCostUSD         float64
	EstimatedPreserveCostUSD        float64
	EstimatedNetKeepaliveSavingsUSD float64
	CacheHitRate                    float64
	CacheDecisionConfidence         float64
	CacheEconomicsUnknownCalls      int64
	PromptTokens                    int64
	ToolTokens                      int64
	HistoryTokens                   int64
	ToolResultTokens                int64
	OverheadTokens                  int64
	RTKSavedTokens                  int64
	Models                          map[string]*Totals
	Subagents                       map[string]*Totals // per-subagent totals
	InternalCalls                   map[string]int64
	cacheConfidenceSum              float64
	cacheConfidenceSamples          int64
}

// Snapshot contains all analytics scopes required by /usage.
type Snapshot struct {
	Session  Totals
	Today    Totals
	Lifetime Totals
}

// Tracker owns in-memory usage plus the local append-only log.
type Tracker struct {
	mu       sync.Mutex
	store    *Store
	session  string
	events   []Event
	pricing  map[string]Pricing
	onRecord func(Event)
}

// NewTracker loads previous usage from store. A nil store keeps memory only.
func NewTracker(store *Store) (*Tracker, error) {
	tracker := &Tracker{store: store, pricing: map[string]Pricing{}}
	events, err := store.Load()
	if err != nil {
		return nil, err
	}
	tracker.events = events
	return tracker, nil
}

func (t *Tracker) SetOnRecord(callback func(Event)) {
	t.mu.Lock()
	t.onRecord = callback
	t.mu.Unlock()
}

func (t *Tracker) SetSession(id string) {
	t.mu.Lock()
	t.session = id
	t.mu.Unlock()
}

func (t *Tracker) Session() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.session
}

func (t *Tracker) SetPricing(pricing map[string]Pricing) {
	t.mu.Lock()
	t.replacePricingLocked(pricing)
	t.mu.Unlock()
}

// ReplacePricing installs an already-prepared pricing map under the tracker lock.
// It performs no I/O or allocation and leaves historical accounting untouched.
func (t *Tracker) ReplacePricing(pricing map[string]Pricing) {
	t.mu.Lock()
	t.replacePricingLocked(pricing)
	t.mu.Unlock()
}

func (t *Tracker) replacePricingLocked(pricing map[string]Pricing) {
	t.pricing = pricing
}

// RecordEvent imports a gateway-provided authoritative event without persistence.
func (t *Tracker) RecordEvent(event Event) {
	t.mu.Lock()
	t.events = append(t.events, event)
	t.mu.Unlock()
}

// RecordCall persists and aggregates one model call. Persistence failure does
// not discard the in-memory record.
func (t *Tracker) RecordCall(call Call) error {
	event := Event{
		Type:                         "call",
		At:                           time.Now().UTC(),
		SessionID:                    call.SessionID,
		AgentID:                      call.AgentID,
		Model:                        call.Model,
		Category:                     call.Category,
		InputTokens:                  call.InputTokens,
		OutputTokens:                 call.OutputTokens,
		CachedTokens:                 call.CachedTokens,
		CacheCreationTokens:          call.CacheCreationTokens,
		ReasoningTokens:              call.ReasoningTokens,
		CachedKnown:                  call.CachedKnown,
		CacheCreationKnown:           call.CacheCreationKnown,
		ReasoningKnown:               call.ReasoningKnown,
		Reported:                     call.Reported,
		ProviderCostUSD:              call.ProviderCostUSD,
		EstimatedKeepaliveSavingsUSD: call.EstimatedNetKeepaliveSavingsUSD,
		PromptTokens:                 call.PromptTokens,
		ToolTokens:                   call.ToolTokens,
		HistoryTokens:                call.HistoryTokens,
		ToolResultTokens:             call.ToolResultTokens,
		OverheadTokens:               call.OverheadTokens,
	}
	t.mu.Lock()
	if call.SessionID == "" {
		event.SessionID = t.session
	}
	event.CacheConfidence = 0
	if call.CachedKnown {
		event.CacheConfidence = 1
	}
	if price, ok := t.pricing[call.Model]; ok {
		if cost, known := estimateCost(price, call); known {
			event.CostUSD = &cost
			if event.ProviderCostUSD == nil {
				event.ProviderCostUSD = nil
			}
			if rebuild, ok := estimateRebuildCost(price, call); ok {
				event.PreserveCostUSD = &cost
				event.RebuildCostUSD = &rebuild
				savings := rebuild - cost
				event.CacheSavingsUSD = &savings
			}
		}
	}
	store := t.store
	if store != nil {
		if err := store.Append(event); err != nil {
			t.events = append(t.events, event)
			callback := t.onRecord
			t.mu.Unlock()
			if callback != nil {
				callback(event)
			}
			return err
		}
	}
	t.events = append(t.events, event)
	callback := t.onRecord
	t.mu.Unlock()
	if callback != nil {
		callback(event)
	}
	return nil
}

// RecordRTK implements agent.UsageSink for tool-level savings.
func (t *Tracker) RecordRTK(savings agent.RTKSavings) {
	_ = t.RecordRTKEvent("", savings.OriginalTokens, savings.CompressedTokens, savings.SavedTokens)
}

func (t *Tracker) RecordRTKEvent(session string, original, compressed, saved int) error {
	event := Event{
		Type:             "rtk",
		At:               time.Now().UTC(),
		SessionID:        session,
		OriginalTokens:   original,
		CompressedTokens: compressed,
		SavedTokens:      saved,
	}
	t.mu.Lock()
	if event.SessionID == "" {
		event.SessionID = t.session
	}
	t.events = append(t.events, event)
	store := t.store
	t.mu.Unlock()
	if store != nil {
		return store.Append(event)
	}
	return nil
}

func estimateCost(price Pricing, call Call) (float64, bool) {
	if !price.Known {
		return 0, false
	}
	input, cached, creation := normalizedUsageTokens(call.InputTokens, call.CachedTokens, call.CacheCreationTokens)
	cachedPrice := price.CachedPerMillion
	if !price.HasCachedPrice {
		if cached > 0 {
			return 0, false
		}
	}
	writePrice := price.CacheWritePerMillion
	if !price.HasCacheWritePrice {
		if creation > 0 {
			return 0, false
		}
	}
	uncached := input - cached - creation
	cost := float64(uncached)*price.InputPerMillion/1e6 +
		float64(cached)*cachedPrice/1e6 +
		float64(creation)*writePrice/1e6 +
		float64(call.OutputTokens)*price.OutputPerMillion/1e6
	return cost, true
}

func estimateRebuildCost(price Pricing, call Call) (float64, bool) {
	if !price.Known {
		return 0, false
	}
	cost := float64(call.InputTokens)*price.InputPerMillion/1e6 +
		float64(call.OutputTokens)*price.OutputPerMillion/1e6
	return cost, true
}

func normalizedUsageTokens(input, cached, creation int) (int, int, int) {
	if input < 0 {
		input = 0
	}
	if cached < 0 {
		cached = 0
	}
	if creation < 0 {
		creation = 0
	}
	if cached > input {
		cached = input
	}
	if cached+creation > input {
		creation = input - cached
	}
	return input, cached, creation
}

// Snapshot aggregates current-session, today's and lifetime statistics.
func (t *Tracker) Snapshot(now time.Time) Snapshot {
	t.mu.Lock()
	events := append([]Event(nil), t.events...)
	session := t.session
	t.mu.Unlock()
	var snapshot Snapshot
	for _, event := range events {
		snapshot.Lifetime.add(event)
		at := event.At.In(now.Location())
		if at.Year() == now.Year() && at.YearDay() == now.YearDay() {
			snapshot.Today.add(event)
		}
		if session != "" && event.SessionID == session {
			snapshot.Session.add(event)
		}
	}
	return snapshot
}

func (t *Totals) add(event Event) {
	if event.Type == "rtk" {
		t.RTKSavedTokens += int64(event.SavedTokens)
		return
	}
	if event.Type != "call" {
		return
	}
	t.addCall(event)
	if event.Model != "" {
		if t.Models == nil {
			t.Models = map[string]*Totals{}
		}
		model := t.Models[event.Model]
		if model == nil {
			model = &Totals{}
			t.Models[event.Model] = model
		}
		model.addCall(event)
	}
	if event.AgentID != "" {
		if t.Subagents == nil {
			t.Subagents = map[string]*Totals{}
		}
		agent := t.Subagents[event.AgentID]
		if agent == nil {
			agent = &Totals{}
			t.Subagents[event.AgentID] = agent
		}
		agent.addCall(event)
	}
}

func (t *Totals) addCall(event Event) {
	t.Calls++
	input, cached, creation := normalizedUsageTokens(event.InputTokens, event.CachedTokens, event.CacheCreationTokens)
	t.InputTokens += int64(input)
	t.OutputTokens += int64(event.OutputTokens)
	t.TotalTokens += int64(input + event.OutputTokens)
	t.CachedTokens += int64(cached)
	t.CacheCreationTokens += int64(creation)
	t.UncachedTokens += int64(input - cached - creation)
	t.ReasoningTokens += int64(event.ReasoningTokens)
	if !event.CachedKnown {
		t.CachedUnknown++
	}
	if !event.CacheCreationKnown {
		t.CacheCreationUnknown++
	}
	if !event.ReasoningKnown {
		t.ReasoningUnknown++
	}
	if event.Reported {
		t.ReportedCalls++
	} else {
		t.EstimatedCalls++
	}
	t.PromptTokens += int64(event.PromptTokens)
	t.ToolTokens += int64(event.ToolTokens)
	t.HistoryTokens += int64(event.HistoryTokens)
	t.ToolResultTokens += int64(event.ToolResultTokens)
	t.OverheadTokens += int64(event.OverheadTokens)
	if event.CostUSD == nil {
		t.CostUnknownCalls++
	} else {
		t.CostUSD += *event.CostUSD
	}
	t.CostKnown = t.CostUnknownCalls == 0
	if event.ProviderCostUSD != nil {
		t.ReportedCostUSD += *event.ProviderCostUSD
		t.ReportedCostCalls++
	}
	if event.CacheSavingsUSD != nil {
		t.EstimatedCacheSavingsUSD += *event.CacheSavingsUSD
	} else {
		t.CacheEconomicsUnknownCalls++
	}
	if event.RebuildCostUSD != nil {
		t.EstimatedRebuildCostUSD += *event.RebuildCostUSD
	}
	if event.PreserveCostUSD != nil {
		t.EstimatedPreserveCostUSD += *event.PreserveCostUSD
	}
	t.cacheConfidenceSamples++
	t.cacheConfidenceSum += event.CacheConfidence
	t.CacheDecisionConfidence = t.cacheConfidenceSum / float64(t.cacheConfidenceSamples)
	if t.InputTokens > 0 {
		t.CacheHitRate = float64(t.CachedTokens) / float64(t.InputTokens)
	}
	if event.Category == "goal-judge" {
		t.JudgeCalls++
		t.JudgeInputTokens += int64(input)
		t.JudgeOutputTokens += int64(event.OutputTokens)
		t.JudgeCachedTokens += int64(cached)
		t.JudgeTokens += int64(input + event.OutputTokens)
		if event.CostUSD == nil {
			t.JudgeCostUnknownCalls++
		} else {
			t.JudgeCostUSD += *event.CostUSD
		}
		t.JudgeCostKnown = t.JudgeCostUnknownCalls == 0 && t.JudgeCalls > 0
	}
	if event.Category == "cache-keepalive" {
		t.KeepaliveCalls++
		t.KeepaliveTokens += int64(input + event.OutputTokens)
		if event.CostUSD != nil {
			t.KeepaliveCostUSD += *event.CostUSD
		}
	}
	if event.EstimatedKeepaliveSavingsUSD != nil {
		t.EstimatedNetKeepaliveSavingsUSD += *event.EstimatedKeepaliveSavingsUSD
	}
	if event.Category != "" && event.Category != "main" {
		if t.InternalCalls == nil {
			t.InternalCalls = map[string]int64{}
		}
		t.InternalCalls[event.Category]++
	}
}
