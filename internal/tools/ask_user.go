package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/interaction"
)

// AskUserTool pauses the turn for up to five clarification questions. It has
// no fallback answer and fails closed when no interactive client is attached.
type AskUserTool struct{ Broker *interaction.Broker }

func (t *AskUserTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{Name: "ask_user", Description: "Ask one to five clarification questions with optional choices and recommendations. Free-form answers are always accepted. Pauses until the user answers.", Parameters: json.RawMessage(`{"type":"object","properties":{"questions":{"type":"array","minItems":1,"maxItems":5,"items":{"type":"object","properties":{"question":{"type":"string"},"choices":{"type":"array","items":{"type":"string"}},"recommendation":{"type":"string"}},"required":["question"]}}},"required":["questions"]}`)}
}

func (t *AskUserTool) Execute(ctx context.Context, raw json.RawMessage) (string, error) {
	return t.ExecuteWithEvents(ctx, raw, nil)
}

func (t *AskUserTool) ExecuteWithEvents(ctx context.Context, raw json.RawMessage, emit func(agent.ToolEvent) bool) (string, error) {
	var input struct {
		Questions []interaction.Question `json:"questions"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return "", err
	}
	if len(input.Questions) < 1 || len(input.Questions) > 5 {
		return "", errors.New("ask_user requires between one and five questions")
	}
	for i := range input.Questions {
		input.Questions[i].Question = strings.TrimSpace(input.Questions[i].Question)
		if input.Questions[i].Question == "" {
			return "", errors.New("question text must not be empty")
		}
		if len(input.Questions[i].Choices) > 9 {
			return "", errors.New("each question may have at most nine choices")
		}
		for j := range input.Questions[i].Choices {
			input.Questions[i].Choices[j] = strings.TrimSpace(input.Questions[i].Choices[j])
		}
		input.Questions[i].Recommendation = strings.TrimSpace(input.Questions[i].Recommendation)
	}
	if t.Broker == nil {
		return "", errors.New("ask_user requires an interactive client")
	}
	if emit != nil {
		payload, _ := json.Marshal(map[string]any{"questions": input.Questions})
		if !emit(agent.ToolEvent{Type: agent.EventClarification, Data: payload}) {
			return "", ctx.Err()
		}
	}
	answers, err := t.Broker.Ask(ctx, input.Questions)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	out.WriteString("answers:\n")
	for i, question := range input.Questions {
		fmt.Fprintf(&out, "%d. %s\n   %s\n", i+1, question.Question, answers[i])
	}
	return strings.TrimRight(out.String(), "\n"), nil
}
