package integration

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/compaction"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/permissions"
	"github.com/featheragent/featheragent/internal/runtimebuild"
	"github.com/featheragent/featheragent/internal/subagents"
	"github.com/featheragent/featheragent/internal/tokens"
	"github.com/featheragent/featheragent/internal/tools"
	"github.com/featheragent/featheragent/internal/usage"
)

func progressiveWorkerHistory(prefix string) []agent.Message {
	filler := strings.Repeat("background context with enough length to consume tokens ", 6)
	call := agent.ToolCall{ID: prefix + "-call-1", Name: "read_file", Arguments: json.RawMessage(`{"path":"secret.txt"}`)}
	return []agent.Message{
		{Role: "user", Content: prefix + "_ACTIVE_OBJECTIVE: keep the exported API stable. " + filler},
		{Role: "assistant", Content: "I will inspect the package first. " + filler},
		{Role: "user", Content: prefix + "_CONSTRAINT: must not break existing callers. " + filler},
		{Role: "assistant", Content: "Understood. " + filler},
		{Role: "assistant", ToolCalls: []agent.ToolCall{call}},
		{Role: "tool", ToolCallID: call.ID, Content: "tool error: " + prefix + "_UNRESOLVED_ERROR permission denied. " + filler},
		{Role: "user", Content: prefix + "_DECISION: we decided to keep the public API stable using an adapter. " + filler},
		{Role: "assistant", Content: "Recorded the decision. " + filler},
		{Role: "user", Content: "Older background question. " + filler},
		{Role: "assistant", Content: prefix + "_ARCHIVE_ORIGIN original older answer. " + filler},
		{Role: "user", Content: "More background exploration. " + filler},
		{Role: "assistant", Content: "More background findings. " + filler},
		{Role: "user", Content: "Recent check before the latest request. " + filler},
		{Role: "assistant", Content: "Recent check complete. " + filler},
	}
}

// TestProgressiveCompactionThroughSubagentManager drives progressive
// compaction through runtimebuild.BuildSubagentManager and the real Worker
// runtime, verifying the subagent's own archive is used before replacement.
func TestProgressiveCompactionThroughSubagentManager(t *testing.T) {
	workDir := t.TempDir()
	store, parentMeta := newStore(t, workDir)
	parent := buildSessionRuntime(t, workDir, parentMeta.ID, store)

	_, filesystem, process, err := tools.NewSystemRegistry(workDir)
	if err != nil {
		t.Fatalf("system registry: %v", err)
	}
	cfg := config.Config{
		Providers: map[string]config.Provider{
			"fake": {BaseURL: "http://127.0.0.1:1/v1"},
		},
		Subagents: map[string]config.Subagent{
			"worker": {Provider: "fake", Model: "fake-model", Description: "test worker", ContextWindow: 1600},
		},
		Models:              map[string]string{"main": "worker"},
		SubagentConcurrency: 1,
	}
	tracker, err := usage.NewTracker(nil)
	if err != nil {
		t.Fatalf("usage tracker: %v", err)
	}
	manager := runtimebuild.BuildSubagentManager(cfg, workDir, parentMeta.ID, false, store, tracker, tokens.New(), nil, filesystem, process, permissions.New(permissions.ModeBypass), nil, nil)
	if manager == nil {
		t.Fatal("subagent manager was not constructed")
	}
	defer manager.Close()

	var mainProvider, summaryProvider *integrationProvider
	manager.SetWorkerHandler(func(worker *subagents.Worker) {
		worker.Runtime.History = progressiveWorkerHistory("WORKER")
		worker.Runtime.ContextWindow = 1600
		worker.Runtime.CompactAt = 0.5
		worker.Runtime.KeepRecent = 3
		mainProvider = &integrationProvider{text: "worker completed"}
		summaryProvider = &integrationProvider{text: "WORKER_SUMMARY_ADAPTER"}
		worker.Runtime.Provider = mainProvider
		worker.Runtime.Compactor = &compaction.Compactor{Provider: summaryProvider, Model: "mock", KeepRecent: 3}
	})

	task := strings.Repeat("worker latest request with enough detail to cross the compaction threshold ", 6)
	worker, err := manager.Delegate("worker", task, "")
	if err != nil {
		t.Fatalf("delegate: %v", err)
	}
	<-worker.DoneChan()
	if result := worker.Result(); result.Err != nil || result.Text != "worker completed" {
		t.Fatalf("worker result = %+v", result)
	}
	if len(summaryProvider.recorded()) == 0 {
		t.Fatal("subagent progressive compactor was not called")
	}
	requests := mainProvider.recorded()
	if len(requests) == 0 {
		t.Fatal("subagent main provider was not called")
	}
	modelFacing := contextText(requests[len(requests)-1].Messages)
	for _, want := range []string{
		"WORKER_SUMMARY_ADAPTER",
		"WORKER_ACTIVE_OBJECTIVE",
		"WORKER_CONSTRAINT",
		"WORKER_UNRESOLVED_ERROR",
		"WORKER_DECISION",
		"WORKER-call-1",
	} {
		if !strings.Contains(modelFacing, want) {
			t.Fatalf("subagent model-facing context missing %q:\n%s", want, modelFacing)
		}
	}
	if strings.Contains(modelFacing, "WORKER_ARCHIVE_ORIGIN") {
		t.Fatalf("subagent archived original leaked into model-facing context:\n%s", modelFacing)
	}
	if recall := recallSearch(t, worker.Runtime, "WORKER_ARCHIVE_ORIGIN"); !hasRecallMatch(recall, "WORKER_ARCHIVE_ORIGIN") {
		t.Fatalf("subagent archived original not retrievable after compaction: %s", recall)
	}
	// The subagent's archive must remain isolated from the parent session.
	if parentRecall := recallSearch(t, parent.Agent, "WORKER_ARCHIVE_ORIGIN"); hasRecallMatch(parentRecall, "WORKER_ARCHIVE_ORIGIN") {
		t.Fatalf("parent archive leaked subagent records: %s", parentRecall)
	}
}
