package tui

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/demo"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/tui/layout"
)

func TestInitStartsInitialDemoPrompt(t *testing.T) {
	project := t.TempDir()
	store := sessions.NewStore(t.TempDir())
	metadata, err := store.Create(project)
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := demo.NewRuntime()
	if err != nil {
		t.Fatal(err)
	}
	model := New(&sessions.Runtime{Agent: runtime, Store: store, Session: metadata})
	model.initialPrompt = demo.Prompt
	cmd := model.Init()
	if cmd == nil || !model.turnActive || model.turnEvents == nil {
		t.Fatal("Init did not start the initial demo turn")
	}
	model.turnCancel()
	for range model.turnEvents {
	}
	<-model.turnResult
}

func TestDemoEventsCreateEveryPaneTypeAndEvictFIFO(t *testing.T) {
	runtime, err := demo.NewRuntime()
	if err != nil {
		t.Fatal(err)
	}
	model := New(nil)
	model.panes.Resize(120, 40)
	model.width, model.height = 120, 47
	model.panes.Max = 8

	seenKinds := make(map[string]bool)
	renderedKinds := make(map[string]bool)
	var renderedPaneSamples []string
	var started []layout.ID
	events, result := runtime.Run(context.Background(), demo.Prompt)
	for event := range events {
		if event.Type == agent.EventToolStarted && event.Call != nil {
			pane := paneForTool(layout.ID(event.Call.ID), event.ToolName, event.Call.Arguments, model.panes.now())
			seenKinds[pane.Kind] = true
			started = append(started, pane.ID)
		}
		model.handleEvent(event)
		if event.Type == agent.EventToolCompleted && event.Call != nil {
			if pane := model.panes.Panes[model.callPanes[event.Call.ID]]; pane != nil {
				renderedKinds[pane.Kind] = paneBody(pane, 100, 30, 0) != ""
				renderedPaneSamples = append(renderedPaneSamples, renderPaneAt(pane, 100, 16, false, model.panes.now(), model.panes.Timeout))
			}
		}
	}
	if got := <-result; got.Err != nil {
		t.Fatal(got.Err)
	}
	for _, kind := range []string{"terminal", "code", "diff", "generic"} {
		if !seenKinds[kind] || !renderedKinds[kind] {
			t.Errorf("demo did not create and render %q pane type", kind)
		}
	}
	var demoRender strings.Builder
	for _, sample := range renderedPaneSamples {
		demoRender.WriteString(sample)
	}
	for _, want := range []string{"TERMINAL", "READ FILE", "TODO", "EDIT FILE", "WRITE FILE", "COMPLETED", "left", "demo/src/main.go", "+2/-1"} {
		if !strings.Contains(demoRender.String(), want) {
			t.Errorf("demo pane renders missing %q", want)
		}
	}
	if len(started) != 10 {
		t.Fatalf("tool panes started = %d, want 10", len(started))
	}
	if got := model.panes.toolCount(); got != 7 || len(model.panes.Panes) != DefaultMaxPanes {
		t.Fatalf("visible panes = %d total, %d tools; want %d total, %d tools", len(model.panes.Panes), got, DefaultMaxPanes, DefaultMaxPanes-1)
	}
	if len(model.panes.Tree.Leaves(model.panes.Width, model.panes.Height)) != DefaultMaxPanes {
		t.Fatal("dynamic tiling did not lay out chat plus seven tool panes")
	}
	if model.panes.Panes[ChatPaneID] == nil {
		t.Fatal("FIFO eviction removed the permanent chat pane")
	}
	for _, id := range started[:3] {
		if _, exists := model.panes.Panes[id]; exists {
			t.Errorf("oldest pane %q was not FIFO-evicted", id)
		}
	}
	for _, id := range started[3:] {
		if model.panes.Panes[id] == nil {
			t.Errorf("recent pane %q was unexpectedly evicted", id)
		}
	}
	if !strings.Contains(renderChatPane(model.panes.Panes[ChatPaneID], 80), "Demo complete") {
		t.Fatal("streamed completion narration missing from chat")
	}
	if !strings.Contains(renderChatPane(model.panes.Panes[ChatPaneID], 80), "simulated") {
		t.Fatal("streamed narration missing")
	}
	for _, id := range started[3:] {
		pane := model.panes.Panes[id]
		if pane.Status != PaneCompleted {
			t.Errorf("pane %q status = %v, want completed", id, pane.Status)
		}
		if pane.Content == "" {
			t.Errorf("pane %q has no rendered content", id)
		}
	}
	if model.panes.Panes[started[3]].Kind != "generic" || model.panes.Panes[started[4]].Kind != "diff" || model.panes.Panes[started[7]].Kind != "diff" {
		t.Fatal("generic, edit_file, or write_file pane mapping changed")
	}
	if !containsText(model.panes.Panes[started[7]].Content, "+++ b/demo/tests/demo_test.go") {
		t.Fatal("write_file pane does not contain unified addition diff")
	}
	var call agent.ToolCall
	if err := json.Unmarshal([]byte(`{"id":"render-check","name":"read_file","arguments":{"path":"demo/src/main.go"}}`), &call); err != nil {
		t.Fatal(err)
	}
	model.handleEvent(agent.Event{Type: agent.EventToolStarted, Call: &call, ToolName: call.Name})
	model.handleEvent(agent.Event{Type: agent.EventToolArtifact, Call: &call, Data: json.RawMessage(`{"path":"demo/src/main.go","content":"package main\n"}`)})
	if rendered := renderPane(model.panes.Panes["render-check"], 60, 12, false); !containsText(rendered, "package") {
		t.Fatalf("code renderer did not render source artifact: %q", rendered)
	}
}

func containsText(value, text string) bool {
	return len(value) >= len(text) && strings.Contains(value, text)
}
