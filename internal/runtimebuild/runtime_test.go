package runtimebuild

import (
	"os"
	"path/filepath"
	"testing"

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

func TestConfiguredRuntimeRejectsMissingMainProfile(t *testing.T) {
	if _, err := ConfiguredRuntime(config.Config{}); err == nil {
		t.Fatal("expected configuration error for missing main profile")
	}
}
