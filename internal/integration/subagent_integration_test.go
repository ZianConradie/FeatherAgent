package integration

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/permissions"
	"github.com/featheragent/featheragent/internal/runtimebuild"
	"github.com/featheragent/featheragent/internal/tokens"
	"github.com/featheragent/featheragent/internal/tools"
	"github.com/featheragent/featheragent/internal/usage"
)

// TestSubagentRequestAssemblyAndArchiveIsolation checks the subagent
// construction path: its provider requests pass through a session-scoped
// Context Engine, and its archive cannot see parent records (nor the reverse).
func TestSubagentRequestAssemblyAndArchiveIsolation(t *testing.T) {
	workDir := t.TempDir()
	store, parentMeta := newStore(t, workDir)
	parent := buildSessionRuntime(t, workDir, parentMeta.ID, store)
	parent.RecordUserMessage("PARENT-PRIVATE-MARKER")

	const parentQuery = "PARENT-PRIVATE-MARKER"
	if result := recallSearch(t, parent.Agent, parentQuery); !strings.Contains(result, parentQuery) {
		t.Fatalf("parent did not recall its own record: %s", result)
	}

	_, filesystem, process, err := tools.NewSystemRegistry(workDir)
	if err != nil {
		t.Fatalf("system registry: %v", err)
	}
	cfg := config.Config{
		Providers: map[string]config.Provider{
			"fake": {BaseURL: "http://127.0.0.1:1/v1"},
		},
		Subagents: map[string]config.Subagent{
			"worker": {Provider: "fake", Model: "fake-model", Description: "test worker"},
		},
		Models:              map[string]string{"main": "worker"},
		SubagentConcurrency: 1,
	}
	tracker, err := usage.NewTracker(nil)
	if err != nil {
		t.Fatalf("usage tracker: %v", err)
	}
	counter := tokens.New()
	manager := runtimebuild.BuildSubagentManager(cfg, workDir, parentMeta.ID, false, store, tracker, counter, nil, filesystem, process, permissions.New(permissions.ModeBypass), nil, nil)
	if manager == nil {
		t.Fatal("subagent manager was not constructed")
	}
	defer manager.Close()

	worker, err := manager.Delegate("worker", "stand down", "")
	if err != nil {
		t.Fatalf("delegate: %v", err)
	}

	workerRecall, ok := worker.Runtime.Registry.Get("recall")
	if !ok {
		t.Fatal("worker recall tool is not registered")
	}
	workerTool, ok := workerRecall.(*tools.RecallTool)
	if !ok {
		t.Fatalf("unexpected worker recall type %T", workerRecall)
	}
	if workerTool.ArchiveSession == nil {
		t.Fatal("worker recall has no archive")
	}
	if workerTool.ArchiveSession.SessionID == parentMeta.ID {
		t.Fatalf("worker shares the parent archive instance: %q", workerTool.ArchiveSession.SessionID)
	}

	// The worker archive cannot see parent records.
	result, err := workerRecall.Execute(context.Background(), json.RawMessage(`{"action":"search","query":"PARENT-PRIVATE-MARKER","limit":5}`))
	if err != nil {
		t.Fatalf("worker recall: %v", err)
	}
	if hasRecallMatch(result, parentQuery) {
		t.Fatalf("subagent archive leaked parent records: %s", result)
	}

	// And the parent archive cannot see worker records.
	const workerMarker = "WORKER-PRIVATE-MARKER"
	if _, err := workerTool.ArchiveSession.AddUserMessage(workerMarker, ""); err != nil {
		t.Fatalf("worker archive write: %v", err)
	}
	if result := recallSearch(t, parent.Agent, workerMarker); hasRecallMatch(result, workerMarker) {
		t.Fatalf("parent archive leaked subagent records: %s", result)
	}

	// The executable registry, not the assembler, advertises tools. The
	// subagent request pipeline must therefore pass the registry's specs
	// through untouched, with recall present exactly once and executable.
	registrySpecs := worker.Runtime.Registry.Specs()
	recallCount := 0
	for _, spec := range registrySpecs {
		if spec.Name == "recall" {
			recallCount++
			tool, ok := worker.Runtime.Registry.Get("recall")
			if !ok {
				t.Fatal("advertised recall tool is not registered")
			}
			if _, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"list","limit":1}`)); err != nil {
				t.Fatalf("worker recall tool is not executable: %v", err)
			}
		}
	}
	if recallCount != 1 {
		t.Fatalf("subagent advertised recall %d times, want exactly once", recallCount)
	}
	if _, ok := worker.Runtime.Registry.Get("read_file"); !ok {
		t.Fatal("subagent lost an existing restricted tool")
	}

	// Every subagent provider request must pass through its own Context Engine.
	if worker.Runtime.Assembler == nil {
		t.Fatal("subagent runtime has no request assembler")
	}
	original := agent.Request{
		Model:           "fake-model",
		Effort:          "low",
		Messages:        []agent.Message{{Role: "user", Content: "hello"}},
		Tools:           registrySpecs,
		MaxOutputTokens: 123,
	}
	assembled, err := worker.Runtime.Assembler.AssembleRequest(context.Background(), original)
	if err != nil {
		t.Fatalf("assemble subagent request: %v", err)
	}
	if assembled.Model != original.Model || assembled.Effort != original.Effort || assembled.MaxOutputTokens != original.MaxOutputTokens {
		t.Fatal("assembler changed provider settings")
	}
	if len(assembled.Messages) != 1 || assembled.Messages[0].Content != "hello" {
		t.Fatal("assembler changed messages")
	}
	if len(assembled.Tools) != len(registrySpecs) {
		t.Fatalf("assembler rewrote the registry tool list: got %d want %d", len(assembled.Tools), len(registrySpecs))
	}
	for i, spec := range assembled.Tools {
		if spec.Name != registrySpecs[i].Name || string(spec.Parameters) != string(registrySpecs[i].Parameters) {
			t.Fatalf("assembler rewrote tool %q", spec.Name)
		}
	}
}
