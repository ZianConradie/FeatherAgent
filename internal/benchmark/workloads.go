package benchmark

import (
	"context"
	"encoding/json"
	"fmt"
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
				{Tool: "terminal", Arguments: raw(map[string]any{"command": "sh script.sh"})},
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
				{Tool: "terminal", Arguments: raw(map[string]any{"command": "seq 1 20000"})},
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
				{Tool: "terminal", Arguments: raw(map[string]any{"command": "grep -n 'func ' long.go"})},
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "long.go", "offset": 21, "limit": 20})},
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "sample.go"})},
				{Tool: "edit_file", Arguments: raw(map[string]any{"path": "sample.go", "old_string": "return a * b", "new_string": "return b * a"})},
				{Tool: "terminal", Arguments: raw(map[string]any{"command": "sh script.sh"})},
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "beta.go"})},
				{Tool: "read_file", Arguments: raw(map[string]any{"path": "gamma.go"})},
				{Tool: "terminal", Arguments: raw(map[string]any{"command": "wc -l *.go"})},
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
	}
}

type echoArgs struct {
	Message string `json:"message"`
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
