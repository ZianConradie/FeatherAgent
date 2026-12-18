package usage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/tokens"
)

type reportProvider struct {
	steps [][]agent.StreamEvent
	calls int
}

func (p *reportProvider) Stream(context.Context, agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	idx := p.calls
	p.calls++
	out := make(chan agent.StreamEvent, len(p.steps[idx]))
	for _, event := range p.steps[idx] {
		out <- event
	}
	close(out)
	errs := make(chan error)
	close(errs)
	return out, errs
}

func drain(t *testing.T, provider *Provider, request agent.Request) []agent.StreamEvent {
	t.Helper()
	stream, errs := provider.Stream(context.Background(), request)
	var events []agent.StreamEvent
	for stream != nil || errs != nil {
		select {
		case event, ok := <-stream:
			if !ok {
				stream = nil
				continue
			}
			events = append(events, event)
		case err, ok := <-errs:
			if !ok {
				errs = nil
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	return events
}

func request() agent.Request {
	return agent.Request{Model: "m", Messages: []agent.Message{{Role: "user", Content: "hello world"}}}
}

func TestProviderUsesReportedUsageWithoutDoubleCounting(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "events.jsonl"))
	tracker, err := NewTracker(store)
	if err != nil {
		t.Fatal(err)
	}
	tracker.SetSession("s1")
	tracker.SetPricing(map[string]Pricing{"m": {InputPerMillion: 1, OutputPerMillion: 2, CachedPerMillion: 0.5, Known: true, HasCachedPrice: true}})
	inner := &reportProvider{steps: [][]agent.StreamEvent{{
		{TextDelta: "ok"},
		{Usage: &agent.Usage{InputTokens: 100, OutputTokens: 50, CachedTokens: 40, ReasoningTokens: 10, CachedKnown: true, ReasoningKnown: true}},
		{Finish: true},
	}}}
	events := drain(t, &Provider{Inner: inner, Tracker: tracker, Counter: tokens.New(), Category: "main"}, request())
	if len(events) != 3 || events[1].Usage == nil || !events[1].Usage.Reported || !events[2].Finish {
		t.Fatalf("events = %+v", events)
	}
	snapshot := tracker.Snapshot(time.Now())
	session := snapshot.Session
	if session.TotalTokens != 150 || session.CachedTokens != 40 || session.ReasoningTokens != 10 {
		t.Fatalf("reported totals = %+v", session)
	}
	if session.ReportedCalls != 1 || session.EstimatedCalls != 0 {
		t.Fatalf("usage source = %+v", session)
	}
	wantCost := 60.0/1e6 + 40.0*0.5/1e6 + 50.0*2/1e6
	if !session.CostKnown || session.CostUSD != wantCost {
		t.Fatalf("cost = %v known=%v, want %v", session.CostUSD, session.CostKnown, wantCost)
	}
}

type failingUsageProvider struct {
	usage *agent.Usage
	err   error
}

func (p *failingUsageProvider) Stream(context.Context, agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out := make(chan agent.StreamEvent, 1)
	if p.usage != nil {
		out <- agent.StreamEvent{Usage: p.usage}
	}
	close(out)
	errs := make(chan error, 1)
	errs <- p.err
	close(errs)
	return out, errs
}

type cancellingUsageProvider struct {
	started chan struct{}
}

func (p *cancellingUsageProvider) Stream(ctx context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out := make(chan agent.StreamEvent, 1)
	errs := make(chan error, 1)
	go func() {
		defer close(out)
		defer close(errs)
		out <- agent.StreamEvent{Usage: &agent.Usage{InputTokens: 42, OutputTokens: 7}}
		close(p.started)
		<-ctx.Done()
		errs <- ctx.Err()
	}()
	return out, errs
}

func TestProviderSurfacesUsagePersistenceFailure(t *testing.T) {
	tracker, err := NewTracker(nil)
	if err != nil {
		t.Fatal(err)
	}
	tracker.SetSession("s")
	blocker := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocker, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	tracker.store = NewStore(filepath.Join(blocker, "events.jsonl"))
	inner := &reportProvider{steps: [][]agent.StreamEvent{{{Usage: &agent.Usage{InputTokens: 80, OutputTokens: 20}}, {Finish: true}}}}
	stream, errs := (&Provider{Inner: inner, Tracker: tracker, Category: "goal-judge"}).Stream(context.Background(), request())
	for stream != nil {
		if _, ok := <-stream; !ok {
			stream = nil
		}
	}
	var gotErr error
	for err := range errs {
		gotErr = err
	}
	if gotErr == nil {
		t.Fatal("usage persistence failure was not surfaced")
	}
	if got := tracker.Snapshot(time.Now()).Session; got.JudgeCalls != 1 || got.JudgeTokens != 100 {
		t.Fatalf("in-memory usage lost after persistence failure: %+v", got)
	}
}

func TestProviderFlushesAvailableUsageOnErrorWithoutDoubleCounting(t *testing.T) {
	tracker, err := NewTracker(nil)
	if err != nil {
		t.Fatal(err)
	}
	tracker.SetSession("s")
	inner := &failingUsageProvider{
		usage: &agent.Usage{InputTokens: 80, OutputTokens: 20},
		err:   context.DeadlineExceeded,
	}
	provider := &Provider{Inner: inner, Tracker: tracker, Counter: tokens.New(), Category: "goal-judge"}
	stream, errs := provider.Stream(context.Background(), request())
	var sawErr error
	for stream != nil || errs != nil {
		select {
		case _, ok := <-stream:
			if !ok {
				stream = nil
			}
		case err, ok := <-errs:
			if !ok {
				errs = nil
				continue
			}
			sawErr = err
		}
	}
	if sawErr == nil {
		t.Fatal("expected provider error")
	}
	session := tracker.Snapshot(time.Now()).Session
	if session.Calls != 1 || session.ReportedCalls != 1 || session.EstimatedCalls != 0 {
		t.Fatalf("reported failed call totals = %+v", session)
	}
	if session.JudgeCalls != 1 || session.JudgeTokens != 100 || session.TotalTokens != 100 {
		t.Fatalf("judge failed call totals = %+v", session)
	}
}

func TestProviderJoinsPersistenceFailureWithCancellation(t *testing.T) {
	tracker, err := NewTracker(nil)
	if err != nil {
		t.Fatal(err)
	}
	tracker.SetSession("s")
	blocker := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocker, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	tracker.store = NewStore(filepath.Join(blocker, "events.jsonl"))
	inner := &cancellingUsageProvider{started: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	stream, errs := (&Provider{Inner: inner, Tracker: tracker, Category: "goal-judge"}).Stream(ctx, request())
	<-inner.started
	if _, ok := <-stream; !ok {
		t.Fatal("usage event was not forwarded")
	}
	cancel()
	var gotErr error
	for err := range errs {
		gotErr = err
	}
	if !errors.Is(gotErr, context.Canceled) || gotErr == nil {
		t.Fatalf("joined error = %v, want cancellation and persistence failure", gotErr)
	}
}

func TestProviderFlushesAvailableUsageOnCancellationAndDoesNotFabricate(t *testing.T) {
	tracker, err := NewTracker(nil)
	if err != nil {
		t.Fatal(err)
	}
	tracker.SetSession("s")
	provider := &Provider{Inner: &cancellingUsageProvider{started: make(chan struct{})}, Tracker: tracker, Counter: tokens.New(), Category: "goal-judge"}
	ctx, cancel := context.WithCancel(context.Background())
	stream, errs := provider.Stream(ctx, request())
	select {
	case event := <-stream:
		if event.Usage == nil || event.Usage.InputTokens != 42 || event.Usage.OutputTokens != 7 {
			t.Fatalf("usage event = %+v", event)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("usage event was not forwarded")
	}
	cancel()
	for stream != nil || errs != nil {
		select {
		case _, ok := <-stream:
			if !ok {
				stream = nil
			}
		case _, ok := <-errs:
			if !ok {
				errs = nil
			}
		}
	}
	session := tracker.Snapshot(time.Now()).Session
	if session.JudgeCalls != 1 || session.JudgeTokens != 49 || session.ReportedCalls != 1 || session.EstimatedCalls != 0 {
		t.Fatalf("cancelled usage totals = %+v", session)
	}

	// Error/cancellation without provider usage must not invent a call.
	tracker2, err := NewTracker(nil)
	if err != nil {
		t.Fatal(err)
	}
	tracker2.SetSession("s")
	inner := &failingUsageProvider{err: context.Canceled}
	provider2 := &Provider{Inner: inner, Tracker: tracker2, Counter: tokens.New(), Category: "goal-judge"}
	stream2, errs2 := provider2.Stream(context.Background(), request())
	for stream2 != nil || errs2 != nil {
		select {
		case _, ok := <-stream2:
			if !ok {
				stream2 = nil
			}
		case _, ok := <-errs2:
			if !ok {
				errs2 = nil
			}
		}
	}
	if got := tracker2.Snapshot(time.Now()).Session; got.Calls != 0 || got.JudgeCalls != 0 || got.TotalTokens != 0 {
		t.Fatalf("failure without usage fabricated accounting: %+v", got)
	}
}

func TestProviderEstimatesOnlyWhenUsageIsAbsent(t *testing.T) {
	tracker, err := NewTracker(nil)
	if err != nil {
		t.Fatal(err)
	}
	tracker.SetSession("s")
	inner := &reportProvider{steps: [][]agent.StreamEvent{{{TextDelta: "answer"}, {Finish: true}}}}
	events := drain(t, &Provider{Inner: inner, Tracker: tracker, Counter: tokens.New(), Category: "main"}, request())
	if events[1].Usage == nil || events[1].Usage.Reported || events[1].Usage.InputTokens == 0 || events[1].Usage.OutputTokens == 0 {
		t.Fatalf("estimated event = %+v", events[1])
	}
	session := tracker.Snapshot(time.Now()).Session
	if session.EstimatedCalls != 1 || session.ReportedCalls != 0 || session.InputTokens == 0 {
		t.Fatalf("estimated totals = %+v", session)
	}
	if session.CachedUnknown != 1 || session.ReasoningUnknown != 1 || session.CostKnown {
		t.Fatalf("unknown fields were not preserved: %+v", session)
	}
}

func TestTrackerPersistsAndSeparatesSessionsAndCategories(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage", "events.jsonl")
	store := NewStore(path)
	tracker, err := NewTracker(store)
	if err != nil {
		t.Fatal(err)
	}
	tracker.SetPricing(map[string]Pricing{"m": {InputPerMillion: 1, OutputPerMillion: 1, Known: true}})
	tracker.SetSession("a")
	if err := tracker.RecordCall(Call{Model: "m", AgentID: "future-subagent", Category: "main", InputTokens: 10, OutputTokens: 5, Reported: true}); err != nil {
		t.Fatal(err)
	}
	if err := tracker.RecordCall(Call{Model: "m", Category: "compaction", InputTokens: 20, OutputTokens: 10, Reported: true}); err != nil {
		t.Fatal(err)
	}
	tracker.SetSession("b")
	if err := tracker.RecordCall(Call{Model: "m", Category: "main", InputTokens: 7, OutputTokens: 3, Reported: true}); err != nil {
		t.Fatal(err)
	}
	if err := tracker.RecordRTKEvent("b", 100, 25, 75); err != nil {
		t.Fatal(err)
	}
	snapshot := tracker.Snapshot(time.Now())
	if snapshot.Session.TotalTokens != 10 || snapshot.Lifetime.TotalTokens != 55 {
		t.Fatalf("session/lifetime = %+v / %+v", snapshot.Session, snapshot.Lifetime)
	}
	if snapshot.Lifetime.InternalCalls["compaction"] != 1 {
		t.Fatalf("internal calls = %+v", snapshot.Lifetime.InternalCalls)
	}
	if snapshot.Lifetime.Subagents["future-subagent"] == nil || snapshot.Lifetime.Subagents["future-subagent"].Calls != 1 {
		t.Fatalf("subagent usage placeholder = %+v", snapshot.Lifetime.Subagents)
	}
	if snapshot.Session.RTKSavedTokens != 75 {
		t.Fatalf("rtk savings = %d", snapshot.Session.RTKSavedTokens)
	}

	reloaded, err := NewTracker(store)
	if err != nil {
		t.Fatal(err)
	}
	lifetime := reloaded.Snapshot(time.Now()).Lifetime
	if lifetime.TotalTokens != 55 || lifetime.RTKSavedTokens != 75 || lifetime.Models["m"].Calls != 3 || lifetime.Subagents["future-subagent"] == nil {
		t.Fatalf("reloaded lifetime = %+v model=%+v subagents=%+v", lifetime, lifetime.Models["m"], lifetime.Subagents)
	}
}

func TestBudgetApprovesOncePerTurnAndSupportsCancellation(t *testing.T) {
	tracker, err := NewTracker(nil)
	if err != nil {
		t.Fatal(err)
	}
	tracker.SetSession("s")
	tracker.SetPricing(map[string]Pricing{"m": {InputPerMillion: 1, OutputPerMillion: 1, Known: true}})
	if err := tracker.RecordCall(Call{Model: "m", InputTokens: 150, OutputTokens: 0, Reported: true}); err != nil {
		t.Fatal(err)
	}
	approvals := 0
	budget := &Budget{Tracker: tracker, MaxTokens: 100}
	budget.Approve = func(_ context.Context, info agent.BudgetInfo) (bool, error) {
		approvals++
		if info.TotalTokens != 150 || info.MaxTokens != 100 {
			t.Fatalf("budget info = %+v", info)
		}
		return true, nil
	}
	if err := budget.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := budget.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if approvals != 1 {
		t.Fatalf("approvals = %d", approvals)
	}
	budget.BeginTurn()
	if err := budget.Check(context.Background()); err != nil || approvals != 2 {
		t.Fatalf("new turn err=%v approvals=%d", err, approvals)
	}

	denied := &Budget{Tracker: tracker, MaxTokens: 100, Approve: func(context.Context, agent.BudgetInfo) (bool, error) { return false, nil }}
	if err := denied.Check(context.Background()); err == nil {
		t.Fatal("denied budget did not fail")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelled := &Budget{Tracker: tracker, MaxTokens: 100, Approve: func(ctx context.Context, _ agent.BudgetInfo) (bool, error) { return false, ctx.Err() }}
	if err := cancelled.Check(ctx); err == nil {
		t.Fatal("cancelled approval did not fail")
	}
}

func TestBudgetTreatsUnknownCostAsApprovalNotZero(t *testing.T) {
	tracker, err := NewTracker(nil)
	if err != nil {
		t.Fatal(err)
	}
	tracker.SetSession("s")
	if err := tracker.RecordCall(Call{Model: "unknown", InputTokens: 10, OutputTokens: 5, Reported: true}); err != nil {
		t.Fatal(err)
	}
	asked := false
	budget := &Budget{Tracker: tracker, MaxCostUSD: 1, Approve: func(_ context.Context, info agent.BudgetInfo) (bool, error) {
		asked = true
		if info.CostKnown {
			t.Fatal("unknown cost was reported as known")
		}
		return false, nil
	}}
	if err := budget.Check(context.Background()); err == nil || !asked {
		t.Fatalf("unknown cost was treated as zero: err=%v asked=%v", err, asked)
	}
}

func TestConcurrentBtwAccountingPersistsExactlyOnceAndAggregates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.jsonl")
	tr, err := NewTracker(NewStore(path))
	if err != nil {
		t.Fatal(err)
	}
	tr.SetSession("s")
	tr.SetPricing(map[string]Pricing{"m": {InputPerMillion: 1, OutputPerMillion: 2, CachedPerMillion: .5, Known: true, HasCachedPrice: true}})
	const n = 20
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = drain(t, &Provider{Inner: &reportProvider{steps: [][]agent.StreamEvent{{{Usage: &agent.Usage{InputTokens: 10, OutputTokens: 5, CachedTokens: 4, ReasoningTokens: 2, CachedKnown: true, ReasoningKnown: true}}, {Finish: true}}}}, Tracker: tr, Category: "btw"}, request())
		}()
	}
	wg.Wait()
	snap := tr.Snapshot(time.Now()).Session
	if snap.Calls != n || snap.InputTokens != n*10 || snap.OutputTokens != n*5 || snap.CachedTokens != n*4 || snap.ReasoningTokens != n*2 {
		t.Fatalf("aggregate=%+v", snap)
	}
	want := float64(n) * (6 + 4*.5 + 5*2) / 1e6
	if !snap.CostKnown || snap.CostUSD != want {
		t.Fatalf("cost=%v known=%v want=%v", snap.CostUSD, snap.CostKnown, want)
	}
	loaded, err := NewTracker(NewStore(path))
	if err != nil {
		t.Fatal(err)
	}
	loaded.SetSession("s")
	if got := loaded.Snapshot(time.Now()).Session; got.Calls != n {
		t.Fatalf("reload=%+v", got)
	}
}
