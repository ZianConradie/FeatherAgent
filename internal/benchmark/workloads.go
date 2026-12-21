package benchmark

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/compaction"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/usage"
)

func raw(value any) json.RawMessage {
	data, _ := json.Marshal(value)
	return data
}

const sourceFixture = `package sample

// Sum adds two integers.
func Sum(a, b int) int {
	return a + b
}

// Multiply returns the product of two integers.
func Multiply(a, b int) int {
	return a * b
}
`

const scriptFixture = `#!/bin/sh
set -eu
sum=0
i=1
while [ "$i" -le 100 ]; do
  sum=$((sum + i))
  i=$((i + 1))
done
test "$sum" -eq 5050
echo "sum=$sum"
`

const longSourceFixture = `package sample

// Pipeline is a deliberately ordinary source file used to measure read costs.
func Pipeline(values []int) []int {
	out := make([]int, 0, len(values))
	for _, value := range values {
		if value%2 == 0 {
			out = append(out, value*2)
		}
	}
	return out
}

func Filter(values []int, keep func(int) bool) []int {
	out := make([]int, 0, len(values))
	for _, value := range values {
		if keep(value) {
			out = append(out, value)
		}
	}
	return out
}

func Map(values []int, transform func(int) int) []int {
	out := make([]int, len(values))
	for i, value := range values {
		out[i] = transform(value)
	}
	return out
}

func Reduce(values []int, start int, combine func(int, int) int) int {
	total := start
	for _, value := range values {
		total = combine(total, value)
	}
	return total
}

var sampleValues = []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
`

func standardSetup(t *testing.T, h *Harness) error {
	WriteFile(t, h.Dir, "sample.go", sourceFixture)
	WriteFile(t, h.Dir, "long.go", longSourceFixture)
	WriteFile(t, h.Dir, "script.sh", scriptFixture)
	WriteFile(t, h.Dir, "alpha.go", "package sample\n\nfunc Alpha() int { return 1 }\n")
	WriteFile(t, h.Dir, "beta.go", "package sample\n\nfunc Beta() int { return Alpha() + 1 }\n")
	WriteFile(t, h.Dir, "gamma.go", "package sample\n\nfunc Gamma() int { return Beta() + 1 }\n")
	return nil
}

func Workloads() []Scenario {
	return []Scenario{
		{
			Name:  "simple_question",
			Input: "What does this project do?",
			Steps: []Step{{Text: "FeatherAgent is a terminal coding agent with deterministic tools and local session storage."}},
			Setup: standardSetup,
		},
		{
			Name:  "read_source_file",
			Input: "Read sample.go and explain Sum.",
			Steps: []Step{
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "sample.go"})},
				{Text: "Sum adds its two integer arguments."},
			},
			Setup: standardSetup,
		},
		{
			Name:  "edit_and_test",
			Input: "Update Sum and verify the script.",
			Steps: []Step{
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "sample.go"})},
				{Tool: "edit_file", Arguments: raw(map[string]any{"path": "sample.go", "old_string": "return a + b", "new_string": "return b + a"})},
				{Tool: "terminal", Arguments: raw(map[string]any{"command": qualificationTerminalCommand(
					"$sum = (1..100 | Measure-Object -Sum).Sum; if ($sum -ne 5050) { exit 1 }; Write-Output \"sum=$sum\"",
					"sh script.sh",
				)})},
				{Text: "Updated Sum and confirmed the script prints sum=5050."},
			},
			Setup: standardSetup,
		},
		{
			Name:  "multi_file_bug",
			Input: "Find why Gamma returns the wrong value.",
			Steps: []Step{
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "alpha.go"})},
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "beta.go"})},
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "gamma.go"})},
				{Text: "The functions are chained as expected; the issue is in Alpha's constant."},
			},
			Setup: standardSetup,
		},
		{
			Name:  "large_terminal_output",
			Input: "Inspect the generated sequence.",
			Steps: []Step{
				{Tool: "terminal", Arguments: raw(map[string]any{"command": qualificationTerminalCommand(
					"[Console]::Out.Write((1..20000 -join [char]10))",
					"seq 1 20000",
				)})},
				{Text: "The command produced a long arithmetic sequence."},
			},
			Setup: standardSetup,
		},
		{
			Name:  "repeated_reads",
			Input: "Read long.go three times while checking it.",
			Steps: []Step{
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "long.go"})},
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "long.go"})},
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "long.go"})},
				{Text: "The file is unchanged across the three reads."},
			},
			Setup: standardSetup,
		},
		{
			Name:  "long_coding_session",
			Input: "Work through the sample package over several rounds.",
			Steps: []Step{
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "long.go", "offset": 1, "limit": 20})},
				{Tool: "terminal", Arguments: raw(map[string]any{"command": qualificationTerminalCommand(
					"Select-String -Path long.go -Pattern 'func ' | ForEach-Object { \"$($_.LineNumber):$($_.Line)\" }",
					"grep -n 'func ' long.go",
				)})},
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "long.go", "offset": 21, "limit": 20})},
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "sample.go"})},
				{Tool: "edit_file", Arguments: raw(map[string]any{"path": "sample.go", "old_string": "return a * b", "new_string": "return b * a"})},
				{Tool: "terminal", Arguments: raw(map[string]any{"command": qualificationTerminalCommand(
					"$sum = (1..100 | Measure-Object -Sum).Sum; if ($sum -ne 5050) { exit 1 }; Write-Output \"sum=$sum\"",
					"sh script.sh",
				)})},
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "beta.go"})},
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "gamma.go"})},
				{Tool: "terminal", Arguments: raw(map[string]any{"command": qualificationTerminalCommand(
					"Get-ChildItem *.go | ForEach-Object { \"{0} {1}\" -f (Get-Content -LiteralPath $_.FullName).Count, $_.Name }",
					"wc -l *.go",
				)})},
				{Text: "Verified the package structure, updated Multiply, and reran the script."},
			},
			Setup: standardSetup,
		},
		{
			Name:  "subagent_delegation",
			Input: "Delegate a focused review.",
			Steps: []Step{
				{Tool: "delegate", Arguments: raw(map[string]any{"agent": "worker", "task": "Review sample.go and report one issue."})},
				{Text: "The worker report was accepted."},
			},
			ChildSteps: []Step{{Text: "Sum is correct; no blocking issue found."}},
			Setup:      standardSetup,
		},
		{
			Name:          "context_compaction",
			Input:         "Continue after summarizing.",
			ContextWindow: 900,
			CompactAt:     0.5,
			KeepRecent:    2,
			History: []agent.Message{
				{Role: "user", Content: "We are refactoring the sample package."},
				{Role: "assistant", Content: "I will inspect the functions first."},
				{Role: "user", Content: "Keep the public API stable."},
				{Role: "assistant", Content: "Understood; no exported signature changes."},
				{Role: "user", Content: "Check Alpha, Beta and Gamma."},
				{Role: "assistant", Content: "They call one another in order."},
				{Role: "user", Content: "Now look at Sum."},
				{Role: "assistant", Content: "Sum is a simple addition."},
				{Role: "user", Content: "And Multiply?"},
				{Role: "assistant", Content: "Multiply is a simple product."},
				{Role: "user", Content: "Remember to run the script."},
				{Role: "assistant", Content: "I will run it after edits."},
			},
			Steps: []Step{{Text: "Continuing with the compacted context."}},
			Setup: standardSetup,
			Configure: func(t *testing.T, h *Harness, runtime *agent.Runtime) {
				summary := NewScriptProvider(h.Counter, []Step{{Text: "The sample package is being refactored with a stable public API; run script.sh after edits."}}, false)
				runtime.Compactor = &compaction.Compactor{
					Provider: &usage.Provider{Inner: summary, Tracker: h.Tracker, Counter: h.Counter, Category: "compaction"},
					Model:    "mock", KeepRecent: 2,
				}
			},
		},
		{
			Name:  "dynamic_mcp_load",
			Input: "Load the mock integration and call it.",
			Steps: []Step{
				{Tool: "load_tool", Arguments: raw(map[string]any{"name": "mock"})},
				{Tool: "mcp__mock__echo", Arguments: raw(map[string]any{"message": "hello"})},
				{Text: "The mock integration returned its echo."},
			},
			Setup: standardSetup,
			MCPDefs: map[string]config.Integration{
				"mock": {Description: "In-memory benchmark integration.", Transport: "http", URL: "https://mock.invalid"},
			},
			MCPConnect: newMockMCPConnect(),
		},
		// === Extended workloads for v0.5.0 baseline profiling ===
		{
			Name:  "extended_long_coding_session",
			Input: "Refactor the sample package with multiple rounds of inspection and edits.",
			Steps: []Step{
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "long.go"})},
				{Tool: "terminal", Arguments: raw(map[string]any{"command": qualificationTerminalCommand(
					"Select-String -Path long.go -Pattern 'func ' | ForEach-Object { \"$($_.LineNumber):$($_.Line)\" }",
					"grep -n 'func ' long.go",
				)})},
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "long.go", "offset": 1, "limit": 30})},
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "long.go", "offset": 31, "limit": 30})},
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "sample.go"})},
				{Tool: "edit_file", Arguments: raw(map[string]any{"path": "sample.go", "old_string": "return a + b", "new_string": "return b + a"})},
				{Tool: "edit_file", Arguments: raw(map[string]any{"path": "sample.go", "old_string": "return a * b", "new_string": "return b * a"})},
				{Tool: "terminal", Arguments: raw(map[string]any{"command": qualificationTerminalCommand(
					"$sum = (1..100 | Measure-Object -Sum).Sum; if ($sum -ne 5050) { exit 1 }; Write-Output \"sum=$sum\"",
					"sh script.sh",
				)})},
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "beta.go"})},
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "gamma.go"})},
				{Tool: "terminal", Arguments: raw(map[string]any{"command": qualificationTerminalCommand(
					"go vet ./... 2>&1 | Out-String",
					"go vet ./... 2>&1 || true",
				)})},
				{Tool: "terminal", Arguments: raw(map[string]any{"command": qualificationTerminalCommand(
					"Get-ChildItem *.go | ForEach-Object { \"{0} {1}\" -f (Get-Content -LiteralPath $_.FullName).Count, $_.Name }",
					"wc -l *.go",
				)})},
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "long.go"})},
				{Text: "Refactored the sample package, verified script output, and checked syntax."},
			},
			Setup: standardSetup,
		}, {
			Name:          "repeated_compaction_stress",
			Input:         "Work through many turns that force repeated compaction.",
			ContextWindow: 600,
			CompactAt:     0.4,
			KeepRecent:    3,
			History: []agent.Message{
				{Role: "user", Content: "Let us review the package."},
				{Role: "assistant", Content: "I will read the files."},
				{Role: "user", Content: "What does Alpha do."},
				{Role: "assistant", Content: "Alpha returns one."},
				{Role: "user", Content: "And Beta."},
				{Role: "assistant", Content: "Beta calls Alpha."},
				{Role: "user", Content: "Gamma."},
				{Role: "assistant", Content: "Gamma calls Beta."},
				{Role: "user", Content: "Read long.go now."},
				{Role: "assistant", Content: "Reading long.go."},
				{Role: "user", Content: "What is in it."},
				{Role: "assistant", Content: "It has collection helpers."},
				{Role: "user", Content: "Check the functions."},
				{Role: "assistant", Content: "There are five functions."},
				{Role: "user", Content: "Is the code correct."},
				{Role: "assistant", Content: "It looks ordinary."},
				{Role: "user", Content: "Any issues."},
				{Role: "assistant", Content: "No obvious bugs."},
				{Role: "user", Content: "Run the script."},
				{Role: "assistant", Content: "Running the script."},
				{Role: "user", Content: "What did it print."},
				{Role: "assistant", Content: "It printed sum equals five zero five zero."},
				{Role: "user", Content: "Sum is correct."},
				{Role: "assistant", Content: "Yes the sum is correct."},
				{Role: "user", Content: "Edit multiply."},
				{Role: "assistant", Content: "Editing multiply."},
				{Role: "user", Content: "Show me the change."},
				{Role: "assistant", Content: "The change is applied."},
				{Role: "user", Content: "Verify again."},
				{Role: "assistant", Content: "Verified."},
				{Role: "user", Content: "Any other files."},
				{Role: "assistant", Content: "Only these five files."},
				{Role: "user", Content: "Check all of them."},
				{Role: "assistant", Content: "I checked all files."},
				{Role: "user", Content: "Read long.go again."},
				{Role: "assistant", Content: "Reading long.go again."},
				{Role: "user", Content: "Still the same."},
				{Role: "assistant", Content: "Yes still the same."},
				{Role: "user", Content: "Read it one more time."},
				{Role: "assistant", Content: "Reading long.go again."},
				{Role: "user", Content: "Still unchanged."},
				{Role: "assistant", Content: "Still unchanged."},
				{Role: "user", Content: "Final check."},
				{Role: "assistant", Content: "Final check done."},
				{Role: "user", Content: "Summarize."},
				{Role: "assistant", Content: "Package is fine."},
				{Role: "user", Content: "Done."},
				{Role: "assistant", Content: "Completion."},
			}, Steps: []Step{
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "long.go"})},
				{Text: "I read long.go."},
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "sample.go"})},
				{Text: "I read sample.go."},
				{Tool: "terminal", Arguments: raw(map[string]any{"command": qualificationTerminalCommand(
					"Get-ChildItem *.go | ForEach-Object { \"{0} {1}\" -f (Get-Content -LiteralPath $_.FullName).Count, $_.Name }",
					"wc -l *.go",
				)})},
				{Text: "I counted the lines."},
				{Text: "Completed the extended session with repeated compaction."},
			},
			Setup: standardSetup,
			Configure: func(t *testing.T, h *Harness, runtime *agent.Runtime) {
				summary := NewScriptProvider(h.Counter, []Step{{Text: "Summarizing: package has Alpha, Beta, Gamma, and collection helpers in long.go."}}, false)
				runtime.Compactor = &compaction.Compactor{
					Provider: &usage.Provider{Inner: summary, Tracker: h.Tracker, Counter: h.Counter, Category: "compaction"},
					Model:    "mock", KeepRecent: 3,
				}
			},
		},
		// === Workload: large skill index ===
		{
			Name:  "large_skill_index",
			Input: "Check available skills and use one.",
			Steps: []Step{
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "sample.go"})},
				{Text: "I reviewed the skills and checked sample.go."},
			},
			Setup: func(t *testing.T, h *Harness) error {
				if err := standardSetup(t, h); err != nil {
					return err
				}
				// Create many skill directories with proper SKILL.md files to create a large index
				skillDirs := []string{"lint", "format", "test", "debug", "profile",
					"review", "refactor", "deploy", "build", "ci",
					"security", "perf", "docs", "auth", "cache",
					"db", "queue", "api", "web", "cli"}
				for _, name := range skillDirs {
					skillDir := filepath.Join(h.Dir, ".featheragent", "skills", name)
					if err := os.MkdirAll(skillDir, 0755); err != nil {
						return err
					}
					// SKILL.md must have YAML frontmatter with name and description
					skillMD := fmt.Sprintf("---\nname: %s\ndescription: Use this skill for %s tasks.\n---\n\n# %s\n\nUse this skill for %s tasks.\n\n## Steps\n\n1. Inspect the workspace.\n2. Apply the relevant action.\n3. Verify the result.\n", name, name, name, name)
					if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(skillMD), 0644); err != nil {
						return err
					}
				}
				return nil
			},
		},
		// === Workload: verbose MCP with large schemas ===
		{
			Name:  "verbose_mcp_schemas",
			Input: "Use the verbose MCP tools.",
			Steps: []Step{
				{Tool: "load_tool", Arguments: raw(map[string]any{"name": "verbose"})},
				{Tool: "mcp__verbose__verbose_tool_0", Arguments: raw(map[string]any{})},
				{Tool: "mcp__verbose__verbose_tool_1", Arguments: raw(map[string]any{})},
				{Text: "Used the verbose MCP tools."},
			},
			Setup: standardSetup,
			MCPDefs: map[string]config.Integration{
				"verbose": {Description: "Verbose benchmark integration with large schemas.", Transport: "http", URL: "https://verbose.invalid"},
			}, MCPConnect: verboseMCPConnect(),
		},
		// === Workload: multiple subagent delegates ===
		{
			Name:  "multiple_subagent_delegates",
			Input: "Delegate review tasks to multiple workers.",
			Steps: []Step{
				{Tool: "delegate", Arguments: raw(map[string]any{"agent": "worker", "task": "Review sample.go"})},
				{Tool: "delegate", Arguments: raw(map[string]any{"agent": "worker", "task": "Review long.go"})},
				{Tool: "delegate", Arguments: raw(map[string]any{"agent": "worker", "task": "Check beta.go"})},
				{Tool: "delegate", Arguments: raw(map[string]any{"agent": "worker", "task": "Examine gamma.go"})},
				{Text: "Collected reports from all workers."},
			},
			ChildSteps: []Step{
				{Text: "Review complete."},
				{Text: "Long.go reviewed."},
				{Text: "Beta checked."},
				{Text: "Gamma examined."},
			},
			Setup: standardSetup,
		},
		// === Workload: large MCP index with many tools ===
		{
			Name:  "large_mcp_index",
			Input: "List available MCP tools and call one.",
			Steps: []Step{
				{Tool: "mcp__large__list_tools", Arguments: raw(map[string]any{})},
				{Tool: "mcp__large__get_info", Arguments: raw(map[string]any{"name": "tool1"})},
				{Text: "Listed and queried the large MCP tool set."},
			},
			Setup: standardSetup,
			MCPDefs: map[string]config.Integration{
				"large": {Description: "Large benchmark integration with many tools.", Transport: "http", URL: "https://large.invalid"},
			}, MCPConnect: largeMCPConnect(),
		},
		// === Workload: subagent with large context and many rounds ===
		{
			Name:  "subagent_large_context",
			Input: "Delegate a large review task.",
			Steps: []Step{
				{Tool: "delegate", Arguments: raw(map[string]any{"agent": "worker", "task": "Review all files and provide detailed feedback"})},
				{Text: "Worker completed the large review."},
			},
			ChildSteps: []Step{
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "sample.go"})},
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "long.go"})},
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "beta.go"})},
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "gamma.go"})},
				{Tool: "terminal", Arguments: raw(map[string]any{"command": qualificationTerminalCommand(
					"Get-ChildItem *.go | ForEach-Object { \"{0} {1}\" -f (Get-Content -LiteralPath $_.FullName).Count, $_.Name }",
					"wc -l *.go",
				)})},
				{Text: "Review complete: all files checked."},
			},
			Setup: standardSetup,
		},
		// === Workload: many concurrent subagent delegates ===
		{
			Name:  "many_subagent_delegates",
			Input: "Delegate many small tasks to workers.",
			Steps: []Step{
				{Tool: "delegate", Arguments: raw(map[string]any{"agent": "worker", "task": "Check sample.go"})},
				{Tool: "delegate", Arguments: raw(map[string]any{"agent": "worker", "task": "Check long.go"})},
				{Tool: "delegate", Arguments: raw(map[string]any{"agent": "worker", "task": "Check beta.go"})},
				{Tool: "delegate", Arguments: raw(map[string]any{"agent": "worker", "task": "Check gamma.go"})},
				{Tool: "delegate", Arguments: raw(map[string]any{"agent": "worker", "task": "Read script.sh"})},
				{Tool: "delegate", Arguments: raw(map[string]any{"agent": "worker", "task": "List all files"})},
				{Tool: "delegate", Arguments: raw(map[string]any{"agent": "worker", "task": "Find functions"})},
				{Tool: "delegate", Arguments: raw(map[string]any{"agent": "worker", "task": "Check imports"})},
				{Tool: "delegate", Arguments: raw(map[string]any{"agent": "worker", "task": "Review types"})},
				{Tool: "delegate", Arguments: raw(map[string]any{"agent": "worker", "task": "Test package"})},
				{Text: "All delegates completed."},
			},
			ChildSteps: []Step{
				{Text: "sample.go checked."},
				{Text: "long.go checked."},
				{Text: "beta.go checked."},
				{Text: "gamma.go checked."},
				{Text: "script.sh read."},
				{Text: "Files listed."},
				{Text: "Functions found."},
				{Text: "Imports checked."},
				{Text: "Types reviewed."},
				{Text: "Package tested."},
			},
			Setup: standardSetup},
	}
}

// largeMCPConnect returns a per-workload in-memory MCP session with many tools.
func largeMCPConnect() func(context.Context, config.Integration) (*sdk.ClientSession, error) {
	var once sync.Once
	var session *sdk.ClientSession
	var err error
	return func(context.Context, config.Integration) (*sdk.ClientSession, error) {
		once.Do(func() {
			ctx := context.Background()
			server := sdk.NewServer(&sdk.Implementation{Name: "large", Version: "1.0"}, nil)
			// Add many tools to create a large MCP index
			for i := 0; i < 15; i++ {
				sdk.AddTool(server, &sdk.Tool{
					Name:        fmt.Sprintf("tool%d", i),
					Description: fmt.Sprintf("Tool number %d. This tool performs operations on various data structures and systems. It accepts multiple parameters for configuration and filtering.", i),
				}, func(ctx context.Context, req *sdk.CallToolRequest, args map[string]any) (*sdk.CallToolResult, any, error) {
					return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "result " + fmt.Sprintf("%d", i)}}}, nil, nil
				})
			}
			serverTransport, clientTransport := sdk.NewInMemoryTransports()
			go func() { _, _ = server.Connect(ctx, serverTransport, nil) }()
			client := sdk.NewClient(&sdk.Implementation{Name: "benchmark", Version: "1.0"}, nil)
			session, err = client.Connect(ctx, clientTransport, nil)
		})
		if err != nil {
			return nil, fmt.Errorf("create large MCP session: %w", err)
		}
		return session, nil
	}
}

type echoArgs struct {
	Message string `json:"message"`
}

// verboseMCPConnect returns a per-workload in-memory MCP session with verbose schemas.
func verboseMCPConnect() func(context.Context, config.Integration) (*sdk.ClientSession, error) {
	var once sync.Once
	var session *sdk.ClientSession
	var err error
	return func(context.Context, config.Integration) (*sdk.ClientSession, error) {
		once.Do(func() {
			ctx := context.Background()
			server := sdk.NewServer(&sdk.Implementation{Name: "verbose", Version: "1.0"}, nil)
			// Add multiple verbose tools with large schemas
			for i := 0; i < 5; i++ {
				sdk.AddTool(server, &sdk.Tool{
					Name:        fmt.Sprintf("verbose_tool_%d", i),
					Description: fmt.Sprintf("This is verbose tool number %d. It performs operations on data structures and requires detailed parameter descriptions. The tool accepts several optional parameters including configuration options, filtering criteria, sorting preferences, pagination settings, and output formatting directives. Each parameter has specific constraints and validation rules described below in detail.", i),
				}, func(ctx context.Context, req *sdk.CallToolRequest, args map[string]any) (*sdk.CallToolResult, any, error) {
					return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "verbose response " + fmt.Sprintf("%d", i)}}}, nil, nil
				})
			}
			serverTransport, clientTransport := sdk.NewInMemoryTransports()
			go func() { _, _ = server.Connect(ctx, serverTransport, nil) }()
			client := sdk.NewClient(&sdk.Implementation{Name: "benchmark", Version: "1.0"}, nil)
			session, err = client.Connect(ctx, clientTransport, nil)
		})
		if err != nil {
			return nil, fmt.Errorf("create verbose MCP session: %w", err)
		}
		return session, nil
	}
}

// newMockMCPConnect returns a per-workload in-memory MCP session. The manager
// closes it at turn end, so sessions must not be shared across runs.
func newMockMCPConnect() func(context.Context, config.Integration) (*sdk.ClientSession, error) {
	var once sync.Once
	var session *sdk.ClientSession
	var err error
	return func(context.Context, config.Integration) (*sdk.ClientSession, error) {
		once.Do(func() {
			ctx := context.Background()
			server := sdk.NewServer(&sdk.Implementation{Name: "mock", Version: "1.0"}, nil)
			sdk.AddTool(server, &sdk.Tool{Name: "echo", Description: "Echo a message"}, func(ctx context.Context, req *sdk.CallToolRequest, args echoArgs) (*sdk.CallToolResult, any, error) {
				return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "Hi " + args.Message}}}, nil, nil
			})
			serverTransport, clientTransport := sdk.NewInMemoryTransports()
			go func() { _, _ = server.Connect(ctx, serverTransport, nil) }()
			client := sdk.NewClient(&sdk.Implementation{Name: "benchmark", Version: "1.0"}, nil)
			session, err = client.Connect(ctx, clientTransport, nil)
		})
		if err != nil {
			return nil, fmt.Errorf("create mock MCP session: %w", err)
		}
		return session, nil
	}
}
