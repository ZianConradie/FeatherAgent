package agent

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

type sequenceProvider struct {
	mu       sync.Mutex
	requests []Request
	steps    [][]StreamEvent
	errs     []error
}

func (p *sequenceProvider) Stream(_ context.Context, request Request) (<-chan StreamEvent, <-chan error) {
	p.mu.Lock()
	p.requests = append(p.requests, request)
	idx := len(p.requests) - 1
	p.mu.Unlock()
	var events []StreamEvent
	if idx < len(p.steps) {
		events = p.steps[idx]
	}
	out := make(chan StreamEvent, len(events)+1)
	errs := make(chan error, 1)
	if idx < len(p.errs) && p.errs[idx] != nil {
		close(out)
		errs <- p.errs[idx]
		close(errs)
		return out, errs
	}
	for _, event := range events {
		out <- event
	}
	close(out)
	close(errs)
	return out, errs
}

func (p *sequenceProvider) requestCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.requests)
}

type fakeCounter struct{}

func (fakeCounter) CountRequest(string, []Message, []ToolSpec) int { return 1000 }

type fakeCompactor struct {
	requests []CompactionRequest
	result   CompactionResult
	err      error
}

func (c *fakeCompactor) Compact(_ context.Context, request CompactionRequest) (CompactionResult, error) {
	c.requests = append(c.requests, request)
	return c.result, c.err
}

type fakeBudget struct {
	begins int
	checks int
	err    error
}

func (b *fakeBudget) BeginTurn() { b.begins++ }
func (b *fakeBudget) Check(context.Context) error {
	b.checks++
	return b.err
}

func collect(t *testing.T, runtime *Runtime, input string) ([]Event, Result) {
	t.Helper()
	events, results := runtime.Run(context.Background(), input)
	var got []Event
	for event := range events {
		got = append(got, event)
	}
	return got, <-results
}

func TestReasoningFinalizedBeforeTextToolCallsAndInterruption(t *testing.T) {
	order := []string{}
	call := &ToolCall{ID: "call-1", Name: "echo", Arguments: json.RawMessage(`{}`)}
	provider := &sequenceProvider{steps: [][]StreamEvent{
		{{ReasoningDelta: "first thought"}, {TextDelta: "answer"}, {ReasoningDelta: "second thought"}, {ToolCall: call}, {Finish: true}},
		{{TextDelta: "done"}, {Finish: true}},
	}}
	registry, err := NewRegistry(testTool{"echo", &order})
	if err != nil {
		t.Fatal(err)
	}
	runtime := Runtime{Provider: provider, Registry: registry}
	events, result := collect(t, &runtime, "go")
	if result.Err != nil || result.Text != "done" {
		t.Fatalf("result = %+v", result)
	}
	var got []string
	for _, event := range events {
		switch event.Type {
		case EventReasoningDelta:
			got = append(got, "reasoning:"+event.Text)
		case EventReasoningBlockDone:
			got = append(got, "block")
		case EventTextDelta:
			got = append(got, "text:"+event.Text)
		case EventToolCalls:
			got = append(got, "tools")
		}
	}
	want := []string{"reasoning:first thought", "block", "text:answer", "reasoning:second thought", "block", "tools", "text:done"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("event order = %v, want %v", got, want)
	}
}

func TestReasoningFinalizedOnInterruptedStream(t *testing.T) {
	provider := &sequenceProvider{steps: [][]StreamEvent{{{ReasoningDelta: "partial thought"}}, nil, nil, nil}, errs: []error{nil, errors.New("permanent test failure"), errors.New("permanent test failure"), errors.New("permanent test failure")}}
	runtime := Runtime{Provider: provider, Registry: &Registry{tools: map[string]Tool{}}}
	events, result := collect(t, &runtime, "go")
	if result.Err == nil {
		t.Fatal("expected interrupted-stream error")
	}
	reasoning := -1
	block := -1
	for i, event := range events {
		switch event.Type {
		case EventReasoningDelta:
			reasoning = i
		case EventReasoningBlockDone:
			block = i
		}
	}
	if reasoning < 0 || block < 0 || block < reasoning {
		t.Fatalf("interrupted reasoning was not finalized: %+v", events)
	}
}

func TestReactiveCompactionHappensBeforeProviderCall(t *testing.T) {
	compacted := []Message{{Role: "system", Content: "summary"}, {Role: "user", Content: "compacted question"}}
	compactor := &fakeCompactor{result: CompactionResult{Summary: "summary", Context: compacted, Removed: 4}}
	provider := &sequenceProvider{steps: [][]StreamEvent{{{TextDelta: "answer"}, {Finish: true}}}}
	runtime := Runtime{
		Provider:      provider,
		Registry:      &Registry{tools: map[string]Tool{}},
		SystemPrompt:  "system",
		Tokens:        fakeCounter{},
		ContextWindow: 100,
		CompactAt:     0.8,
		Compactor:     compactor,
	}
	events, result := collect(t, &runtime, "new question")
	if result.Err != nil || result.Text != "answer" {
		t.Fatalf("result = %+v", result)
	}
	if len(compactor.requests) != 1 || compactor.requests[0].SystemPrompt != "system" {
		t.Fatalf("compactor requests = %+v", compactor.requests)
	}
	provider.mu.Lock()
	request := provider.requests[0]
	provider.mu.Unlock()
	if !reflect.DeepEqual(request.Messages, compacted) {
		t.Fatalf("provider did not receive compacted context: %+v", request.Messages)
	}
	var sawCompacted bool
	for _, event := range events {
		if event.Type == EventContextCompacted {
			sawCompacted = true
			if !reflect.DeepEqual(event.Messages, compacted) {
				t.Fatalf("compaction event context = %+v", event.Messages)
			}
		}
	}
	if !sawCompacted {
		t.Fatal("compaction event was not emitted")
	}
}

func TestInterruptedTextStreamRetriesWithoutDuplicateOutput(t *testing.T) {
	provider := &sequenceProvider{steps: [][]StreamEvent{{{TextDelta: "partial"}}, {{TextDelta: "complete answer"}, {Finish: true}}}}
	runtime := &Runtime{Provider: provider, RetryBase: time.Nanosecond}
	events, result := collect(t, runtime, "retry text")
	if result.Err != nil || result.Text != "complete answer" || provider.requestCount() != 2 {
		t.Fatalf("result=%+v attempts=%d", result, provider.requestCount())
	}
	var sawPartial, sawReset, sawComplete bool
	for _, event := range events {
		if event.Type == EventTextDelta && event.Text == "partial" {
			sawPartial = true
		}
		if event.Type == EventResponseReset {
			sawReset = true
		}
		if event.Type == EventTextDelta && event.Text == "complete answer" {
			sawComplete = true
		}
	}
	if !sawPartial || !sawReset || !sawComplete {
		t.Fatalf("live/recovery events missing: %+v", events)
	}
}

func TestCancellationDuringRetryStopsImmediately(t *testing.T) {
	provider := &sequenceProvider{steps: [][]StreamEvent{{{TextDelta: "partial"}}}}
	runtime := &Runtime{Provider: provider, RetryBase: time.Hour}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, results := runtime.Run(ctx, "cancel recovery")
	for event := range events {
		if event.Type == EventRetry {
			cancel()
		}
	}
	result := <-results
	if !errors.Is(result.Err, context.Canceled) {
		t.Fatalf("result = %+v", result)
	}
	if provider.requestCount() != 1 {
		t.Fatalf("provider attempts = %d", provider.requestCount())
	}
}

func TestInterruptedToolCallStreamNeverExecutesPartialCall(t *testing.T) {
	order := []string{}
	tool := testTool{name: "work", order: &order}
	registry := &Registry{tools: map[string]Tool{"work": tool}}
	call := ToolCall{ID: "once", Name: "work", Arguments: json.RawMessage(`{}`)}
	provider := &sequenceProvider{steps: [][]StreamEvent{
		{{ToolCall: &call}},
		{{ToolCall: &call}, {Finish: true}},
		{{TextDelta: "done"}, {Finish: true}},
	}}
	runtime := &Runtime{Provider: provider, Registry: registry, RetryBase: time.Nanosecond}
	_, result := collect(t, runtime, "retry tool")
	if result.Err != nil || len(order) != 1 {
		t.Fatalf("result=%+v executed=%d", result, len(order))
	}
}

func TestRetryTransientFailuresAndRespectGuidance(t *testing.T) {
	transient := &RetryableError{Err: errors.New("HTTP 503"), RetryAfter: 30 * time.Millisecond}
	provider := &sequenceProvider{
		errs:  []error{transient, transient, transient, nil},
		steps: [][]StreamEvent{nil, nil, nil, {{TextDelta: "recovered"}, {Finish: true}}},
	}
	runtime := &Runtime{Provider: provider, RetryBase: time.Millisecond}
	start := time.Now()
	events, result := collect(t, runtime, "retry")
	if result.Err != nil || result.Text != "recovered" {
		t.Fatalf("result = %+v", result)
	}
	if provider.requestCount() != 4 {
		t.Fatalf("provider attempts = %d", provider.requestCount())
	}
	if elapsed := time.Since(start); elapsed < 80*time.Millisecond {
		t.Fatalf("retry guidance was ignored; elapsed = %s", elapsed)
	}
	retries := 0
	for _, event := range events {
		if event.Type == EventRetry {
			retries++
		}
	}
	if retries != 3 {
		t.Fatalf("retry events = %d", retries)
	}

	cancelled := &Runtime{Provider: &sequenceProvider{errs: []error{&RetryableError{Err: errors.New("HTTP 503"), RetryAfter: time.Hour}}}, RetryBase: time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	eventsOut, results := cancelled.Run(ctx, "cancel retry")
	for event := range eventsOut {
		if event.Type == EventRetry {
			cancel()
		}
	}
	if result := <-results; !errors.Is(result.Err, context.Canceled) {
		t.Fatalf("cancelled retry = %+v", result)
	}
}

func TestContextOverflowRecoversOnceThroughCompaction(t *testing.T) {
	compacted := []Message{{Role: "system", Content: "summary"}, {Role: "user", Content: "kept"}}
	compactor := &fakeCompactor{result: CompactionResult{Summary: "summary", Context: compacted, Removed: 3}}
	provider := &sequenceProvider{
		errs:  []error{errors.New("maximum context length exceeded"), nil},
		steps: [][]StreamEvent{nil, {{TextDelta: "recovered"}, {Finish: true}}},
	}
	runtime := &Runtime{Provider: provider, Compactor: compactor}
	events, result := collect(t, runtime, "question")
	if result.Err != nil || result.Text != "recovered" {
		t.Fatalf("result = %+v", result)
	}
	if len(compactor.requests) != 1 || provider.requestCount() != 2 {
		t.Fatalf("compactions=%d attempts=%d", len(compactor.requests), provider.requestCount())
	}
	provider.mu.Lock()
	second := provider.requests[1]
	provider.mu.Unlock()
	if !reflect.DeepEqual(second.Messages, compacted) {
		t.Fatalf("recovery context = %+v", second.Messages)
	}
	var recovered bool
	for _, event := range events {
		recovered = recovered || event.Type == EventRecovery
	}
	if !recovered {
		t.Fatal("recovery was not visible")
	}
}

func TestFailedCompactionPreservesContextAndStopsOverflowRetry(t *testing.T) {
	compactor := &fakeCompactor{err: errors.New("compaction down")}
	provider := &sequenceProvider{errs: []error{errors.New("context_length_exceeded")}}
	runtime := &Runtime{Provider: provider, Compactor: compactor}
	_, result := collect(t, runtime, "question")
	if result.Err == nil || !strings.Contains(result.Err.Error(), "context_length_exceeded") {
		t.Fatalf("result = %+v", result)
	}
	if provider.requestCount() != 1 {
		t.Fatalf("overflow retry was not bounded: %d", provider.requestCount())
	}
}

func TestRepeatedIdenticalToolCallsStopBeforeFourthExecution(t *testing.T) {
	order := []string{}
	call := func() *ToolCall {
		return &ToolCall{ID: "same", Name: "again", Arguments: json.RawMessage(`{"x":1}`)}
	}
	provider := &sequenceProvider{steps: [][]StreamEvent{
		{{ToolCall: call()}, {Finish: true}},
		{{ToolCall: call()}, {Finish: true}},
		{{ToolCall: call()}, {Finish: true}},
		{{ToolCall: call()}, {Finish: true}},
		{{ToolCall: call()}, {Finish: true}},
		{{ToolCall: call()}, {Finish: true}},
		{{ToolCall: call()}, {Finish: true}},
	}}
	registry, err := NewRegistry(testTool{"again", &order})
	if err != nil {
		t.Fatal(err)
	}
	runtime := &Runtime{Provider: provider, Registry: registry}
	events, result := collect(t, runtime, "loop")
	if result.Err == nil || !strings.Contains(result.Err.Error(), "repeated tool-call recovery limit") {
		t.Fatalf("result = %+v", result)
	}
	if !reflect.DeepEqual(order, []string{"again", "again", "again"}) {
		t.Fatalf("tool executions = %v", order)
	}
	var detected bool
	for _, event := range events {
		detected = detected || (event.Type == EventRecovery && strings.Contains(event.Text, "repeated"))
	}
	if !detected {
		t.Fatal("repeated-call detection was not visible")
	}
}

func TestRepeatedCallRecoveryAllowsAlternativeTool(t *testing.T) {
	order := []string{}
	repeated := func(id string) *ToolCall {
		return &ToolCall{ID: id, Name: "again", Arguments: json.RawMessage(`{"x":1}`)}
	}
	alt := &ToolCall{ID: "alt", Name: "different", Arguments: json.RawMessage(`{}`)}
	provider := &sequenceProvider{steps: [][]StreamEvent{
		{{ToolCall: repeated("1")}, {Finish: true}}, {{ToolCall: repeated("2")}, {Finish: true}},
		{{ToolCall: repeated("3")}, {Finish: true}}, {{ToolCall: repeated("4")}, {Finish: true}},
		{{ToolCall: alt}, {Finish: true}}, {{TextDelta: "recovered"}, {Finish: true}},
	}}
	registry, err := NewRegistry(testTool{"again", &order}, testTool{"different", &order})
	if err != nil {
		t.Fatal(err)
	}
	events, result := collect(t, &Runtime{Provider: provider, Registry: registry}, "recover")
	if result.Err != nil || result.Text != "recovered" {
		t.Fatalf("result=%+v", result)
	}
	if !reflect.DeepEqual(order, []string{"again", "again", "again", "different"}) {
		t.Fatalf("executions=%v", order)
	}
	var rejected bool
	for _, event := range events {
		if event.Type == EventToolFailed && event.ToolName == "again" && strings.Contains(event.Err.Error(), "different approach") {
			rejected = true
		}
	}
	if !rejected {
		t.Fatal("repeated call was not returned as a useful tool error")
	}
}

func TestStablePromptPrefixAcrossRounds(t *testing.T) {
	order := []string{}
	call := &ToolCall{ID: "c1", Name: "step", Arguments: json.RawMessage(`{}`)}
	provider := &sequenceProvider{steps: [][]StreamEvent{
		{{TextDelta: "running"}, {ToolCall: call}, {Finish: true}},
		{{TextDelta: "done"}, {Finish: true}},
	}}
	registry, err := NewRegistry(testTool{"step", &order})
	if err != nil {
		t.Fatal(err)
	}
	runtime := &Runtime{Provider: provider, Registry: registry, SystemPrompt: "stable system", History: []Message{{Role: "user", Content: "earlier"}, {Role: "assistant", Content: "earlier answer"}}}
	if _, result := collect(t, runtime, "now"); result.Err != nil {
		t.Fatal(result.Err)
	}
	provider.mu.Lock()
	defer provider.mu.Unlock()
	first, second := provider.requests[0].Messages, provider.requests[1].Messages
	if len(first) < 4 || first[0].Content != "stable system" {
		t.Fatalf("first request = %+v", first)
	}
	if !reflect.DeepEqual(first, second[:len(first)]) {
		t.Fatalf("prompt prefix was rewritten:\nfirst=%+v\nsecond=%+v", first, second)
	}
}

func TestRegistrySpecsHaveStableOrder(t *testing.T) {
	order := []string{}
	registry, err := NewRegistry(testTool{"zeta", &order}, testTool{"alpha", &order}, testTool{"middle", &order})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		specs := registry.Specs()
		if specs[0].Name != "alpha" || specs[1].Name != "middle" || specs[2].Name != "zeta" {
			t.Fatalf("unstable tool order = %+v", specs)
		}
	}
}

func TestCompactedHistoryDoesNotDuplicateSystemPrompt(t *testing.T) {
	provider := &sequenceProvider{steps: [][]StreamEvent{{{TextDelta: "ok"}, {Finish: true}}}}
	runtime := &Runtime{
		Provider:     provider,
		SystemPrompt: "stable system",
		History:      []Message{{Role: "system", Content: "stable system"}, {Role: "system", Content: "Conversation summary"}, {Role: "user", Content: "old"}},
	}
	if _, result := collect(t, runtime, "next"); result.Err != nil {
		t.Fatal(result.Err)
	}
	provider.mu.Lock()
	defer provider.mu.Unlock()
	systems := 0
	for _, message := range provider.requests[0].Messages {
		if message.Role == "system" && message.Content == "stable system" {
			systems++
		}
	}
	if systems != 1 {
		t.Fatalf("system prompt was duplicated: %+v", provider.requests[0].Messages)
	}
}

func TestBudgetGateBlocksBeforeProviderCall(t *testing.T) {
	budget := &fakeBudget{err: errors.New("budget exceeded")}
	provider := &sequenceProvider{steps: [][]StreamEvent{{{TextDelta: "no"}, {Finish: true}}}}
	runtime := &Runtime{Provider: provider, Budget: budget}
	if _, result := collect(t, runtime, "work"); result.Err == nil {
		t.Fatal("budget failure did not stop the turn")
	}
	if budget.begins != 1 || budget.checks != 1 || provider.requestCount() != 0 {
		t.Fatalf("begins=%d checks=%d provider=%d", budget.begins, budget.checks, provider.requestCount())
	}
}

type rtkSink struct{ savings []RTKSavings }

func (s *rtkSink) RecordRTK(savings RTKSavings) { s.savings = append(s.savings, savings) }

func TestRuntimeRecordsRTKSavingsFromTokenMetadata(t *testing.T) {
	sink := &rtkSink{}
	runtime := &Runtime{Usage: sink}
	data, _ := json.Marshal(map[string]any{"rtk_saved_tokens": 70, "rtk_original_tokens": 100, "rtk_compressed_tokens": 30})
	runtime.recordToolUsage(ToolEvent{Type: EventProcessComplete, Data: data})
	runtime.recordToolUsage(ToolEvent{Type: EventToolOutput, Data: data})
	runtime.recordToolUsage(ToolEvent{Type: EventProcessComplete, Data: json.RawMessage(`{"rtk_saved_tokens":0}`)})
	if len(sink.savings) != 1 || sink.savings[0].SavedTokens != 70 || sink.savings[0].OriginalTokens != 100 {
		t.Fatalf("savings = %+v", sink.savings)
	}
}
