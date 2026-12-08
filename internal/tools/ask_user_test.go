package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/interaction"
)

func TestAskUserPausesForSequentialAnswers(t *testing.T) {
	broker := interaction.NewBroker()
	tool := &AskUserTool{Broker: broker}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan struct {
		output string
		err    error
	}, 1)
	var events []agent.ToolEvent
	go func() {
		output, err := tool.ExecuteWithEvents(ctx, json.RawMessage(`{"questions":[{"question":"Which database?","choices":["Postgres","SQLite"],"recommendation":"SQLite"},{"question":"Which region?"}]}`), func(event agent.ToolEvent) bool {
			events = append(events, event)
			return true
		})
		done <- struct {
			output string
			err    error
		}{output, err}
	}()

	var request *interaction.Request
	select {
	case request = <-broker.Requests():
	case <-ctx.Done():
		t.Fatal("clarification request not delivered")
	}
	if len(request.Questions) != 2 || request.Questions[0].Recommendation != "SQLite" {
		t.Fatalf("request = %+v", request)
	}
	request.Respond([]string{"SQLite", "eu-west custom"})
	select {
	case result := <-done:
		if result.err != nil {
			t.Fatal(result.err)
		}
		if !strings.Contains(result.output, "Which database?") || !strings.Contains(result.output, "eu-west custom") {
			t.Fatalf("answer output = %q", result.output)
		}
	case <-ctx.Done():
		t.Fatal("ask_user did not resume after answers")
	}
	if len(events) != 1 || events[0].Type != agent.EventClarification {
		t.Fatalf("clarification events = %+v", events)
	}
}

func TestAskUserFailsClosedWithoutClientOrOnCancellation(t *testing.T) {
	tool := &AskUserTool{}
	if _, err := tool.Execute(context.Background(), json.RawMessage(`{"questions":[{"question":"Continue?"}]}`)); err == nil {
		t.Fatal("ask_user succeeded without an interactive client")
	}
	if _, err := tool.Execute(context.Background(), json.RawMessage(`{"questions":[]}`)); err == nil {
		t.Fatal("ask_user accepted zero questions")
	}
	var tooMany []map[string]string
	for i := 0; i < 6; i++ {
		tooMany = append(tooMany, map[string]string{"question": "q"})
	}
	raw, _ := json.Marshal(map[string]any{"questions": tooMany})
	if _, err := tool.Execute(context.Background(), raw); err == nil {
		t.Fatal("ask_user accepted six questions")
	}

	broker := interaction.NewBroker()
	tool = &AskUserTool{Broker: broker}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := tool.Execute(ctx, json.RawMessage(`{"questions":[{"question":"Continue?"}]}`))
		done <- err
	}()
	var request *interaction.Request
	select {
	case request = <-broker.Requests():
	case <-time.After(2 * time.Second):
		t.Fatal("clarification request not delivered")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled clarification = %v", err)
		}
		if !request.Cancelled() {
			t.Fatal("cancelled request was not marked cancelled")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled clarification did not return")
	}
}
