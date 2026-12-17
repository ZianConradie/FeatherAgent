package contextengine

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/archive"
)

func newCoordinatorTestEngine(t *testing.T) (*engine, *archive.ArchiveSession) {
	t.Helper()
	eng := New("coordinator-session").(*engine)
	arch := archive.OpenSession(t.TempDir(), "coordinator-session")
	ConfigurePipeline(eng, PipelineConfig{Archive: arch})
	for i := 0; i < 10; i++ {
		eng.RecordMessage("user", "message", "", "coordinator-session")
	}
	return eng, arch
}

func TestProgressiveCoordinatorSuggestsBoundedNonRepeatingStrategies(t *testing.T) {
	eng, arch := newCoordinatorTestEngine(t)
	coordinator, err := NewProgressiveCompactionCoordinator(context.Background(), CompactionCoordinatorOptions{
		Engine: eng, SessionID: "coordinator-session",
		ContextWindow: 100, CompactAt: 0.5, KeepRecent: 4, RecentTurnBoundary: 4,
		EnableArchivePreservation: true, Archive: arch,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer coordinator.Close()

	now := time.Now()
	if strategy := coordinator.SuggestCompactionFor(now, 20, 10, "context threshold"); strategy != nil {
		t.Fatalf("below-threshold strategy suggested: %+v", strategy)
	}
	strategy := coordinator.SuggestCompactionFor(now, 80, 10, "context threshold")
	if strategy == nil {
		t.Fatal("warranted strategy not suggested")
	}
	if strategy.MaxRemoved != 6 || strategy.MaxRemoved > len(eng.Snapshot().Records) || strategy.Expiry.Before(now) {
		t.Fatalf("strategy not bounded/expiring: %+v", strategy)
	}
	if strategy.SuggestedSummary == "" || len(strategy.SuggestedSummary) > maxHintChars || strategy.SuggestedSummaryTokens <= 0 {
		t.Fatalf("summary hint not bounded: %+v", strategy)
	}
	if len(strategy.Preserve) != len(agent.DefaultPreservationRules()) {
		t.Fatalf("preservation rules = %+v", strategy.Preserve)
	}
	// Unchanged record count must not be suggested again.
	if again := coordinator.SuggestCompactionFor(now, 80, 10, "context threshold"); again != nil {
		t.Fatalf("unchanged context suggested repeatedly: %+v", again)
	}
	// Growth permits a new pass.
	if grown := coordinator.SuggestCompactionFor(now, 90, 12, "context threshold"); grown == nil {
		t.Fatal("grown context did not produce a new strategy")
	}
}

func TestProgressiveCoordinatorRejectsOverRemovalAndTracksFailures(t *testing.T) {
	eng, arch := newCoordinatorTestEngine(t)
	coordinator, err := NewProgressiveCompactionCoordinator(context.Background(), CompactionCoordinatorOptions{
		Engine: eng, SessionID: "coordinator-session",
		ContextWindow: 100, CompactAt: 0.5, KeepRecent: 4, RecentTurnBoundary: 4,
		EnableArchivePreservation: true, Archive: arch,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer coordinator.Close()

	strategy := coordinator.SuggestCompactionFor(time.Now(), 80, 10, "manual")
	if strategy == nil {
		t.Fatal("manual strategy missing")
	}
	if err := coordinator.RecordCompactionResult(context.Background(), strategy, modelCompactionResult{
		Summary: "bad", Context: []agent.Message{{Role: "user", Content: "x"}},
		Removed: strategy.MaxRemoved + 1, PreservedArchiveRecall: true,
	}); err == nil {
		t.Fatal("over-removal was accepted")
	}
	if coordinator.CompactionFailuresForTest() < 1 || coordinator.ConsecutiveFailedCompactions() < 1 {
		t.Fatal("over-removal did not record a failure")
	}

	// Missing archive preservation is refused before a replacement can be accepted.
	coordinator2, err := NewProgressiveCompactionCoordinator(context.Background(), CompactionCoordinatorOptions{
		Engine: eng, SessionID: "coordinator-session",
		ContextWindow: 100, CompactAt: 0.5, KeepRecent: 4, RecentTurnBoundary: 4,
		EnableArchivePreservation: true, Archive: arch,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer coordinator2.Close()
	strategy2 := coordinator2.SuggestCompactionFor(time.Now(), 80, 10, "context threshold")
	if strategy2 == nil {
		t.Fatal("strategy2 missing")
	}
	if err := coordinator2.RecordCompactionResult(context.Background(), strategy2, modelCompactionResult{
		Summary: "unarchived", Context: []agent.Message{{Role: "user", Content: "x"}},
		Removed: 2, PreservedArchiveRecall: false,
	}); err == nil {
		t.Fatal("replacement accepted without archive preservation")
	}

	cause := errors.New("cancelled during compaction")
	if err := coordinator2.RecordCompactionFailure(context.Background(), strategy2, cause); err != nil {
		t.Fatal(err)
	}
	if coordinator2.CompactionAttempts() == 0 {
		t.Fatal("failure was not counted")
	}
}

func (c *ProgressiveCompactionCoordinator) CompactionFailuresForTest() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.failures
}

func TestCoordinatedCompactorBoundsAndArchivesBeforeReplacement(t *testing.T) {
	eng, arch := newCoordinatorTestEngine(t)
	inner := &coordinatorFakeCompactor{result: agent.CompactionResult{
		Summary: "summary",
		Context: []agent.Message{
			{Role: "system", Content: "system prompt"},
			{Role: "system", Content: "Conversation summary (compacted):\nsummary"},
			{Role: "user", Content: "recent"},
		},
		Removed: 2,
	}}
	wrapped, err := NewCoordinatedCompactor(inner, CompactionCoordinatorOptions{
		Engine: eng, SessionID: "coordinator-session",
		ContextWindow: 100, CompactAt: 0.5, KeepRecent: 4, RecentTurnBoundary: 1,
		EnableArchivePreservation: true, Archive: arch,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer wrapped.Close()
	messages := []agent.Message{
		{Role: "system", Content: "system prompt"},
		{Role: "user", Content: "ORIGINAL-ARCHIVED-BEFORE-REPLACEMENT"},
		{Role: "assistant", Content: "older"},
		{Role: "user", Content: "middle"},
		{Role: "user", Content: "recent"},
	}
	result, err := wrapped.Compact(context.Background(), agent.CompactionRequest{
		SystemPrompt: "system prompt", Messages: messages, KeepRecent: 1,
		Reason: "context threshold", ContextWindow: 100, CurrentTokens: 90, TargetTokens: 40,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Removed != 2 || len(result.Context) != 3 {
		t.Fatalf("result = %+v", result)
	}
	if len(inner.requests) != 1 || inner.requests[0].MaxRemoved <= 0 || len(inner.requests[0].Preserve) == 0 {
		t.Fatalf("progressive bounds/rules were not applied: %+v", inner.requests)
	}
	records, err := arch.Search("ORIGINAL-ARCHIVED-BEFORE-REPLACEMENT", 10)
	if err != nil || len(records) == 0 {
		t.Fatalf("original record missing from archive before replacement: records=%v err=%v", records, err)
	}

	// Unchanged post-compaction context must be a no-op without invoking the inner compactor.
	before := len(inner.requests)
	_, err = wrapped.Compact(context.Background(), agent.CompactionRequest{
		SystemPrompt: "system prompt", Messages: result.Context, KeepRecent: 1,
		Reason: "context threshold", ContextWindow: 100, CurrentTokens: 90, TargetTokens: 40,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(inner.requests) != before {
		t.Fatal("coordinator repeated compaction for unchanged context")
	}
	if wrapped.Coordinator.LastStrategy() == nil {
		t.Fatal("last strategy not retained")
	}
}

func TestCoordinatedCompactorArchiveFailureAndCancellationRejectReplacement(t *testing.T) {
	eng, arch := newCoordinatorTestEngine(t)
	inner := &coordinatorFakeCompactor{result: agent.CompactionResult{
		Summary: "summary",
		Context: []agent.Message{{Role: "system", Content: "summary"}, {Role: "user", Content: "recent"}},
		Removed: 2,
	}}
	wrapped, err := NewCoordinatedCompactor(inner, CompactionCoordinatorOptions{
		Engine: eng, SessionID: "coordinator-session",
		ContextWindow: 100, CompactAt: 0.5, KeepRecent: 4, RecentTurnBoundary: 1,
		EnableArchivePreservation: true, Archive: arch,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer wrapped.Close()
	arch.SetDisabled(true)
	messages := []agent.Message{
		{Role: "system", Content: "system prompt"},
		{Role: "user", Content: "old one"},
		{Role: "assistant", Content: "old two"},
		{Role: "user", Content: "recent"},
	}
	if _, err := wrapped.Compact(context.Background(), agent.CompactionRequest{
		SystemPrompt: "system prompt", Messages: messages, KeepRecent: 1,
		Reason: "context threshold", ContextWindow: 100, CurrentTokens: 90, TargetTokens: 40,
	}); err == nil {
		t.Fatal("replacement accepted while archive disabled")
	}
	if wrapped.Coordinator.CompactionAttempts() == 0 {
		t.Fatal("archive failure was not recorded")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := wrapped.Compact(ctx, agent.CompactionRequest{Messages: messages, KeepRecent: 1, Reason: "manual"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled error = %v", err)
	}
}

type coordinatorFakeCompactor struct {
	requests []agent.CompactionRequest
	result   agent.CompactionResult
	err      error
}

func (c *coordinatorFakeCompactor) Compact(_ context.Context, request agent.CompactionRequest) (agent.CompactionResult, error) {
	c.requests = append(c.requests, request)
	return c.result, c.err
}

func TestCoordinatedCompactorBoundedHintNotEmpty(t *testing.T) {
	// Keep hint deterministic and bounded even with many preservation rules.
	hint := defaultSuggestedSummaryBuilder("s", 1, agent.DefaultPreservationRules())
	if !strings.Contains(hint, "recent_messages") || len(hint) > maxHintChars {
		t.Fatalf("hint = %q", hint)
	}
}
