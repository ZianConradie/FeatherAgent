package permissions

import (
	"context"
	"errors"
	"strings"

	"github.com/featheragent/featheragent/internal/agent"
)

// ModelClassifier asks a configured model whether an operation may proceed
// without human approval. It fails closed: malformed or empty answers are
// errors, which the manager turns into an approval request.
type ModelClassifier struct {
	Provider agent.Provider
	Model    string
	Effort   string
}

// Safe implements Classifier.
func (c *ModelClassifier) Safe(ctx context.Context, request agent.PermissionRequest) (bool, error) {
	if c == nil || c.Provider == nil {
		return false, errors.New("permission classifier provider is not configured")
	}
	prompt := "You are a security permission classifier for a coding agent. " +
		"Decide whether the tool call below can run without human approval. " +
		"Read-only inspection is ALLOW. Any write, delete, execution of unknown commands, " +
		"network mutation or other side effect is DENY. Reply with exactly ALLOW or DENY.\n\n" +
		"Tool: " + request.ToolName + "\nArguments: " + string(request.Arguments)
	stream, errs := c.Provider.Stream(ctx, agent.Request{
		Model:  c.Model,
		Effort: c.Effort,
		Messages: []agent.Message{
			{Role: "system", Content: "You classify permission requests. Reply exactly ALLOW or DENY."},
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
		return false, errors.New("permission classifier stream ended without a completed response")
	}
	return parseVerdict(text.String(), "ALLOW", "DENY")
}

// parseVerdict reads a strict ALLOW/DENY answer. Anything else is an error.
func parseVerdict(answer, allowWord, denyWord string) (bool, error) {
	answer = strings.ToUpper(strings.TrimSpace(answer))
	if answer == "" {
		return false, errors.New("classifier returned an empty answer")
	}
	allowIndex := strings.Index(answer, allowWord)
	denyIndex := strings.Index(answer, denyWord)
	switch {
	case allowIndex < 0 && denyIndex < 0:
		return false, errors.New("classifier answer did not contain " + allowWord + " or " + denyWord)
	case allowIndex >= 0 && (denyIndex < 0 || allowIndex < denyIndex):
		return true, nil
	default:
		return false, nil
	}
}
