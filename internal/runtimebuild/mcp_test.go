package runtimebuild

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/tokens"
	"github.com/featheragent/featheragent/internal/usage"
)

func TestBuildDoesNotListMCPIntegrationsInOrdinaryPrompt(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "project")
	integrationDir := filepath.Join(work, ".featheragent", "integrations")
	if err := os.MkdirAll(integrationDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(integrationDir, "issue7hidden.yaml"), []byte("description: ISSUE7_UNIQUE_DESCRIPTION\ntransport: http\nurl: https://127.0.0.1:1/mcp\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	configHome := filepath.Join(root, "config")
	t.Setenv("FEATHERAGENT_CONFIG_HOME", configHome)
	t.Setenv("ISSUE7_PROVIDER_KEY", "test-key")
	globalDir := filepath.Join(configHome, "featheragent")
	if err := os.MkdirAll(globalDir, 0o700); err != nil {
		t.Fatal(err)
	}
	configYAML := `providers:
  local:
    base_url: http://127.0.0.1:1/v1
    api_key_env: ISSUE7_PROVIDER_KEY
models:
  main: main
subagents:
  main:
    model: test-model
    description: Test main profile
    provider: local
permissions:
  mode: plan
`
	if err := os.WriteFile(filepath.Join(globalDir, "config.yaml"), []byte(configYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	store := sessions.NewStore(filepath.Join(root, "sessions"))
	meta, err := store.Create(work)
	if err != nil {
		t.Fatal(err)
	}
	tracker, err := usage.NewTracker(usage.NewStore(filepath.Join(root, "usage.jsonl")))
	if err != nil {
		t.Fatal(err)
	}
	built, _, _, _, err := Build(work, meta.ID, true, false, store, tracker, tokens.New())
	if err != nil {
		t.Fatalf("build live runtime: %v", err)
	}
	t.Cleanup(func() { _ = built.Close() })
	if strings.Contains(built.SystemPrompt, "issue7hidden") || strings.Contains(built.SystemPrompt, "ISSUE7_UNIQUE_DESCRIPTION") {
		t.Fatalf("ordinary system prompt listed MCP integration: %q", built.SystemPrompt)
	}
	tool, ok := built.Registry.Get("load_tool")
	if !ok {
		t.Fatal("load_tool missing from live registry")
	}
	output, err := tool.Execute(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("explicit MCP discovery failed: %v", err)
	}
	if !strings.Contains(output, "issue7hidden") || !strings.Contains(output, "ISSUE7_UNIQUE_DESCRIPTION") {
		t.Fatalf("explicit MCP discovery output = %q", output)
	}
}
