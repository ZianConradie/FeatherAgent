package demo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
)

const Prompt = "Show the sample coding workflow. Every command and file operation is simulated; do not access the real project."

const demoDelay = 110 * time.Millisecond
const sampleWriteContent = "package demo"

var workflow = []struct {
	tool    string
	args    string
	message string
	detail  string
}{
	{"terminal", `{"command":"go test ./demo/...","workdir":"demo/workspace"}`, "I’ll start with a simulated test run.", "No command will execute."},
	{"read_file", `{"path":"demo/src/main.go"}`, "Next, I’ll inspect the sample entry point.", "This source comes from memory."},
	{"read_file", `{"path":"demo/config.json"}`, "I’ll check the sample configuration too.", "The code pane will use JSON highlighting."},
	{"todo", `{"todos":[{"id":"demo-1","content":"Review pane rendering","status":"in_progress"}]}`, "I’ll show a planned checklist tool.", "The generic pane uses a canned checklist result."},
	{"edit_file", `{"path":"demo/src/main.go"}`, "I’ll show a simulated edit.", "The unified diff is illustrative only."},
	{"read_file", `{"path":"demo/tui/model.go"}`, "I’ll inspect one more source file.", "Syntax highlighting stays in the code pane."},
	{"terminal", `{"command":"git diff --check","workdir":"demo/workspace"}`, "Here is a second simulated terminal step.", "No shell or process is started."},
	{"write_file", `{"path":"demo/tests/demo_test.go","content":"package demo"}`, "I’ll preview a new sample test file.", "The write is represented as a diff; no file is created."},
	{"read_file", `{"path":"demo/styles/theme.css"}`, "I’ll read the sample stylesheet.", "This pane uses CSS highlighting."},
	{"edit_file", `{"path":"demo/config.json"}`, "Last, I’ll preview a configuration edit.", "The oldest completed panes will leave FIFO as new panes arrive."},
}

type provider struct{}

func (provider) Stream(ctx context.Context, request agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	index := 0
	for _, message := range request.Messages {
		if message.Role == "tool" {
			index++
		}
	}
	var events []agent.StreamEvent
	if index < len(workflow) {
		step := workflow[index]
		call := agent.ToolCall{
			ID:        fmt.Sprintf("demo-%02d", index+1),
			Name:      step.tool,
			Arguments: json.RawMessage(step.args),
		}
		events = []agent.StreamEvent{{TextDelta: step.message}, {TextDelta: " " + step.detail + "\n\n"}, {ToolCall: &call}, {Finish: true}}
	} else {
		events = []agent.StreamEvent{{TextDelta: "Demo complete. All panes used simulated data; no command ran and no project file changed."}, {Finish: true}}
	}
	out := make(chan agent.StreamEvent)
	errs := make(chan error)
	go func() {
		defer close(out)
		defer close(errs)
		for _, event := range events {
			if !pause(ctx, 65*time.Millisecond) {
				return
			}
			select {
			case out <- event:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, errs
}

type demoTool struct{ name string }

func (t demoTool) Spec() agent.ToolSpec {
	var properties string
	switch t.name {
	case "terminal":
		properties = `"command":{"type":"string"},"workdir":{"type":"string"}`
	case "read_file", "edit_file":
		properties = `"path":{"type":"string"}`
	case "write_file":
		properties = `"path":{"type":"string"},"content":{"type":"string"}`
	case "todo":
		properties = `"todos":{"type":"array","items":{"type":"object"}}`
	}
	schema := `{"type":"object","properties":{` + properties + `}}`
	return agent.ToolSpec{Name: t.name, Description: "Return canned demo data only; never access the host system.", Parameters: json.RawMessage(schema)}
}

func (t demoTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	return t.ExecuteWithEvents(ctx, args, nil)
}

func (t demoTool) ExecuteWithEvents(ctx context.Context, args json.RawMessage, emit func(agent.ToolEvent) bool) (string, error) {
	if !pause(ctx, demoDelay) {
		return "", ctx.Err()
	}
	var output string
	var artifact struct {
		Path    string `json:"path,omitempty"`
		Content string `json:"content,omitempty"`
		Diff    string `json:"diff,omitempty"`
	}
	switch t.name {
	case "terminal":
		var input struct {
			Command string `json:"command"`
		}
		if err := json.Unmarshal(args, &input); err != nil || input.Command == "" {
			return "", errors.New("demo terminal requires a command label")
		}
		output = "\x1b[32mPASS\x1b[0m  demo checks passed\n\x1b[36mINFO\x1b[0m  simulated only: " + input.Command + "\n"
		artifact.Content = output
	case "read_file":
		var input struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(args, &input); err != nil {
			return "", err
		}
		content, ok := sampleFiles[input.Path]
		if !ok {
			return "", fmt.Errorf("unknown demo file %q", input.Path)
		}
		artifact.Path, artifact.Content, output = input.Path, content, content
	case "edit_file":
		var input struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(args, &input); err != nil {
			return "", err
		}
		if _, ok := sampleFiles[input.Path]; !ok {
			return "", fmt.Errorf("unknown demo file %q", input.Path)
		}
		artifact.Path = input.Path
		artifact.Diff = editDiff(input.Path)
		output = artifact.Diff
	case "write_file":
		var input struct {
			Path    string `json:"path"`
			Content string `json:"content"`
		}
		if err := json.Unmarshal(args, &input); err != nil {
			return "", err
		}
		if input.Path != "demo/tests/demo_test.go" || input.Content != sampleWriteContent {
			return "", errors.New("demo write_file accepts only its canned sample")
		}
		artifact.Path = input.Path
		artifact.Diff = writeDiff(input.Path, sampleWriteContent)
		output = artifact.Diff
	case "todo":
		var input struct {
			Todos []struct {
				ID      string `json:"id"`
				Content string `json:"content"`
				Status  string `json:"status"`
			} `json:"todos"`
		}
		if err := json.Unmarshal(args, &input); err != nil || len(input.Todos) == 0 {
			return "", errors.New("demo todo requires a checklist")
		}
		for _, item := range input.Todos {
			if item.ID == "" || item.Content == "" || item.Status == "" {
				return "", errors.New("demo todo requires checklist item fields")
			}
			output += fmt.Sprintf("[%s] %s: %s\n", item.Status, item.ID, item.Content)
		}
		artifact.Content = output
	default:
		return "", fmt.Errorf("unknown demo tool %q", t.name)
	}
	if emit != nil {
		if t.name == "terminal" && !emit(agent.ToolEvent{Type: agent.EventToolOutput, Output: output}) {
			return "", ctx.Err()
		}
		data, err := json.Marshal(artifact)
		if err != nil {
			return "", err
		}
		if !emit(agent.ToolEvent{Type: agent.EventToolArtifact, Data: data}) {
			return "", ctx.Err()
		}
	}
	return output, nil
}

func NewRuntime() (agent.Runtime, error) {
	registry, err := agent.NewRegistry(
		demoTool{name: "terminal"},
		demoTool{name: "read_file"},
		demoTool{name: "edit_file"},
		demoTool{name: "write_file"},
		demoTool{name: "todo"},
	)
	if err != nil {
		return agent.Runtime{}, err
	}
	return agent.Runtime{Provider: provider{}, Registry: registry, Model: "demo"}, nil
}

func pause(ctx context.Context, duration time.Duration) bool {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func editDiff(path string) string {
	return fmt.Sprintf("--- a/%s\n+++ b/%s\n@@ -1,3 +1,4 @@\n func main() {\n-\tfmt.Println(\"hello\")\n+\tfmt.Println(\"hello from demo\")\n+\tfmt.Println(\"no files were changed\")\n }\n", path, path)
}

func writeDiff(path, content string) string {
	lines := strings.Split(strings.TrimSuffix(content, "\n"), "\n")
	var diff strings.Builder
	fmt.Fprintf(&diff, "--- /dev/null\n+++ b/%s\n@@ -0,0 +1,%d @@\n", path, len(lines))
	for _, line := range lines {
		diff.WriteByte('+')
		diff.WriteString(line)
		diff.WriteByte('\n')
	}
	return diff.String()
}

var sampleFiles = map[string]string{
	"demo/src/main.go": `package main

import "fmt"

func main() {
	fmt.Println("hello from the simulated workspace")
}
`,
	"demo/config.json": `{
  "mode": "demo",
  "filesystem": "in-memory",
  "commands": false
}
`,
	"demo/tui/model.go": `package tui

type Model struct {
	PaneCount int
	DemoMode  bool
}

func (m Model) Ready() bool { return m.DemoMode && m.PaneCount > 0 }
`,
	"demo/styles/theme.css": `:root {
  --demo-accent: #5eead4;
  --demo-surface: #101820;
}

.demo-pane { color: var(--demo-accent); }
`,
}
