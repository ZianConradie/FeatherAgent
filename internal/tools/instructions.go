package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/featheragent/featheragent/internal/agent"
)

// InstructionTool exposes the exact instruction snapshot currently applied
// to this runtime without granting access to unrelated project files.
type InstructionTool struct {
	Active func() (content string, files []string, err error)
}

func (t *InstructionTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{Name: "project_instructions", Description: "Inspect active FEATHER.md and AGENTS.md project instructions and their scopes.", Parameters: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)}
}

func (t *InstructionTool) Execute(_ context.Context, _ json.RawMessage) (string, error) {
	if t == nil || t.Active == nil {
		return "", fmt.Errorf("project instruction discovery is unavailable")
	}
	content, files, err := t.Active()
	if err != nil {
		return "", err
	}
	if len(files) == 0 {
		return "No project instruction files are active.", nil
	}
	var out strings.Builder
	out.WriteString("Active project instruction files:\n")
	for _, file := range files {
		fmt.Fprintf(&out, "- %s\n", file)
	}
	out.WriteString("\n")
	out.WriteString(content)
	return out.String(), nil
}
