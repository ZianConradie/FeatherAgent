package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/tools"
)

// scriptProvider serves one pre-planned round of tool calls per provider
// request, ending on a text-only round.
type scriptProvider struct {
	mu    sync.Mutex
	round int
	steps [][]agent.StreamEvent
}

func (p *scriptProvider) Stream(_ context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.mu.Lock()
	idx := p.round
	p.round++
	p.mu.Unlock()
	var events []agent.StreamEvent
	if idx < len(p.steps) {
		events = p.steps[idx]
	}
	out := make(chan agent.StreamEvent, len(events)+1)
	errs := make(chan error, 1)
	for _, event := range events {
		out <- event
	}
	close(out)
	close(errs)
	return out, errs
}

func toolStep(id, name, args string) []agent.StreamEvent {
	return []agent.StreamEvent{
		{ToolCall: &agent.ToolCall{ID: id, Name: name, Arguments: json.RawMessage(args)}},
		{Finish: true},
	}
}

// TestReadFileRereadsAfterEditsAreNotToolLoops is the live-session regression:
// read_file is called repeatedly with identical arguments on a file that
// changes between the calls, so the rereads are legitimate and must run to
// completion instead of tripping repeated-call protection.
func TestReadFileRereadsAfterEditsAreNotToolLoops(t *testing.T) {
	root := t.TempDir()
	fs, err := tools.NewFileSystem(root)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "note.txt")
	if err := os.WriteFile(path, []byte("v0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	registry, err := agent.NewRegistry(&tools.ReadFileTool{FS: fs}, &tools.EditFileTool{FS: fs})
	if err != nil {
		t.Fatal(err)
	}
	// Every read uses byte-identical arguments; the interleaved edits change
	// the file each time, so each read observes new content.
	const readArgs = `{"path":"note.txt"}`
	provider := &scriptProvider{steps: [][]agent.StreamEvent{
		toolStep("read-1", "read_file", readArgs),
		toolStep("edit-1", "edit_file", `{"path":"note.txt","old_string":"v0","new_string":"v1"}`),
		toolStep("read-2", "read_file", readArgs),
		toolStep("edit-2", "edit_file", `{"path":"note.txt","old_string":"v1","new_string":"v2"}`),
		toolStep("read-3", "read_file", readArgs),
		toolStep("edit-3", "edit_file", `{"path":"note.txt","old_string":"v2","new_string":"v3"}`),
		toolStep("read-4", "read_file", readArgs),
		{{TextDelta: "done"}, {Finish: true}},
	}}
	runtime := &agent.Runtime{Provider: provider, Registry: registry}
	events, results := runtime.Run(context.Background(), "edit and reread the file")
	var got []agent.Event
	for event := range events {
		got = append(got, event)
	}
	result := <-results
	if result.Err != nil {
		t.Fatalf("turn failed after rereads of a changed file: %v", result.Err)
	}
	if result.Text != "done" {
		t.Fatalf("turn text = %q, want %q", result.Text, "done")
	}
	reads, edits := 0, 0
	for _, event := range got {
		if event.Type != agent.EventToolCompleted {
			continue
		}
		switch event.ToolName {
		case "read_file":
			reads++
		case "edit_file":
			edits++
		}
	}
	if reads != 4 || edits != 3 {
		t.Fatalf("completed calls = %d reads, %d edits; want 4 reads, 3 edits", reads, edits)
	}
}

// TestStatefulToolCallsStillStopWhenStateIsUnchanged keeps loop protection for
// tools that report call identity: identical calls observing the same state
// are still stopped before the fourth execution.
func TestStatefulToolCallsStillStopWhenStateIsUnchanged(t *testing.T) {
	order := []string{}
	call := func() *agent.ToolCall {
		return &agent.ToolCall{ID: "same", Name: "again", Arguments: json.RawMessage(`{"x":1}`)}
	}
	provider := &scriptProvider{steps: [][]agent.StreamEvent{
		{{ToolCall: call()}, {Finish: true}},
		{{ToolCall: call()}, {Finish: true}},
		{{ToolCall: call()}, {Finish: true}},
		{{ToolCall: call()}, {Finish: true}},
		{{ToolCall: call()}, {Finish: true}},
		{{ToolCall: call()}, {Finish: true}},
		{{ToolCall: call()}, {Finish: true}},
		{{TextDelta: "done"}, {Finish: true}},
	}}
	registry, err := agent.NewRegistry(statefulTool{name: "again", order: &order, identity: "unchanged"})
	if err != nil {
		t.Fatal(err)
	}
	runtime := &agent.Runtime{Provider: provider, Registry: registry}
	events, results := runtime.Run(context.Background(), "loop")
	var got []agent.Event
	for event := range events {
		got = append(got, event)
	}
	result := <-results
	if result.Err == nil || !strings.Contains(result.Err.Error(), "repeated tool-call recovery limit") {
		t.Fatalf("result = %+v", result)
	}
	if len(order) != 3 {
		t.Fatalf("tool executions = %v, want exactly three before the stop", order)
	}
}

func TestAlternatingCallsWithoutProgressStop(t *testing.T) {
	order := []string{}
	mk := func(name string) *agent.ToolCall {
		return &agent.ToolCall{ID: name, Name: name, Arguments: json.RawMessage(`{}`)}
	}
	var steps [][]agent.StreamEvent
	for i := 0; i < 11; i++ {
		name := "alpha"
		if i%2 == 1 {
			name = "beta"
		}
		steps = append(steps, []agent.StreamEvent{{ToolCall: mk(name)}, {Finish: true}})
	}
	steps = append(steps, []agent.StreamEvent{{TextDelta: "done"}, {Finish: true}})
	registry, err := agent.NewRegistry(statefulTool{name: "alpha", order: &order, identity: "same"}, statefulTool{name: "beta", order: &order, identity: "same"})
	if err != nil {
		t.Fatal(err)
	}
	events, results := (&agent.Runtime{Provider: &scriptProvider{steps: steps}, Registry: registry}).Run(context.Background(), "loop")
	for range events {
	}
	result := <-results
	if result.Err == nil || !strings.Contains(result.Err.Error(), "repeated tool-call recovery limit") {
		t.Fatalf("result = %+v", result)
	}
	if len(order) != 6 {
		t.Fatalf("executions = %d, want six", len(order))
	}
}

func TestTerminalRepeatedAfterSourceChangesSucceeds(t *testing.T) {
	root := t.TempDir()
	manager := tools.NewProcessManager()
	defer manager.Close()
	terminal := &tools.TerminalTool{WorkDir: root, Manager: manager, Enabled: true}
	registry, err := agent.NewRegistry(terminal, sourceChangeTool{root: root})
	if err != nil {
		t.Fatal(err)
	}
	command := "cat source.txt"
	if runtime.GOOS == "windows" {
		command = "Get-Content source.txt -Raw"
	}
	encoded, _ := json.Marshal(map[string]string{"command": command})
	args := string(encoded)
	if err := os.WriteFile(filepath.Join(root, "source.txt"), []byte("v0"), 0600); err != nil {
		t.Fatal(err)
	}
	var steps [][]agent.StreamEvent
	for i := 0; i < 4; i++ {
		if i > 0 {
			steps = append(steps, toolStep(fmt.Sprintf("edit-%d", i), "change_source", fmt.Sprintf(`{"version":%d}`, i)))
		}
		steps = append(steps, toolStep(fmt.Sprintf("run-%d", i), "terminal", args))
	}
	steps = append(steps, []agent.StreamEvent{{TextDelta: "done"}, {Finish: true}})
	events, results := (&agent.Runtime{Provider: &scriptProvider{steps: steps}, Registry: registry}).Run(context.Background(), "run after edits")
	var completed int
	for e := range events {
		if e.Type == agent.EventToolCompleted && e.ToolName == "terminal" {
			completed++
		}
	}
	result := <-results
	if result.Err != nil || completed != 4 {
		t.Fatalf("result=%+v terminal completions=%d", result, completed)
	}
}

func mustFS(t *testing.T, root string) *tools.FileSystem {
	t.Helper()
	fs, err := tools.NewFileSystem(root)
	if err != nil {
		t.Fatal(err)
	}
	return fs
}

func TestTerminalIdenticalCallWithoutProgressStops(t *testing.T) {
	root := t.TempDir()
	manager := tools.NewProcessManager()
	defer manager.Close()
	registry, err := agent.NewRegistry(&tools.TerminalTool{WorkDir: root, Manager: manager, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	var steps [][]agent.StreamEvent
	command := "true"
	if runtime.GOOS == "windows" {
		command = "Write-Output ok"
	}
	args, _ := json.Marshal(map[string]string{"command": command})
	for i := 0; i < 7; i++ {
		steps = append(steps, toolStep(fmt.Sprintf("run-%d", i), "terminal", string(args)))
	}
	steps = append(steps, []agent.StreamEvent{{TextDelta: "done"}, {Finish: true}})
	events, results := (&agent.Runtime{Provider: &scriptProvider{steps: steps}, Registry: registry}).Run(context.Background(), "loop")
	completed := 0
	for e := range events {
		if e.Type == agent.EventToolCompleted && e.ToolName == "terminal" {
			completed++
		}
	}
	result := <-results
	if result.Err == nil || !strings.Contains(result.Err.Error(), "repeated tool-call recovery limit") || completed != 3 {
		t.Fatalf("result=%+v terminal completions=%d", result, completed)
	}
}

type sourceChangeTool struct{ root string }

func (t sourceChangeTool) ProgressKeys(json.RawMessage) []string {
	return []string{"dir:" + t.root}
}

func (t sourceChangeTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{Name: "change_source", Parameters: json.RawMessage(`{"type":"object"}`)}
}
func (t sourceChangeTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	var v struct {
		Version int `json:"version"`
	}
	_ = json.Unmarshal(args, &v)
	return "", os.WriteFile(filepath.Join(t.root, "source.txt"), []byte(fmt.Sprintf("v%d", v.Version)), 0600)
}

// statefulTool reports a fixed call identity, modelling a tool whose external
// state never changes.
type statefulTool struct {
	name     string
	order    *[]string
	identity string
}

func (t statefulTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{Name: t.name, Parameters: json.RawMessage(`{"type":"object"}`)}
}

func (t statefulTool) Execute(_ context.Context, _ json.RawMessage) (string, error) {
	*t.order = append(*t.order, t.name)
	return "ran " + t.name, nil
}

func (t statefulTool) CallIdentity(json.RawMessage) string { return t.identity }
