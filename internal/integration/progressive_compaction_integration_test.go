package integration

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/compaction"
	"github.com/featheragent/featheragent/internal/sessions"
)

type integrationProvider struct {
	mu       sync.Mutex
	requests []agent.Request
	text     string
}

func (p *integrationProvider) Stream(_ context.Context, request agent.Request) (<-chan agent.StreamEvent, <-chan error) {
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

func (p *integrationProvider) recorded() []agent.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]agent.Request(nil), p.requests...)
}

func seedProgressiveHistory(t *testing.T, store *sessions.Store, sessionID, prefix string) {
	t.Helper()
	filler := strings.Repeat("background context with enough length to consume tokens ", 6)
	messages := []sessions.Record{
		{Type: "user_message", Content: prefix + "_ACTIVE_OBJECTIVE: keep the exported API stable. " + filler},
		{Type: "assistant_delta", Content: "I will inspect the package first. " + filler},
		{Type: "user_message", Content: prefix + "_CONSTRAINT: must not break existing callers. " + filler},
		{Type: "assistant_delta", Content: "Understood. " + filler},
		{Type: "tool_calls", Calls: []agent.ToolCall{{ID: "progress-call-1", Name: "read_file", Arguments: json.RawMessage(`{"path":"secret.txt"}`)}}},
		{Type: "tool_result", ToolCallID: "progress-call-1", ToolName: "read_file", Error: prefix + "_UNRESOLVED_ERROR permission denied"},
		{Type: "user_message", Content: prefix + "_DECISION: we decided to keep the public API stable using an adapter. " + filler},
		{Type: "assistant_delta", Content: "Recorded the decision. " + filler},
		{Type: "user_message", Content: "Older background question. " + filler},
		{Type: "assistant_delta", Content: prefix + "_ARCHIVE_ORIGIN original older answer. " + filler},
		{Type: "user_message", Content: "More background exploration. " + filler},
		{Type: "assistant_delta", Content: "More background findings. " + filler},
		{Type: "user_message", Content: "Recent check before the latest request. " + filler},
		{Type: "assistant_delta", Content: "Recent check complete. " + filler},
	}
	for _, record := range messages {
		if err := store.Append(sessionID, record); err != nil {
			t.Fatalf("seed session record: %v", err)
		}
	}
}

func configureProgressive(t *testing.T, runtime *sessions.Runtime, sessionID string, input, summary string) (*integrationProvider, *integrationProvider) {
	t.Helper()
	loaded, err := runtime.Store.Load(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	messages := append([]agent.Message{{Role: "system", Content: runtime.Agent.SystemPrompt}}, loaded.Messages...)
	messages = append(messages, agent.Message{Role: "user", Content: input})
	used := runtime.Agent.Tokens.CountRequest("", messages, nil)
	threshold := used - 5
	if threshold < 1 {
		threshold = 1
	}
	runtime.Agent.ContextWindow = threshold * 2
	runtime.Agent.CompactAt = 0.5
	runtime.Agent.KeepRecent = 3

	mainProvider := &integrationProvider{text: "continued from compacted context"}
	summaryProvider := &integrationProvider{text: summary}
	runtime.Agent.Provider = mainProvider
	runtime.Agent.Compactor = &compaction.Compactor{
		Provider:   summaryProvider,
		Model:      "mock",
		KeepRecent: 3,
	}
	return mainProvider, summaryProvider
}

func runTurnWithEvents(t *testing.T, runtime *sessions.Runtime, input string) ([]agent.Event, agent.Result) {
	t.Helper()
	events, results := runtime.Run(context.Background(), input)
	var got []agent.Event
	for event := range events {
		got = append(got, event)
	}
	result := <-results
	if result.Err != nil {
		t.Fatalf("run turn %q: %v", input, result.Err)
	}
	return got, result
}

func contextText(messages []agent.Message) string {
	var b strings.Builder
	for _, message := range messages {
		b.WriteString(message.Role)
		b.WriteString(":")
		b.WriteString(message.Content)
		b.WriteString("\n")
		for _, call := range message.ToolCalls {
			b.WriteString("call:")
			b.WriteString(call.ID)
			b.WriteString(":")
			b.WriteString(call.Name)
			b.WriteString("\n")
		}
	}
	return b.String()
}

func TestProgressiveCompactionProductionArchiveRestartAndRecall(t *testing.T) {
	workDir := t.TempDir()
	store, meta := newStore(t, workDir)
	seedProgressiveHistory(t, store, meta.ID, "PROD")

	runtime := buildSessionRuntime(t, workDir, meta.ID, store)
	main, summary := configureProgressive(t, runtime, meta.ID, "latest request after seeded history", "PROGRESSIVE_SUMMARY_ADAPTER")

	events, _ := runTurnWithEvents(t, runtime, "latest request after seeded history")
	if len(summary.recorded()) == 0 {
		t.Fatal("progressive compactor provider was not called")
	}
	requests := main.recorded()
	if len(requests) == 0 {
		t.Fatal("main provider was not called")
	}
	modelFacing := contextText(requests[len(requests)-1].Messages)
	for _, want := range []string{
		"PROGRESSIVE_SUMMARY_ADAPTER",
		"PROD_ACTIVE_OBJECTIVE",
		"PROD_CONSTRAINT",
		"PROD_UNRESOLVED_ERROR",
		"PROD_DECISION",
		"latest request after seeded history",
		"progress-call-1",
	} {
		if !strings.Contains(modelFacing, want) {
			t.Fatalf("model-facing compacted context missing %q:\n%s", want, modelFacing)
		}
	}
	if strings.Contains(modelFacing, "PROD_ARCHIVE_ORIGIN") {
		t.Fatalf("older archived original was not removed from model-facing context:\n%s", modelFacing)
	}
	var compactedEvents int
	for _, event := range events {
		if event.Type == agent.EventContextCompacted {
			compactedEvents++
		}
	}
	if compactedEvents != 1 {
		t.Fatalf("context.compacted events = %d, want 1", compactedEvents)
	}
	// The original session JSONL records are retained; replay uses the replacement.
	loaded, err := store.Load(meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	var sawOriginal, sawCompactionRecord bool
	for _, record := range loaded.Records {
		if record.Type == "user_message" && strings.Contains(record.Content, "PROD_ACTIVE_OBJECTIVE") {
			sawOriginal = true
		}
		if record.Type == "compaction" {
			sawCompactionRecord = true
		}
	}
	if !sawOriginal || !sawCompactionRecord {
		t.Fatalf("session JSONL lost originals or compaction record: original=%v compaction=%v", sawOriginal, sawCompactionRecord)
	}
	// Original records remain available through the archive and recall tool.
	recall := recallSearch(t, runtime.Agent, "PROD_ARCHIVE_ORIGIN")
	if !hasRecallMatch(recall, "PROD_ARCHIVE_ORIGIN") {
		t.Fatalf("archived original not retrievable after compaction: %s", recall)
	}
	search, err := runtime.Archive.Search("PROD_ARCHIVE_ORIGIN", 10)
	if err != nil || len(search) == 0 {
		t.Fatalf("archive search after compaction: records=%d err=%v", len(search), err)
	}

	// Restart/resume from the persisted compaction record.
	restarted := buildSessionRuntime(t, workDir, meta.ID, store)
	restartedProvider := &integrationProvider{text: "resumed after restart"}
	restarted.Agent.Provider = restartedProvider
	_, resumedResult := runTurnWithEvents(t, restarted, "continue after restart")
	if resumedResult.Err != nil || resumedResult.Text != "resumed after restart" {
		t.Fatalf("resumed result = %+v", resumedResult)
	}
	resumedRequests := restartedProvider.recorded()
	if len(resumedRequests) == 0 {
		t.Fatal("restarted provider was not called")
	}
	resumedContext := contextText(resumedRequests[0].Messages)
	for _, want := range []string{"PROGRESSIVE_SUMMARY_ADAPTER", "continue after restart"} {
		if !strings.Contains(resumedContext, want) {
			t.Fatalf("resumed context missing %q:\n%s", want, resumedContext)
		}
	}
	if strings.Contains(resumedContext, "PROD_ARCHIVE_ORIGIN") {
		t.Fatalf("restart resurrected compacted original:\n%s", resumedContext)
	}
	if recall := recallSearch(t, restarted.Agent, "PROD_ARCHIVE_ORIGIN"); !hasRecallMatch(recall, "PROD_ARCHIVE_ORIGIN") {
		t.Fatalf("archived original not retrievable after restart: %s", recall)
	}
}

func TestProgressiveCompactionSubagentArchiveIsolation(t *testing.T) {
	workDir := t.TempDir()
	store, parentMeta := newStore(t, workDir)
	workerMeta, err := store.Create(workDir)
	if err != nil {
		t.Fatal(err)
	}
	seedProgressiveHistory(t, store, parentMeta.ID, "PARENT")
	seedProgressiveHistory(t, store, workerMeta.ID, "WORKER")

	parent := buildSessionRuntime(t, workDir, parentMeta.ID, store)
	parentMain, _ := configureProgressive(t, parent, parentMeta.ID, "parent latest request", "PARENT_SUMMARY")
	worker := buildSessionRuntime(t, workDir, workerMeta.ID, store)
	workerMain, _ := configureProgressive(t, worker, workerMeta.ID, "worker latest request", "WORKER_SUMMARY")

	runTurnWithEvents(t, parent, "parent latest request")
	runTurnWithEvents(t, worker, "worker latest request")
	if len(parentMain.recorded()) == 0 || len(workerMain.recorded()) == 0 {
		t.Fatal("main providers were not called")
	}

	parentRecall := recallSearch(t, parent.Agent, "WORKER_ARCHIVE_ORIGIN")
	if hasRecallMatch(parentRecall, "WORKER_ARCHIVE_ORIGIN") {
		t.Fatalf("parent archive leaked subagent records: %s", parentRecall)
	}
	workerRecall := recallSearch(t, worker.Agent, "PARENT_ARCHIVE_ORIGIN")
	if hasRecallMatch(workerRecall, "PARENT_ARCHIVE_ORIGIN") {
		t.Fatalf("subagent archive leaked parent records: %s", workerRecall)
	}
	if own := recallSearch(t, parent.Agent, "PARENT_ARCHIVE_ORIGIN"); !hasRecallMatch(own, "PARENT_ARCHIVE_ORIGIN") {
		t.Fatalf("parent lost its own archived original: %s", own)
	}
	if own := recallSearch(t, worker.Agent, "WORKER_ARCHIVE_ORIGIN"); !hasRecallMatch(own, "WORKER_ARCHIVE_ORIGIN") {
		t.Fatalf("worker lost its own archived original: %s", own)
	}
}
