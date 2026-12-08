package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/skills"
)

// SkillApprove is the mandatory approval surface for persistent skill
// mutations. It is separate from normal permission classification so Bypass
// mode cannot silently change installed skills.
type SkillApprove func(context.Context, agent.PermissionRequest) (bool, error)

type SkillTool struct {
	Manager *skills.Manager
	Approve SkillApprove
}

func (t *SkillTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{Name: "skill", Description: "Read an installed Agent Skill or, with explicit approval, create, update or delete a skill file. Use on-demand reference files for full instructions.", Parameters: json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["read","create","update","delete"]},"name":{"type":"string"},"content":{"type":"string"},"scope":{"type":"string","enum":["global","project"]},"file":{"type":"string","default":"SKILL.md"}},"required":["action","name"]}`)}
}

func (t *SkillTool) Execute(ctx context.Context, raw json.RawMessage) (string, error) {
	return t.ExecuteWithEvents(ctx, raw, nil)
}

func (t *SkillTool) ExecuteWithEvents(ctx context.Context, raw json.RawMessage, emit func(agent.ToolEvent) bool) (string, error) {
	var input struct {
		Action  string `json:"action"`
		Name    string `json:"name"`
		Content string `json:"content"`
		Scope   string `json:"scope"`
		File    string `json:"file"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return "", err
	}
	if t.Manager == nil {
		return "", errors.New("skills manager is unavailable")
	}
	input.Name = strings.TrimSpace(input.Name)
	input.File = strings.TrimSpace(input.File)
	if input.File == "" {
		input.File = skills.SkillFile
	}
	switch input.Action {
	case "read":
		skill, content, err := t.Manager.Read(input.Name, input.File)
		if err != nil {
			return "", err
		}
		shown, truncated := truncateText(content, 32<<10)
		if truncated {
			shown += "\n[skill output truncated]"
		}
		return fmt.Sprintf("skill: %s\nscope: %s\nfile: %s\ntruncated: %t\n\n%s", skill.Name, skill.Scope, input.File, truncated, shown), nil
	case "create", "update", "delete":
		if t.Approve == nil {
			return "", errors.New("persistent skill changes require interactive approval")
		}
		detail := fmt.Sprintf("action: %s\nname: %s\nscope: %s\nfile: %s", input.Action, input.Name, input.Scope, input.File)
		if input.Content != "" {
			content, truncated := truncateText(input.Content, 4000)
			if truncated {
				content += "\n[content truncated in approval preview]"
			}
			detail += "\n\n" + content
		}
		arguments, _ := json.Marshal(map[string]string{"detail": detail, "action": input.Action, "name": input.Name, "scope": input.Scope})
		allowed, err := t.Approve(ctx, agent.PermissionRequest{ToolName: "skill", Arguments: arguments})
		if err != nil {
			return "", fmt.Errorf("skill approval: %w", err)
		}
		if !allowed {
			return "", errors.New("skill change was denied")
		}
		mutation, err := t.Manager.Mutate(input.Action, input.Name, input.Scope, input.File, []byte(input.Content))
		if err != nil {
			return "", err
		}
		after := mutation.After
		if mutation.Deleted {
			after = nil
		}
		diff := unifiedDiff(mutation.Path, mutation.Before, after)
		if emit != nil {
			payload, _ := json.Marshal(map[string]any{"kind": "diff", "path": mutation.Path, "diff": diff, "content": string(after)})
			if !emit(agent.ToolEvent{Type: agent.EventToolArtifact, Data: payload}) {
				return "", ctx.Err()
			}
		}
		state := input.Action + "d"
		if input.Action == "delete" {
			state = "deleted"
		}
		return fmt.Sprintf("%s skill %q (%s scope, %s)\n%s", state, input.Name, input.Scope, mutation.Path, diff), nil
	default:
		return "", errors.New("action must be read, create, update or delete")
	}
}
