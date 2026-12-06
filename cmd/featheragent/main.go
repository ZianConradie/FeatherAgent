package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/featheragent/featheragent/internal/agent"
)

type demoTool struct{}

func (demoTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{Name: "echo", Description: "Return the supplied message", Parameters: json.RawMessage(`{"type":"object","properties":{"message":{"type":"string"}},"required":["message"]}`)}
}
func (demoTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(args, &input); err != nil {
		return "", err
	}
	return input.Message, nil
}

type mockProvider struct{ round int }

func (m *mockProvider) Stream(ctx context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out := make(chan agent.StreamEvent, 2)
	errs := make(chan error)
	if m.round == 0 {
		call := agent.ToolCall{ID: "demo-1", Name: "echo", Arguments: json.RawMessage(`{"message":"hello from mock tool"}`)}
		out <- agent.StreamEvent{ToolCall: &call}
	} else {
		out <- agent.StreamEvent{TextDelta: "Milestone 1 mock run complete."}
	}
	out <- agent.StreamEvent{Finish: true}
	m.round++
	close(out)
	close(errs)
	return out, errs
}

func main() {
	if len(os.Args) > 1 && os.Args[1] != "--mock" {
		fmt.Fprintln(os.Stderr, "M1 client supports only --mock; live provider wiring is not configured yet")
		os.Exit(2)
	}
	registry, err := agent.NewRegistry(demoTool{})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	runtime := agent.Runtime{Provider: &mockProvider{}, Registry: registry, Model: "mock"}
	events, results := runtime.Run(context.Background(), "Run the harmless demo tool")
	for event := range events {
		switch event.Type {
		case agent.EventTextDelta:
			fmt.Print(event.Text)
		case agent.EventToolCompleted:
			fmt.Fprintf(os.Stderr, "[tool %s] %s\n", event.ToolName, event.Output)
		case agent.EventToolFailed, agent.EventFailed:
			fmt.Fprintf(os.Stderr, "[error] %v\n", event.Err)
		}
	}
	result := <-results
	if result.Err != nil {
		os.Exit(1)
	}
	fmt.Println()
}
