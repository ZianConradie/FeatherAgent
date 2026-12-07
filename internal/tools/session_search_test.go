package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/featheragent/featheragent/internal/sessions"
)

func TestSessionSearchToolScopesAndBoundsOutput(t *testing.T) {
	store := sessions.NewStore(t.TempDir())
	project := t.TempDir()
	metadata, err := store.Create(project)
	if err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{"first needle", "ordinary message", "last needle"} {
		if err := store.Append(metadata.ID, sessions.Record{Type: "user_message", Content: content}); err != nil {
			t.Fatal(err)
		}
	}
	tool := &SessionSearchTool{Store: store, CurrentSession: metadata.ID, ProjectDir: project}
	args, _ := json.Marshal(map[string]any{"query": "needle", "scope": "current", "limit": 1})
	out, err := tool.Execute(context.Background(), args)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "matches: 1") || strings.Count(out, "first needle") != 1 || strings.Contains(out, "last needle") {
		t.Fatalf("bounded output = %q", out)
	}

	loaded, err := store.Load(metadata.ID)
	if err != nil {
		t.Fatal(err)
	}
	args, _ = json.Marshal(map[string]any{"scope": "current", "around_message_id": loaded.Records[1].ID, "window": 1})
	out, err = tool.Execute(context.Background(), args)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "first needle") || !strings.Contains(out, "ordinary message") || !strings.Contains(out, "last needle") {
		t.Fatalf("around output = %q", out)
	}

	args, _ = json.Marshal(map[string]any{"query": "absent"})
	out, err = tool.Execute(context.Background(), args)
	if err != nil || out != "no session matches" {
		t.Fatalf("empty output = %q err=%v", out, err)
	}
	if _, err := tool.Execute(context.Background(), json.RawMessage(`{}`)); err == nil {
		t.Fatal("empty query was accepted")
	}
}

func TestSessionSearchToolRequiresProjectDirectory(t *testing.T) {
	store := sessions.NewStore(t.TempDir())
	metadata, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tool := &SessionSearchTool{Store: store, CurrentSession: metadata.ID}
	if _, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"anything"}`)); err == nil {
		t.Fatal("project scope without a directory was accepted")
	}
}
