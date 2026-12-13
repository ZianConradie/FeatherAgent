package usage

import (
	"sync"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
)

// Pricing is the configured per-million-token cost for a model. Known is false
// when the configuration does not provide enough information to estimate cost.
type Pricing struct {
	InputPerMillion  float64
	OutputPerMillion float64
	CachedPerMillion float64
	Known            bool
	HasCachedPrice   bool
}

// Call is one completed model request.
type Call struct {
	SessionID        string
	AgentID          string // per-worker attribution for subagent usage
	Model            string
	Category         string
	InputTokens      int
	OutputTokens     int
	CachedTokens     int
	ReasoningTokens  int
	CachedKnown      bool
	ReasoningKnown   bool
	Reported         bool
	PromptTokens     int
	ToolTokens       int
	HistoryTokens    int
	ToolResultTokens int
	OverheadTokens   int
}

// Totals is one usage scope (session, today or lifetime).
type Totals struct {
	InputTokens      int64
	OutputTokens     int64
	CachedTokens     int64
	ReasoningTokens  int64
	TotalTokens      int64
	CachedUnknown    int64
	ReasoningUnknown int64
	EstimatedCalls   int64
	ReportedCalls    int64
	Calls            int64
	CostUSD          float64
	CostKnown        bool
	CostUnknownCalls int64
	PromptTokens     int64
	ToolTokens       int64
	HistoryTokens    int64
	ToolResultTokens int64
	OverheadTokens   int64
	RTKSavedTokens   int64
	Models           map[string]*Totals
	Subagents        map[string]*Totals // per-subagent totals
	InternalCalls    map[string]int64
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
		Type:             "call",
		At:               time.Now().UTC(),
		SessionID:        call.SessionID,
		AgentID:          call.AgentID,
		Model:            call.Model,
		Category:         call.Category,
		InputTokens:      call.InputTokens,
		OutputTokens:     call.OutputTokens,
		CachedTokens:     call.CachedTokens,
		ReasoningTokens:  call.ReasoningTokens,
		CachedKnown:      call.CachedKnown,
		ReasoningKnown:   call.ReasoningKnown,
		Reported:         call.Reported,
		PromptTokens:     call.PromptTokens,
		ToolTokens:       call.ToolTokens,
		HistoryTokens:    call.HistoryTokens,
		ToolResultTokens: call.ToolResultTokens,
		OverheadTokens:   call.OverheadTokens,
	}
	t.mu.Lock()
	if call.SessionID == "" {
		event.SessionID = t.session
	}
	if price, ok := t.pricing[call.Model]; ok {
		if cost, known := estimateCost(price, call); known {
			event.CostUSD = &cost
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
	cached := call.CachedTokens
	if cached > call.InputTokens {
		cached = call.InputTokens
	}
	cachedPrice := price.CachedPerMillion
	if !price.HasCachedPrice {
		if cached > 0 {
			return 0, false
		}
		cachedPrice = price.InputPerMillion
	}
	uncached := call.InputTokens - cached
	cost := float64(uncached)*price.InputPerMillion/1e6 +
		float64(cached)*cachedPrice/1e6 +
		float64(call.OutputTokens)*price.OutputPerMillion/1e6
	return cost, true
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
	t.InputTokens += int64(event.InputTokens)
	t.OutputTokens += int64(event.OutputTokens)
	t.TotalTokens += int64(event.InputTokens + event.OutputTokens)
	t.CachedTokens += int64(event.CachedTokens)
	t.ReasoningTokens += int64(event.ReasoningTokens)
	if !event.CachedKnown {
		t.CachedUnknown++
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
	if event.Category != "" && event.Category != "main" {
		if t.InternalCalls == nil {
			t.InternalCalls = map[string]int64{}
		}
		t.InternalCalls[event.Category]++
	}
}
