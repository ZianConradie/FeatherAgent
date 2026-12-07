// Package service classifies long-running terminal commands with a configured
// model. A command that requests a timeout above 600 seconds is backgrounded
// only when the classifier says it is a service.
package service

import (
	"context"
	"errors"
	"strings"

	"github.com/featheragent/featheragent/internal/agent"
)

// ModelClassifier implements tools.ServiceClassifier using a chat model.
type ModelClassifier struct {
	Provider agent.Provider
	Model    string
	Effort   string
}

// ClassifyService asks the model whether command is a long-running service.
func (c *ModelClassifier) ClassifyService(ctx context.Context, command, workdir string) (bool, error) {
	if c == nil || c.Provider == nil {
		return false, errors.New("service classifier provider is not configured")
	}
	prompt := "Decide whether this terminal command starts a long-running service (a server, daemon, watcher or similar) " +
		"rather than a bounded command. Reply with exactly SERVICE or COMMAND.\n\n" +
		"Working directory: " + workdir + "\nCommand: " + command
	stream, errs := c.Provider.Stream(ctx, agent.Request{
		Model:  c.Model,
		Effort: c.Effort,
		Messages: []agent.Message{
			{Role: "system", Content: "You classify terminal commands. Reply exactly SERVICE or COMMAND."},
			{Role: "user", Content: prompt},
		},
	})
	var text strings.Builder
	finished := false
	for stream != nil || errs != nil {
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case event, ok := <-stream:
			if !ok {
				stream = nil
				continue
			}
			text.WriteString(event.TextDelta)
			finished = finished || event.Finish
		case err, ok := <-errs:
			if !ok {
				errs = nil
			} else if err != nil {
				return false, err
			}
		}
	}
	if !finished {
		return false, errors.New("service classifier stream ended without a completed response")
	}
	answer := strings.ToUpper(strings.TrimSpace(text.String()))
	switch {
	case strings.Contains(answer, "SERVICE"):
		return true, nil
	case strings.Contains(answer, "COMMAND"):
		return false, nil
	default:
		return false, errors.New("service classifier did not answer SERVICE or COMMAND")
	}
}
