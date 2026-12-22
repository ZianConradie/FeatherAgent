package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/interaction"
	"github.com/featheragent/featheragent/internal/tools"
	"github.com/featheragent/featheragent/internal/tui/layout"
)

func TestPersistentTodoPaneTracksStateWithinVisiblePaneCapacity(t *testing.T) {
	model := New(nil)
	model.panes.Resize(120, 40)
	for i := 0; i < DefaultMaxPanes-2; i++ {
		if _, queued := model.panes.Add(Pane{ID: layout.ID(fmt.Sprintf("pane-%d", i)), Tool: "read_file"}); queued {
			t.Fatalf("ordinary pane %d queued below capacity", i)
		}
	}
	state, _ := json.Marshal(tools.TodoState{Revision: 1, Items: []tools.TodoItem{
		{ID: "a", Content: "Keep this unfinished", Status: tools.TodoInProgress},
		{ID: "b", Content: "Done", Status: tools.TodoCompleted},
	}})
	model.applyTodo(state)
	pane := model.panes.Panes[todoPaneID]
	if pane == nil || !pane.Persistent || !strings.Contains(pane.Content, "1/2 completed") || !strings.Contains(pane.Content, "Keep this unfinished") {
		t.Fatalf("todo pane = %+v", pane)
	}
	if got := model.panes.toolCount(); got != DefaultMaxPanes-2 {
		t.Fatalf("todo pane counted against capacity: %d", got)
	}
	if _, queued := model.panes.Add(Pane{ID: "overflow", Tool: "read_file"}); !queued {
		t.Fatal("ordinary capacity was silently widened by the todo pane")
	}
	if expired := model.panes.Expire(model.panes.now().Add(DefaultTimeout)); len(expired) != 0 {
		t.Fatalf("running panes expired: %v", expired)
	}
	if model.panes.Panes[todoPaneID] == nil {
		t.Fatal("todo pane expired")
	}

	done, _ := json.Marshal(tools.TodoState{Revision: 2, Items: []tools.TodoItem{
		{ID: "a", Content: "Done", Status: tools.TodoCompleted},
		{ID: "b", Content: "Cancelled", Status: tools.TodoCancelled},
	}})
	model.applyTodo(done)
	if model.panes.Panes[todoPaneID] != nil {
		t.Fatal("todo pane stayed open after every task finished")
	}
}

func TestClarificationCollectsSequentialAnswersAndCancellation(t *testing.T) {
	broker := interaction.NewBroker()
	model := New(nil)
	model.clarifications = broker
	model.panes.Resize(100, 30)
	done := make(chan []string, 1)
	go func() {
		answers, _ := broker.Ask(context.Background(), []interaction.Question{
			{Question: "Choose one", Choices: []string{"Alpha", "Beta"}, Recommendation: "Beta"},
			{Question: "Anything else?"},
		})
		done <- answers
	}()

	var request *interaction.Request
	select {
	case request = <-broker.Requests():
	case <-time.After(2 * time.Second):
		t.Fatal("clarification request not delivered")
	}
	model.startClarification(request)
	if model.focus != clarifyPaneID || !strings.Contains(model.panes.Panes[clarifyPaneID].Content, "Question 1/2") {
		t.Fatalf("clarification pane = %+v", model.panes.Panes[clarifyPaneID])
	}
	model.input.SetValue("2")
	model.answerClarification()
	if model.clarification == nil || !strings.Contains(model.panes.Panes[clarifyPaneID].Content, "Question 2/2") {
		t.Fatal("numeric choice did not advance to the second question")
	}
	model.input.SetValue("custom text")
	model.answerClarification()
	select {
	case answers := <-done:
		if len(answers) != 2 || answers[0] != "Beta" || answers[1] != "custom text" {
			t.Fatalf("answers = %v", answers)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("answers were not submitted")
	}
	if model.clarification != nil || model.panes.Panes[clarifyPaneID] != nil {
		t.Fatal("clarification pane stayed open after completion")
	}

	model.startClarification(&interaction.Request{Questions: []interaction.Question{{Question: "Cancel?"}}})
	model.handleClarificationKey(tea.KeyMsg{Type: tea.KeyEsc})
	if model.clarification != nil || model.panes.Panes[clarifyPaneID] != nil {
		t.Fatal("clarification pane stayed open after cancellation")
	}
}

func TestMilestone7PaneRoutingAndClickableURLs(t *testing.T) {
	for _, test := range []struct {
		tool string
		args string
		want bool
	}{
		{"web_search", `{"query":"q"}`, true},
		{"web_extract", `{"url":"https://example.com"}`, true},
		{"web_fetch", `{"url":"https://example.com"}`, true},
		{"web_browse", `{"url":"https://example.com"}`, true},
		{"web_crawl", `{"action":"run","url":"https://example.com"}`, true},
		{"web_recall", `{"action":"search","query":"q"}`, true},
		{"web_capabilities", `{}`, true},
		{"memory", `{"action":"read"}`, true},
		{"skill", `{"action":"read","name":"featheragent"}`, false},
		{"skill", `{"action":"create","name":"x"}`, true},
		{"todo", `{"todos":[]}`, false},
		{"ask_user", `{"questions":[]}`, false},
		{"session_search", `{}`, false},
		{"process", `{"id":"p"}`, false},
		{"load_tool", `{"name":"mock"}`, false},
		{"mcp__mock__echo", `{"message":"hi"}`, true},
	} {
		if got := paneCreatesNormalPane(test.tool, json.RawMessage(test.args)); got != test.want {
			t.Errorf("paneCreatesNormalPane(%s) = %v, want %v", test.tool, got, test.want)
		}
	}
	urls := paneURLs("query: q\nresults: 1\n1. Title\n   https://example.com/a\n   snippet")
	if urls[3] != "https://example.com/a" {
		t.Fatalf("clickable URL mapping = %+v", urls)
	}
	var pane *Pane
	model := New(nil)
	model.handleEvent(agent.Event{Type: agent.EventToolStarted, ToolName: "web_search", Call: &agent.ToolCall{ID: "search", Name: "web_search", Arguments: json.RawMessage(`{"query":"q"}`)}})
	pane = model.panes.Panes["search"]
	if pane == nil || pane.Kind != "websearch" {
		t.Fatalf("search pane = %+v", pane)
	}
	model.handleEvent(agent.Event{Type: agent.EventToolStarted, ToolName: "mcp__mock__echo", Call: &agent.ToolCall{ID: "mcp1", Name: "mcp__mock__echo", Arguments: json.RawMessage(`{"message":"hi"}`)}})
	pane = model.panes.Panes["mcp1"]
	if pane == nil || pane.Kind != "generic" || pane.Tool != "mcp__mock__echo" {
		t.Fatalf("dynamic MCP pane = %+v", pane)
	}
	model.handleEvent(agent.Event{Type: agent.EventToolStarted, ToolName: "load_tool", Call: &agent.ToolCall{ID: "load", Name: "load_tool", Arguments: json.RawMessage(`{"name":"mock"}`)}})
	if pane := model.panes.Panes["load"]; pane != nil {
		t.Fatalf("load_tool created a pane: %+v", pane)
	}
}

func TestMilestone9WebPanesUseToolSpecificTitlesAndKinds(t *testing.T) {
	model := New(nil)
	cases := []struct {
		tool, args, wantKind, wantTitle string
	}{
		{"web_extract", `{"url":"https://example.com/a"}`, "markdown", "https://example.com/a"},
		{"web_browse", `{"session":"work"}`, "markdown", "work"},
		{"web_crawl", `{"job_id":"crawl-1","action":"status"}`, "markdown", "crawl-1"},
		{"web_recall", `{"action":"recall","document_id":"doc-1"}`, "generic", "recall: doc-1"},
		{"web_capabilities", `{}`, "generic", "web capabilities"},
	}
	for i, tc := range cases {
		callID := fmt.Sprintf("m9-%d", i)
		model.handleEvent(agent.Event{Type: agent.EventToolStarted, ToolName: tc.tool, Call: &agent.ToolCall{ID: callID, Name: tc.tool, Arguments: json.RawMessage(tc.args)}})
		pane := model.panes.Panes[layout.ID(callID)]
		if pane == nil || pane.Kind != tc.wantKind || pane.Title != tc.wantTitle {
			t.Errorf("%s pane = %+v, want kind %q title %q", tc.tool, pane, tc.wantKind, tc.wantTitle)
		}
	}
}
