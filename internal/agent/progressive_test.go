package agent

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

type progressiveTestCompactor struct {
	mu       sync.Mutex
	requests []CompactionRequest
	result   CompactionResult
	err      error
	block    chan struct{}
	started  chan struct{}
}

func (c *progressiveTestCompactor) Compact(ctx context.Context, request CompactionRequest) (CompactionResult, error) {
	c.mu.Lock()
	c.requests = append(c.requests, request)
	c.mu.Unlock()
	if c.started != nil {
		close(c.started)
	}
	if c.block != nil {
		<-c.block
	}
	if err := ctx.Err(); err != nil {
		return CompactionResult{}, err
	}
	return c.result, c.err
}

type testPreservingArchive struct {
	disabled  bool
	preserve  func(context.Context, []Message) error
	preserved []Message
}

func (a *testPreservingArchive) IsDisabled() bool   { return a.disabled }
func (a *testPreservingArchive) SetDisabled(v bool) { a.disabled = v }
func (a *testPreservingArchive) Load() error        { return nil }
func (a *testPreservingArchive) PreserveCompactionOriginals(_ context.Context, messages []Message) error {
	a.preserved = append(a.preserved, messages...)
	if a.preserve != nil {
		return a.preserve(context.Background(), messages)
	}
	return nil
}

func progressiveHistory() []Message {
	return []Message{
		{Role: "user", Content: "ACTIVE_OBJECTIVE: keep the public API stable."},
		{Role: "assistant", Content: "I will preserve the exported signatures."},
		{Role: "user", Content: "CONSTRAINT: must not break callers."},
		{Role: "assistant", Content: "Understood."},
	}
}

func newProgressiveRuntime(compactor Compactor) *Runtime {
	return &Runtime{
		Provider: &sequenceProvider{steps: [][]StreamEvent{
			{{TextDelta: "answer"}, {Finish: true}},
			{{TextDelta: "answer"}, {Finish: true}},
			{{TextDelta: "answer"}, {Finish: true}},
			{{TextDelta: "answer"}, {Finish: true}},
		}},
		Registry:      &Registry{tools: map[string]Tool{}},
		Model:         "test",
		SystemPrompt:  "system prompt",
		History:       progressiveHistory(),
		ContextWindow: 100,
		CompactAt:     0.8,
		KeepRecent:    1,
		Tokens:        fakeCounter{},
		Compactor:     compactor,
	}
}

func TestProgressiveCompactionRequestCarriesPreservationContract(t *testing.T) {
	compacted := []Message{{Role: "system", Content: "Conversation summary (compacted):\nsummary"}, {Role: "user", Content: "recent"}}
	compactor := &progressiveTestCompactor{result: CompactionResult{Summary: "summary", Context: compacted, Removed: 4}}
	runtime := newProgressiveRuntime(compactor)
	events, result := collect(t, runtime, "current")
	if result.Err != nil || result.Text != "answer" {
		t.Fatalf("result = %+v", result)
	}
	if len(compactor.requests) != 1 {
		t.Fatalf("compaction requests = %d, want 1", len(compactor.requests))
	}
	request := compactor.requests[0]
	if request.Reason != "context threshold" || request.ContextWindow != 100 || request.CurrentTokens <= 0 || request.TargetTokens <= 0 || request.MaxRemoved <= 0 {
		t.Fatalf("progressive request fields = %+v", request)
	}
	if len(request.Preserve) == 0 {
		t.Fatal("progressive request omitted preservation rules")
	}
	categories := map[string]bool{}
	for _, rule := range request.Preserve {
		categories[rule.Category] = true
	}
	for _, want := range []string{
		PreserveActiveObjectives, PreserveUserConstraints, PreserveRecentMessages,
		PreserveUnresolvedErrors, PreserveToolCallIntegrity, PreserveImportantDecisions,
		PreserveArchiveRecall,
	} {
		if !categories[want] {
			t.Fatalf("preservation rule %q missing from %+v", want, request.Preserve)
		}
	}
	if !reflect.DeepEqual(request.Messages, append(append([]Message{{Role: "system", Content: "system prompt"}}, progressiveHistory()...), Message{Role: "user", Content: "current"})) {
		t.Fatalf("original messages were not passed to the compactor: %+v", request.Messages)
	}
	var compactedEvent bool
	for _, event := range events {
		if event.Type == EventContextCompacted {
			compactedEvent = true
			if !reflect.DeepEqual(event.Messages, compacted) || event.Text != "summary" {
				t.Fatalf("compacted event = %+v", event)
			}
		}
	}
	if !compactedEvent {
		t.Fatal("context.compacted event was not emitted")
	}
}

func TestLegacyCompactionRequestRetainsSingleShotShape(t *testing.T) {
	compacted := []Message{{Role: "system", Content: "summary"}, {Role: "user", Content: "recent"}}
	compactor := &progressiveTestCompactor{result: CompactionResult{Summary: "summary", Context: compacted, Removed: 4}}
	runtime := newProgressiveRuntime(compactor)
	runtime.DisableProgressiveCompaction = true
	_, result := collect(t, runtime, "current")
	if result.Err != nil {
		t.Fatalf("result = %+v", result)
	}
	request := compactor.requests[0]
	if request.Reason != "" || request.ContextWindow != 0 || request.CurrentTokens != 0 || request.TargetTokens != 0 || request.MaxRemoved != 0 || request.Preserve != nil {
		t.Fatalf("legacy request leaked progressive fields: %+v", request)
	}
}

func TestProgressiveCompactionArchiveGatePreservesOriginalsBeforeReplacement(t *testing.T) {
	compacted := []Message{{Role: "system", Content: "Conversation summary (compacted):\nsummary"}, {Role: "user", Content: "current"}}
	preserveErr := errors.New("archive disk full")
	archive := &testPreservingArchive{preserve: func(context.Context, []Message) error { return preserveErr }}
	compactor := &progressiveTestCompactor{result: CompactionResult{Summary: "summary", Context: compacted, Removed: 4}}
	runtime := newProgressiveRuntime(compactor)
	runtime.Archive = archive
	events, result := collect(t, runtime, "current")
	if result.Err != nil || result.Text != "answer" {
		t.Fatalf("compaction failure should keep original context and complete turn: %+v", result)
	}
	provider := runtime.Provider.(*sequenceProvider)
	if len(provider.requests) != 1 {
		t.Fatalf("provider requests = %d", len(provider.requests))
	}
	if len(provider.requests[0].Messages) != 6 || provider.requests[0].Messages[1].Content != progressiveHistory()[0].Content {
		t.Fatalf("provider received replacement after archive failure: %+v", provider.requests[0].Messages)
	}
	if len(archive.preserved) == 0 {
		t.Fatal("removed originals were not offered to the archive")
	}
	var sawCompacted bool
	for _, event := range events {
		if event.Type == EventContextCompacted {
			sawCompacted = true
		}
	}
	if sawCompacted {
		t.Fatal("context.compacted emitted even though archive preservation failed")
	}

	// Once the archive accepts originals, the replacement is used.
	archive.preserve = nil
	compactor.result = CompactionResult{Summary: "summary", Context: compacted, Removed: 4}
	events, result = collect(t, runtime, "new current")
	if result.Err != nil {
		t.Fatalf("second result = %+v", result)
	}
	if provider.requests[1].Messages[0].Content != "Conversation summary (compacted):\nsummary" {
		t.Fatalf("replacement context was not used after archive success: %+v", provider.requests[1].Messages)
	}
	for _, event := range events {
		if event.Type == EventContextCompacted {
			return
		}
	}
	t.Fatal("context.compacted event missing after successful archive preservation")
}

func TestProgressiveCompactionSkipsWhenArchiveDisabled(t *testing.T) {
	compactor := &progressiveTestCompactor{result: CompactionResult{Summary: "summary", Context: []Message{{Role: "user", Content: "x"}}, Removed: 1}}
	runtime := newProgressiveRuntime(compactor)
	runtime.Archive = &testPreservingArchive{disabled: true}
	_, result := collect(t, runtime, "current")
	if result.Err != nil {
		t.Fatalf("result = %+v", result)
	}
	if len(compactor.requests) != 0 {
		t.Fatalf("compactor called while archive disabled: %d", len(compactor.requests))
	}
}

func TestProgressiveCompactionFailureAndUnchangedContextAreNotRetriedRepeatedly(t *testing.T) {
	compactor := &progressiveTestCompactor{err: errors.New("provider unavailable")}
	runtime := newProgressiveRuntime(compactor)
	runtime.Archive = &testPreservingArchive{}
	_, first := collect(t, runtime, "current")
	if first.Err != nil || first.Text != "answer" {
		t.Fatalf("failed compaction should not fail the turn: %+v", first)
	}
	if len(compactor.requests) != 1 {
		t.Fatalf("compaction attempts = %d, want 1", len(compactor.requests))
	}
	// The same unchanged context is not summarized again on another turn.
	_, second := collect(t, runtime, "current")
	if second.Err != nil {
		t.Fatalf("second result = %+v", second)
	}
	if len(compactor.requests) != 1 {
		t.Fatalf("unchanged context was compacted again: %d attempts", len(compactor.requests))
	}
	// New context growth makes a new attempt legitimate.
	runtime.History = append(runtime.History, Message{Role: "user", Content: "new requirement"})
	compactor.err = nil
	compactor.result = CompactionResult{
		Summary: "recovered",
		Context: []Message{{Role: "system", Content: "Conversation summary (compacted):\nrecovered"}, {Role: "user", Content: "latest"}},
		Removed: 5,
	}
	_, third := collect(t, runtime, "more input")
	if third.Err != nil {
		t.Fatalf("third result = %+v", third)
	}
	if len(compactor.requests) != 2 {
		t.Fatalf("compaction attempts = %d, want 2", len(compactor.requests))
	}
}

func TestProgressiveCompactionCancellationKeepsContextAndSkipsProvider(t *testing.T) {
	compactor := &progressiveTestCompactor{
		block:   make(chan struct{}),
		started: make(chan struct{}),
		result:  CompactionResult{Summary: "late", Context: []Message{{Role: "user", Content: "late"}}, Removed: 3},
	}
	runtime := newProgressiveRuntime(compactor)
	ctx, cancel := context.WithCancel(context.Background())
	events, results := runtime.Run(ctx, "current")
	var drained sync.WaitGroup
	drained.Add(1)
	var sawCompacted bool
	go func() {
		defer drained.Done()
		for event := range events {
			if event.Type == EventContextCompacted {
				sawCompacted = true
			}
		}
	}()
	<-compactor.started
	cancel()
	close(compactor.block)
	result := <-results
	drained.Wait()
	if !errors.Is(result.Err, context.Canceled) {
		t.Fatalf("result = %+v", result)
	}
	if sawCompacted {
		t.Fatal("cancelled compaction emitted a replacement event")
	}
	provider := runtime.Provider.(*sequenceProvider)
	if provider.requestCount() != 0 {
		t.Fatalf("provider was called after cancelled compaction: %d", provider.requestCount())
	}
}

func TestProgressiveCompactionRecoveryEventExposesFailure(t *testing.T) {
	compactor := &progressiveTestCompactor{err: errors.New("summary backend down")}
	runtime := newProgressiveRuntime(compactor)
	events, result := collect(t, runtime, "current")
	if result.Err != nil {
		t.Fatalf("result = %+v", result)
	}
	for _, event := range events {
		if event.Type == EventRecovery && strings.Contains(event.Text, "compaction failed") && strings.Contains(event.Text, "summary backend down") {
			return
		}
	}
	t.Fatalf("compaction failure recovery event missing: %+v", events)
}

// Guard against accidental removal of the timeout path used by cancellation tests.
func TestCompactedSignatureChangesWithReason(t *testing.T) {
	messages := progressiveHistory()
	if compactionSignature(messages, "context threshold") == compactionSignature(messages, "context overflow") {
		t.Fatal("compaction signature ignored trigger reason")
	}
	_ = time.Second
}
