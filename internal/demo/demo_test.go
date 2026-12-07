package demo

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
)

func TestDemoRuntimeProducesOnlyScriptedCalls(t *testing.T) {
	runtime, err := NewRuntime()
	if err != nil {
		t.Fatal(err)
	}
	wantTools := []string{"terminal", "read_file", "edit_file", "write_file", "todo"}
	gotTools := make([]string, 0, len(wantTools))
	for _, spec := range runtime.Registry.Specs() {
		gotTools = append(gotTools, spec.Name)
	}
	for _, name := range wantTools {
		if _, ok := runtime.Registry.Get(name); !ok {
			t.Fatalf("missing demo tool %q", name)
		}
	}
	if len(gotTools) != len(wantTools) {
		t.Fatalf("registered tools = %v", gotTools)
	}

	var calls []string
	events, result := runtime.Run(context.Background(), Prompt)
	for event := range events {
		if event.Type == agent.EventToolCalls {
			for _, call := range event.Calls {
				calls = append(calls, call.Name)
			}
		}
	}
	if got := <-result; got.Err != nil {
		t.Fatal(got.Err)
	}
	wantCalls := make([]string, len(workflow))
	for i, step := range workflow {
		wantCalls[i] = step.tool
	}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Fatalf("tool call sequence = %v, want %v", calls, wantCalls)
	}
}

func TestDemoToolsEmitExpectedArtifactsWithoutTouchingFiles(t *testing.T) {
	root := t.TempDir()
	marker := filepath.Join(root, "sentinel")
	if err := os.WriteFile(marker, []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		args string
		kind agent.EventType
		want string
	}{
		{"terminal", `{"command":"echo demo"}`, agent.EventToolOutput, "\x1b[32mPASS\x1b[0m"},
		{"read_file", `{"path":"demo/src/main.go"}`, agent.EventToolArtifact, "package main"},
		{"edit_file", `{"path":"demo/src/main.go"}`, agent.EventToolArtifact, "@@ -1,3 +1,4 @@"},
		{"write_file", `{"path":"demo/tests/demo_test.go","content":"package demo"}`, agent.EventToolArtifact, "+++ b/demo/tests/demo_test.go"},
		{"todo", `{"todos":[{"id":"demo-1","content":"Review pane rendering","status":"in_progress"}]}`, agent.EventToolArtifact, "Review pane rendering"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			var emitted []agent.ToolEvent
			output, err := (demoTool{name: test.name}).ExecuteWithEvents(context.Background(), json.RawMessage(test.args), func(event agent.ToolEvent) bool {
				emitted = append(emitted, event)
				return true
			})
			if err != nil {
				t.Fatal(err)
			}
			if output == "" {
				t.Fatal("empty scripted output")
			}
			found := false
			for _, event := range emitted {
				if event.Type == test.kind && (strings.Contains(event.Output, test.want) || string(event.Data) != "" && containsArtifact(event.Data, test.want)) {
					found = true
				}
			}
			if !found {
				t.Fatalf("events = %+v, want %q in %s", emitted, test.want, test.kind)
			}
		})
	}
	after, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(names(before), names(after)) {
		t.Fatalf("demo tool changed filesystem entries: before=%v after=%v", names(before), names(after))
	}
	content, err := os.ReadFile(marker)
	if err != nil || string(content) != "unchanged" {
		t.Fatalf("sentinel changed: %q, %v", content, err)
	}
}

func TestDemoToolHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	started := time.Now()
	_, err := (demoTool{name: "terminal"}).ExecuteWithEvents(ctx, json.RawMessage(`{"command":"no-op"}`), nil)
	if err == nil || time.Since(started) > 100*time.Millisecond {
		t.Fatalf("cancelled demo tool returned %v after %s", err, time.Since(started))
	}
}

func containsArtifact(data json.RawMessage, want string) bool {
	var artifact map[string]string
	return json.Unmarshal(data, &artifact) == nil && (strings.Contains(artifact["content"], want) || strings.Contains(artifact["diff"], want))
}

func names(entries []os.DirEntry) []string {
	out := make([]string, len(entries))
	for i, entry := range entries {
		out[i] = entry.Name()
	}
	return out
}
