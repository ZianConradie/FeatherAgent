package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
)

func TestMemoryReadsMissingFileAsEmptyAndRoundTripsWrites(t *testing.T) {
	root := t.TempDir()
	fs, err := NewFileSystem(root)
	if err != nil {
		t.Fatal(err)
	}
	tool := &MemoryTool{FS: fs}
	var artifact struct {
		Content string `json:"content"`
	}
	output, err := tool.ExecuteWithEvents(context.Background(), json.RawMessage(`{"action":"read"}`), func(event agent.ToolEvent) bool {
		if event.Type == agent.EventToolArtifact {
			if err := json.Unmarshal(event.Data, &artifact); err != nil {
				t.Fatal(err)
			}
		}
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output, "bytes: 0") || strings.Contains(output, "error") {
		t.Fatalf("missing memory read = %q", output)
	}
	if artifact.Content != "(project memory is empty)" {
		t.Fatalf("missing memory artifact = %q", artifact.Content)
	}

	if _, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"write","content":"first"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"append","content":"second\n"}`)); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, ".featheragent", "MEMORY.md")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "first\nsecond\n" {
		t.Fatalf("memory file = %q", data)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("memory permissions = %v", info.Mode())
	}
	output, err = tool.Execute(context.Background(), json.RawMessage(`{"action":"read"}`))
	if err != nil || !strings.Contains(output, "first\nsecond") {
		t.Fatalf("memory read = %q, %v", output, err)
	}
}

func TestMemoryRejectsInvalidInputAndHonorsCancellation(t *testing.T) {
	fs, err := NewFileSystem(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tool := &MemoryTool{FS: fs}
	if _, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"delete"}`)); err == nil {
		t.Fatal("unknown memory action was accepted")
	}
	if _, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"write","content":"bad\u0000value"}`)); err == nil {
		t.Fatal("NUL memory content was accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := tool.Execute(ctx, json.RawMessage(`{"action":"read"}`)); err == nil {
		t.Fatal("cancelled memory read succeeded")
	}
}
