package sessions

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
)

func TestLoadPageOverFiftyThousandRecordsBounded(t *testing.T) {
	root, work := t.TempDir(), t.TempDir()
	store := NewStore(root)
	meta, err := store.Create(work)
	if err != nil {
		t.Fatal(err)
	}
	const total = 50050
	f, err := os.Create(filepath.Join(root, meta.ID, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < total; i++ {
		fmt.Fprintf(f, `{"id":"r-%d","type":"user_message","content":"message-%d"}`+"\n", i, i)
	}
	f.Close()
	page, err := store.LoadPage(meta.ID, 50000, 50)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != total || len(page.Records) != 50 || page.Records[0].Content != "message-50000" || page.HasMore {
		t.Fatalf("page total=%d count=%d first=%q more=%v", page.Total, len(page.Records), page.Records[0].Content, page.HasMore)
	}
}

func TestCreateListAppendLoadAndRecoverTrailingRecord(t *testing.T) {
	root, workDir := t.TempDir(), t.TempDir()
	store := NewStore(root)
	metadata, err := store.Create(workDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(metadata.ID) != 32 || metadata.WorkingDir != workDir {
		t.Fatalf("metadata = %+v", metadata)
	}
	second, err := store.Create(workDir)
	if err != nil {
		t.Fatal(err)
	}
	if metadata.ID == second.ID {
		t.Fatal("session IDs are not unique")
	}
	if err := store.Append(metadata.ID, Record{Type: "user_message", Content: "question"}); err != nil {
		t.Fatal(err)
	}
	calls := []agent.ToolCall{{ID: "call-1", Name: "echo", Arguments: json.RawMessage(`{"text":"hi"}`)}, {ID: "call-2", Name: "read", Arguments: json.RawMessage(`{}`)}}
	if err := store.Append(metadata.ID, Record{Type: "assistant_delta", Content: "working "}); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(metadata.ID, Record{Type: "tool_calls", Content: "working ", Calls: calls}); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(metadata.ID, Record{Type: "tool_result", ToolCallID: "call-1", Output: "hello"}); err != nil {
		t.Fatal(err)
	}
	tail, err := os.OpenFile(filepath.Join(root, metadata.ID, "events.jsonl"), os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tail.Write([]byte(`{"type":"unfinished"`)); err != nil {
		t.Fatal(err)
	}
	if err := tail.Close(); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load(metadata.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Records) != 4 || len(loaded.Messages) != 4 {
		t.Fatalf("loaded records/messages = %d/%d: %+v", len(loaded.Records), len(loaded.Messages), loaded.Messages)
	}
	if loaded.Messages[1].Role != "assistant" || len(loaded.Messages[1].ToolCalls) != 2 || loaded.Messages[1].Content != "working " {
		t.Fatalf("replayed assistant = %+v", loaded.Messages[1])
	}
	if loaded.Messages[2].ToolCallID != "call-1" || loaded.Messages[3].ToolCallID != "call-2" || !strings.Contains(loaded.Messages[3].Content, "interrupted") {
		t.Fatalf("replayed tool results = %+v", loaded.Messages[2:])
	}
	if err := store.Append(metadata.ID, Record{Type: "turn_completed"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, metadata.ID, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "unfinished") || !strings.Contains(string(data), `"type":"turn_completed"`) || !strings.HasSuffix(string(data), "\n") {
		t.Fatalf("append did not repair incomplete tail: %s", data)
	}
	listed, err := store.List()
	if err != nil || len(listed) != 2 || (listed[0].ID != metadata.ID && listed[1].ID != metadata.ID) || (listed[0].ID != second.ID && listed[1].ID != second.ID) {
		t.Fatalf("List() = %+v, %v", listed, err)
	}
}

func TestAppendRejectsMalformedCompleteRecord(t *testing.T) {
	store := NewStore(t.TempDir())
	metadata, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store.Root, metadata.ID, "events.jsonl")
	if err := os.WriteFile(path, []byte("not json\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(metadata.ID, Record{Type: "user_message"}); err == nil {
		t.Fatal("append accepted malformed complete record")
	}
}
