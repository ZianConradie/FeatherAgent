package benchmark

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/archive"
	"github.com/featheragent/featheragent/internal/compaction"
	"github.com/featheragent/featheragent/internal/contextengine"
	"github.com/featheragent/featheragent/internal/tokens"
	"github.com/featheragent/featheragent/internal/usage"
)

// ProgressiveCompactionComparison compares the legacy single-shot compaction
// request shape against the progressive v0.6.0 runtime path on the same
// deterministic scripted long-session workload. Token and cost values are local
// tokenizer estimates under fixed synthetic pricing, not live-provider results.
type ProgressiveCompactionComparison struct {
	ScriptedSimulation bool                            `json:"scripted_simulation"`
	SimulationNote     string                          `json:"simulation_note"`
	Turns              int                             `json:"turns"`
	ContextWindow      int                             `json:"context_window"`
	CompactAt          float64                         `json:"compact_at"`
	KeepRecent         int                             `json:"keep_recent"`
	Pricing            usage.Pricing                   `json:"pricing"`
	Legacy             ProgressiveCompactionModeResult `json:"legacy_single_shot"`
	Progressive        ProgressiveCompactionModeResult `json:"progressive"`
	InputTokenDelta    int64                           `json:"input_token_delta_progressive_minus_legacy"`
	OutputTokenDelta   int64                           `json:"output_token_delta_progressive_minus_legacy"`
	CostDeltaUSD       float64                         `json:"cost_delta_usd_progressive_minus_legacy"`
	QualityScoreDelta  float64                         `json:"quality_score_delta_progressive_minus_legacy"`
}

type ProgressiveCompactionModeResult struct {
	Mode                    string                   `json:"mode"`
	CompactionPasses        int                      `json:"compaction_passes"`
	MainProviderCalls       int                      `json:"main_provider_calls"`
	TotalProviderCalls      int                      `json:"total_provider_calls"`
	InputTokens             int64                    `json:"input_tokens"`
	OutputTokens            int64                    `json:"output_tokens"`
	TotalTokens             int64                    `json:"total_tokens"`
	EstimatedCostUSD        float64                  `json:"estimated_cost_usd"`
	CostKnown               bool                     `json:"cost_known"`
	MainInputTokens         int64                    `json:"main_input_tokens"`
	MainOutputTokens        int64                    `json:"main_output_tokens"`
	MainCostUSD             float64                  `json:"main_cost_usd"`
	CompactionInputTokens   int64                    `json:"compaction_input_tokens"`
	CompactionOutputTokens  int64                    `json:"compaction_output_tokens"`
	CompactionCostUSD       float64                  `json:"compaction_cost_usd"`
	CompactionCostShare     float64                  `json:"compaction_cost_share"`
	CompactionTokenShare    float64                  `json:"compaction_input_token_share"`
	QualityChecksPassed     int                      `json:"quality_checks_passed"`
	QualityChecksTotal      int                      `json:"quality_checks_total"`
	QualityScore            float64                  `json:"quality_score"`
	Checks                  []ProgressiveQualityItem `json:"checks"`
	ArchiveRecords          int                      `json:"archive_records"`
	ArchivedOriginRecall    bool                     `json:"archived_origin_recallable"`
	AverageContextTokens    int                      `json:"average_model_context_tokens"`
	PeakContextTokens       int                      `json:"peak_model_context_tokens"`
	FinalContextTokens      int                      `json:"final_model_context_tokens"`
	FinalContextMessages    int                      `json:"final_model_context_messages"`
	FinalContextHasSummary  bool                     `json:"final_context_has_summary"`
	OriginalMessagesMutated bool                     `json:"original_messages_mutated"`
}

type ProgressiveQualityItem struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
}

type comparisonProvider struct {
	mu       sync.Mutex
	requests []agent.Request
	text     string
}

func (p *comparisonProvider) Stream(_ context.Context, request agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.mu.Lock()
	p.requests = append(p.requests, request)
	text := p.text
	p.mu.Unlock()
	out := make(chan agent.StreamEvent, 2)
	errs := make(chan error)
	out <- agent.StreamEvent{TextDelta: text}
	out <- agent.StreamEvent{Finish: true}
	close(out)
	close(errs)
	return out, errs
}

func (p *comparisonProvider) snapshot() []agent.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]agent.Request(nil), p.requests...)
}

func progressiveComparisonHistory() []agent.Message {
	filler := strings.Repeat("background detail ", 4)
	call := agent.ToolCall{ID: "comparison-old-call", Name: "read_file", Arguments: json.RawMessage(`{"path":"secret.txt"}`)}
	messages := []agent.Message{
		{Role: "user", Content: "ACTIVE_OBJECTIVE_MARKER: refactor the sample package without changing the exported API. " + filler},
		{Role: "assistant", Content: "I will inspect the package first. " + filler},
		{Role: "user", Content: "CONSTRAINT_MARKER: must not break existing callers or remove supported behavior. " + filler},
		{Role: "assistant", Content: "Understood. " + filler},
		{Role: "assistant", ToolCalls: []agent.ToolCall{call}},
		{Role: "tool", ToolCallID: call.ID, Content: "tool error: UNRESOLVED_ERROR_MARKER permission denied. " + filler},
		{Role: "user", Content: "DECISION_MARKER: we decided to keep the public API stable through an adapter. " + filler},
		{Role: "assistant", Content: "Recorded the decision. " + filler},
	}
	for i := 0; i < 20; i++ {
		content := fmt.Sprintf("Older background question %d with enough detail to grow context. %s", i, filler)
		if i == 0 {
			content = "ARCHIVE_ORIGIN_MARKER older background answer with enough detail to grow context. " + filler
		}
		messages = append(messages,
			agent.Message{Role: "user", Content: fmt.Sprintf("Background turn %d asks for inspection. %s", i, filler)},
			agent.Message{Role: "assistant", Content: content},
		)
	}
	return messages
}

func runProgressiveComparisonMode(t *testing.T, legacy bool, history []agent.Message, turns int, contextWindow int, compactAt float64, keepRecent int, pricing usage.Pricing) ProgressiveCompactionModeResult {
	t.Helper()
	mode := "progressive"
	if legacy {
		mode = "legacy_single_shot"
	}
	sessionID := "progressive-comparison-" + mode
	counter := tokens.New()
	mainTracker, err := usage.NewTracker(nil)
	if err != nil {
		t.Fatal(err)
	}
	compactionTracker, err := usage.NewTracker(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tracker := range []*usage.Tracker{mainTracker, compactionTracker} {
		tracker.SetSession(sessionID)
		tracker.SetPricing(map[string]usage.Pricing{"mock": pricing})
	}
	arch := archive.OpenSession(t.TempDir(), sessionID)
	engine := contextengine.New(sessionID)
	contextengine.ConfigurePipeline(engine, contextengine.PipelineConfig{Archive: arch, Counter: counter})

	mainInner := &comparisonProvider{text: "Acknowledged. Continuing the task and verifying the result."}
	summaryInner := &comparisonProvider{text: "The package is being refactored with the public API kept stable; continue verification."}
	mainUsage := &usage.Provider{Inner: mainInner, Tracker: mainTracker, Counter: counter, Category: "main"}
	summaryUsage := &usage.Provider{Inner: summaryInner, Tracker: compactionTracker, Counter: counter, Category: "compaction"}
	summaryCompactor := &compaction.Compactor{Provider: summaryUsage, Model: "mock", KeepRecent: keepRecent}

	registry, err := agent.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	runtime := agent.Runtime{
		Provider:                     mainUsage,
		Registry:                     registry,
		Model:                        "mock",
		SystemPrompt:                 "You are a deterministic benchmark agent. Follow user constraints and continue the task.",
		History:                      append([]agent.Message(nil), history...),
		ContextWindow:                contextWindow,
		CompactAt:                    compactAt,
		KeepRecent:                   keepRecent,
		Tokens:                       counter,
		Usage:                        mainTracker,
		Compactor:                    summaryCompactor,
		Archive:                      arch,
		Assembler:                    engine,
		DisableProgressiveCompaction: legacy,
		InvalidateContext: func() {
			contextengine.InvalidateActiveContext(engine)
		},
	}
	original := append([]agent.Message(nil), history...)
	for turn := 0; turn < turns; turn++ {
		input := fmt.Sprintf("Turn %d: continue the verification step with the current plan.", turn+1)
		if turn == turns-1 {
			input = "FINAL_TURN_MARKER: continue the verification step with the current plan."
		}
		events, results := runtime.Run(context.Background(), input)
		var latest []agent.Message
		for event := range events {
			if event.Type == agent.EventContextSnapshot {
				latest = append([]agent.Message(nil), event.Messages...)
			}
		}
		result := <-results
		if result.Err != nil {
			t.Fatalf("%s turn %d: %v", mode, turn+1, result.Err)
		}
		if len(latest) == 0 {
			t.Fatalf("%s turn %d: no context snapshot emitted", mode, turn+1)
		}
		runtime.History = latest
	}
	if len(original) != len(history) {
		t.Fatal("history length changed unexpectedly")
	}
	mainRequests := mainInner.snapshot()
	if len(mainRequests) == 0 {
		t.Fatalf("%s: main provider was never called", mode)
	}
	finalMessages := mainRequests[len(mainRequests)-1].Messages
	finalText := ""
	for _, message := range finalMessages {
		finalText += message.Content + "\n"
	}
	checks := []ProgressiveQualityItem{
		{Name: "active_objective_preserved", Passed: strings.Contains(finalText, "ACTIVE_OBJECTIVE_MARKER")},
		{Name: "user_constraint_preserved", Passed: strings.Contains(finalText, "CONSTRAINT_MARKER")},
		{Name: "unresolved_error_preserved", Passed: strings.Contains(finalText, "UNRESOLVED_ERROR_MARKER")},
		{Name: "important_decision_preserved", Passed: strings.Contains(finalText, "DECISION_MARKER")},
		{Name: "tool_pairing_intact", Passed: toolPairingIntact(finalMessages)},
		{Name: "recent_turn_preserved", Passed: strings.Contains(finalText, "FINAL_TURN_MARKER")},
	}
	_, archivedTotal, _ := arch.GetRecords(0, 10000)
	records, searchErr := arch.Search("ARCHIVE_ORIGIN_MARKER", 10)
	archivedRecall := searchErr == nil && len(records) > 0
	checks = append(checks, ProgressiveQualityItem{Name: "archived_originals_recallable", Passed: archivedRecall})
	passed := 0
	for _, check := range checks {
		if check.Passed {
			passed++
		}
	}
	mainSnapshot := mainTracker.Snapshot(time.Now()).Session
	compactionSnapshot := compactionTracker.Snapshot(time.Now()).Session
	totalInput := mainSnapshot.InputTokens + compactionSnapshot.InputTokens
	totalOutput := mainSnapshot.OutputTokens + compactionSnapshot.OutputTokens
	totalCost := mainSnapshot.CostUSD + compactionSnapshot.CostUSD
	compactionPasses := int(compactionSnapshot.Calls)
	if compactionSnapshot.InternalCalls != nil {
		if internal := int(compactionSnapshot.InternalCalls["compaction"]); internal > compactionPasses {
			compactionPasses = internal
		}
	}
	contextSum := 0
	peakContext := 0
	for _, request := range mainRequests {
		tokens := counter.CountRequest("", request.Messages, nil)
		contextSum += tokens
		if tokens > peakContext {
			peakContext = tokens
		}
	}
	compactionCostShare := 0.0
	if totalCost > 0 {
		compactionCostShare = compactionSnapshot.CostUSD / totalCost
	}
	compactionTokenShare := 0.0
	if totalInput > 0 {
		compactionTokenShare = float64(compactionSnapshot.InputTokens) / float64(totalInput)
	}
	mutated := false
	for i := range original {
		if !messagesEqual(original[i], history[i]) {
			mutated = true
		}
	}
	summaryCount := 0
	for _, message := range finalMessages {
		if strings.Contains(message.Content, "Conversation summary (compacted):") {
			summaryCount++
		}
	}
	return ProgressiveCompactionModeResult{
		Mode:                    mode,
		CompactionPasses:        compactionPasses,
		MainProviderCalls:       int(mainSnapshot.Calls),
		TotalProviderCalls:      int(mainSnapshot.Calls + compactionSnapshot.Calls),
		InputTokens:             totalInput,
		OutputTokens:            totalOutput,
		TotalTokens:             totalInput + totalOutput,
		EstimatedCostUSD:        totalCost,
		CostKnown:               mainSnapshot.CostKnown && compactionSnapshot.CostKnown,
		MainInputTokens:         mainSnapshot.InputTokens,
		MainOutputTokens:        mainSnapshot.OutputTokens,
		MainCostUSD:             mainSnapshot.CostUSD,
		CompactionInputTokens:   compactionSnapshot.InputTokens,
		CompactionOutputTokens:  compactionSnapshot.OutputTokens,
		CompactionCostUSD:       compactionSnapshot.CostUSD,
		CompactionCostShare:     compactionCostShare,
		CompactionTokenShare:    compactionTokenShare,
		QualityChecksPassed:     passed,
		QualityChecksTotal:      len(checks),
		QualityScore:            float64(passed) / float64(len(checks)),
		Checks:                  checks,
		ArchiveRecords:          archivedTotal,
		ArchivedOriginRecall:    archivedRecall,
		AverageContextTokens:    contextSum / len(mainRequests),
		PeakContextTokens:       peakContext,
		FinalContextTokens:      counter.CountRequest("", finalMessages, nil),
		FinalContextMessages:    len(finalMessages),
		FinalContextHasSummary:  summaryCount > 0,
		OriginalMessagesMutated: mutated,
	}
}

func messagesEqual(a, b agent.Message) bool {
	if a.Role != b.Role || a.Content != b.Content || a.ToolCallID != b.ToolCallID || len(a.ToolCalls) != len(b.ToolCalls) {
		return false
	}
	for i := range a.ToolCalls {
		if a.ToolCalls[i].ID != b.ToolCalls[i].ID || a.ToolCalls[i].Name != b.ToolCalls[i].Name || string(a.ToolCalls[i].Arguments) != string(b.ToolCalls[i].Arguments) {
			return false
		}
	}
	return true
}

func toolPairingIntact(messages []agent.Message) bool {
	calls := map[string]bool{}
	results := map[string]bool{}
	for _, message := range messages {
		for _, call := range message.ToolCalls {
			calls[call.ID] = true
		}
		if message.Role == "tool" && message.ToolCallID != "" {
			results[message.ToolCallID] = true
		}
	}
	for id := range results {
		if !calls[id] {
			return false
		}
	}
	for id := range calls {
		if !results[id] {
			return false
		}
	}
	return true
}

var progressiveComparisonTurns = []int{30, 100, 300}

func RunProgressiveCompactionComparison(t *testing.T) ProgressiveCompactionComparison {
	t.Helper()
	return RunProgressiveCompactionComparisonForTurns(t, 30)
}

func RunProgressiveCompactionComparisonForTurns(t *testing.T, turns int) ProgressiveCompactionComparison {
	t.Helper()
	const (
		contextWindow = 1600
		compactAt     = 0.5
		keepRecent    = 4
	)
	if turns <= 0 {
		t.Fatal("comparison turns must be positive")
	}
	pricing := usage.Pricing{InputPerMillion: 2.0, OutputPerMillion: 8.0, Known: true}
	history := progressiveComparisonHistory()
	legacy := runProgressiveComparisonMode(t, true, history, turns, contextWindow, compactAt, keepRecent, pricing)
	progressive := runProgressiveComparisonMode(t, false, history, turns, contextWindow, compactAt, keepRecent, pricing)
	return ProgressiveCompactionComparison{
		ScriptedSimulation: true,
		SimulationNote:     "Deterministic scripted long-session comparison with local tokenizer estimates and fixed synthetic pricing; not a live-provider measurement or realized savings claim.",
		Turns:              turns,
		ContextWindow:      contextWindow,
		CompactAt:          compactAt,
		KeepRecent:         keepRecent,
		Pricing:            pricing,
		Legacy:             legacy,
		Progressive:        progressive,
		InputTokenDelta:    progressive.InputTokens - legacy.InputTokens,
		OutputTokenDelta:   progressive.OutputTokens - legacy.OutputTokens,
		CostDeltaUSD:       progressive.EstimatedCostUSD - legacy.EstimatedCostUSD,
		QualityScoreDelta:  progressive.QualityScore - legacy.QualityScore,
	}
}

func GenerateProgressiveCompactionComparison(t *testing.T, outputDir string) []ProgressiveCompactionComparison {
	t.Helper()
	var results []ProgressiveCompactionComparison
	for _, turns := range progressiveComparisonTurns {
		result := RunProgressiveCompactionComparisonForTurns(t, turns)
		name := fmt.Sprintf("progressive_compaction_comparison_%d.json", turns)
		if turns == 30 {
			name = "progressive_compaction_comparison.json"
		}
		data, err := json.MarshalIndent(result, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(outputDir, name), append(data, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		results = append(results, result)
	}
	return results
}
