package runtimebuild

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/tokens"
	"github.com/featheragent/featheragent/internal/usage"
)

func TestBuildMockRuntimePreservesInteractiveAndHeadlessBehavior(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "project")
	if err := os.Mkdir(work, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "config"))
	store := sessions.NewStore(filepath.Join(root, "sessions"))
	meta, err := store.Create(work)
	if err != nil {
		t.Fatal(err)
	}
	tracker, err := usage.NewTracker(usage.NewStore(filepath.Join(root, "usage.jsonl")))
	if err != nil {
		t.Fatal(err)
	}
	counter := tokens.New()
	built, err := BuildResult(work, meta.ID, false, false, store, tracker, counter)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(built.Runtime.SystemPrompt, executionCompletionPrompt) {
		t.Fatal("default execution instructions missing from runtime prompt")
	}
	if built.Runtime.Provider == nil || built.Runtime.Registry == nil || built.Runtime.Authorizer == nil {
		t.Fatal("mock runtime missing provider, registry, or authorizer")
	}
	if built.Clarifications != nil {
		t.Fatal("headless runtime unexpectedly created interaction broker")
	}
	if built.Runtime.Close == nil {
		t.Fatal("runtime cleanup callback missing")
	}
	if err := built.Runtime.Close(); err != nil {
		t.Fatalf("close runtime: %v", err)
	}
	interactive, err := BuildResult(work, meta.ID, false, true, store, tracker, counter)
	if err != nil {
		t.Fatal(err)
	}
	if interactive.Clarifications == nil {
		t.Fatal("interactive runtime missing clarification broker")
	}
	if interactive.Runtime.Close != nil {
		if err := interactive.Runtime.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBuildCandidateDoesNotMigratePersistedTodo(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "project")
	if err := os.Mkdir(work, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "config"))
	store := sessions.NewStore(filepath.Join(root, "sessions"))
	meta, err := store.Create(work)
	if err != nil {
		t.Fatal(err)
	}
	tracker, err := usage.NewTracker(usage.NewStore(filepath.Join(root, "usage.jsonl")))
	if err != nil {
		t.Fatal(err)
	}
	counter := tokens.New()
	todoDir := filepath.Join(work, ".featheragent", "todos")
	if err := os.MkdirAll(todoDir, 0700); err != nil {
		t.Fatal(err)
	}
	todoPath := filepath.Join(todoDir, meta.ID+".json")
	before := []byte(`{"revision":1,"items":[{"id":"old","content":"old state","status":"pending"}]}`)
	if err := os.WriteFile(todoPath, before, 0600); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(meta.ID, sessions.Record{Type: "todo_updated", Data: []byte(`{"revision":2,"items":[{"id":"new","content":"persisted newer","status":"pending"}]}`)}); err != nil {
		t.Fatal(err)
	}
	tracker.SetPricing(map[string]usage.Pricing{"sentinel": {InputPerMillion: 7, Known: true}})
	candidate, _, _, _, err := BuildCandidate(work, meta.ID, false, true, store, tracker, counter)
	if err != nil {
		t.Fatal(err)
	}
	if candidate.Close != nil {
		if err := candidate.Close(); err != nil {
			t.Fatal(err)
		}
	}
	after, err := os.ReadFile(todoPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("candidate migrated sidecar: %s", after)
	}
	// Tracker remains usable after candidate disposal; the builder must not own it.
	if err := tracker.RecordCall(usage.Call{SessionID: meta.ID, Model: "sentinel"}); err != nil {
		t.Fatalf("borrowed tracker unusable: %v", err)
	}
}

func TestCandidateActivationIsolatedUntilCommitAndPreservesUsage(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "project")
	if err := os.Mkdir(work, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "config"))
	store := sessions.NewStore(filepath.Join(root, "sessions"))
	meta, err := store.Create(work)
	if err != nil {
		t.Fatal(err)
	}
	tracker, err := usage.NewTracker(usage.NewStore(filepath.Join(root, "usage.jsonl")))
	if err != nil {
		t.Fatal(err)
	}
	tracker.SetSession(meta.ID)
	if err := tracker.RecordCall(usage.Call{SessionID: meta.ID, Model: "historical", InputTokens: 3, OutputTokens: 2}); err != nil {
		t.Fatal(err)
	}
	original := map[string]usage.Pricing{"sentinel": {InputPerMillion: 9, Known: true}}
	tracker.SetPricing(original)
	candidate, err := PrepareCandidate(work, meta.ID, false, true, store, tracker, tokens.New())
	if err != nil {
		t.Fatal(err)
	}
	if got := tracker.Snapshot(time.Now()).Session.TotalTokens; got != 5 {
		t.Fatalf("preparation changed usage totals: %d", got)
	}
	if err := tracker.RecordCall(usage.Call{SessionID: meta.ID, Model: "sentinel", InputTokens: 1}); err != nil {
		t.Fatal(err)
	}
	candidate.pricing = map[string]usage.Pricing{"sentinel": {InputPerMillion: 2, Known: true}}
	candidate.Activate()
	if err := tracker.RecordCall(usage.Call{SessionID: meta.ID, Model: "sentinel", InputTokens: 1}); err != nil {
		t.Fatal(err)
	}
	candidate.Close()
	if got := tracker.Snapshot(time.Now()).Session.TotalTokens; got != 7 {
		t.Fatalf("historical accounting lost: %d", got)
	}
}

func TestFailedCandidatePreparationLeavesSidecarAndTrackerUntouched(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "project")
	if err := os.Mkdir(work, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "config"))
	store := sessions.NewStore(filepath.Join(root, "sessions"))
	meta, err := store.Create(work)
	if err != nil {
		t.Fatal(err)
	}
	tracker, err := usage.NewTracker(nil)
	if err != nil {
		t.Fatal(err)
	}
	tracker.SetPricing(map[string]usage.Pricing{"keep": {InputPerMillion: 4, Known: true}})
	todoDir := filepath.Join(work, ".featheragent", "todos")
	if err := os.MkdirAll(todoDir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(todoDir, meta.ID+".json")
	before := []byte(`{"revision":1,"items":[{"id":"keep","content":"keep","status":"pending"}]}`)
	if err := os.WriteFile(path, before, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("invalid todo state"), 0600); err != nil {
		t.Fatal(err)
	}
	before = []byte("invalid todo state")
	if _, err := PrepareCandidate(work, meta.ID, false, true, store, tracker, tokens.New()); err == nil {
		t.Fatal("expected failed candidate preparation")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("failed candidate changed todo: %s", after)
	}
	if err := tracker.RecordCall(usage.Call{SessionID: meta.ID, Model: "keep", InputTokens: 1}); err != nil {
		t.Fatalf("tracker unusable after failure: %v", err)
	}
}

func TestConfiguredRuntimeRejectsMissingMainProfile(t *testing.T) {
	if _, err := ConfiguredRuntime(config.Config{}); err == nil {
		t.Fatal("expected configuration error for missing main profile")
	}
}

func TestBuildAttachesScopedProjectInstructionsAndInspector(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "project")
	if err := os.MkdirAll(filepath.Join(work, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "AGENTS.md"), []byte("root-guidance"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "src", "FEATHER.md"), []byte("nested-guidance"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "config"))
	store := sessions.NewStore(filepath.Join(root, "sessions"))
	meta, err := store.Create(work)
	if err != nil {
		t.Fatal(err)
	}
	tracker, err := usage.NewTracker(usage.NewStore(filepath.Join(root, "usage.jsonl")))
	if err != nil {
		t.Fatal(err)
	}
	built, err := BuildResult(work, meta.ID, false, false, store, tracker, tokens.New())
	if err != nil {
		t.Fatal(err)
	}
	defer built.Runtime.Close()
	if built.Runtime.RefreshInstructions == nil || built.Runtime.ResetInstructions == nil {
		t.Fatal("instruction lifecycle is not attached to runtime")
	}
	tool, ok := built.Runtime.Registry.Get("project_instructions")
	if !ok {
		t.Fatal("instruction inspector tool is not registered")
	}
	content, files, changed, err := built.Runtime.RefreshInstructions(".")
	if err != nil || !strings.Contains(content, "root-guidance") || strings.Contains(content, "nested-guidance") || len(files) != 1 {
		t.Fatalf("root scope = %q %v %v", content, files, err)
	}
	content, files, changed, err = built.Runtime.RefreshInstructions(filepath.Join(work, "src", "file.go"))
	if err != nil || !changed || !strings.Contains(content, "nested-guidance") || len(files) != 2 {
		t.Fatalf("nested scope = %q %v %v", content, files, err)
	}
	output, err := tool.Execute(t.Context(), []byte(`{}`))
	if err != nil || !strings.Contains(output, "src/FEATHER.md") {
		t.Fatalf("inspector output %q, %v", output, err)
	}
	built.Runtime.ResetInstructions()
	content, _, _, err = built.Runtime.RefreshInstructions(".")
	if err != nil || strings.Contains(content, "nested-guidance") {
		t.Fatalf("nested guidance leaked across turns: %q %v", content, err)
	}
}
