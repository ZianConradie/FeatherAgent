package tools

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/permissions"
	"github.com/featheragent/featheragent/internal/skills"
)

func TestSkillMutationsRequireExplicitApprovalEvenInBypassMode(t *testing.T) {
	root := t.TempDir()
	manager, err := skills.NewManager(root)
	if err != nil {
		t.Fatal(err)
	}
	original := "---\nname: review\ndescription: Review changes\n---\n# Review\n"
	if _, err := manager.Mutate("create", "review", skills.ScopeProject, skills.SkillFile, []byte(original)); err != nil {
		t.Fatal(err)
	}
	tool := &SkillTool{Manager: manager}
	update := json.RawMessage(`{"action":"update","name":"review","scope":"project","content":"---\nname: review\ndescription: Review changes\n---\n# Updated\n"}`)

	// Bypass still authorizes ordinary side effects, but it must never bypass
	// the skill tool's separate persistent-change approval.
	decision, err := permissions.New(permissions.ModeBypass).Authorize(context.Background(), agent.PermissionRequest{ToolName: "skill", Arguments: update})
	if err != nil || !decision.Allowed {
		t.Fatalf("bypass decision = %+v, %v", decision, err)
	}
	if _, err := tool.Execute(context.Background(), update); err == nil {
		t.Fatal("skill update succeeded without an approval surface")
	}
	if _, content, err := manager.Read("review", skills.SkillFile); err != nil || content != original {
		t.Fatalf("skill changed without approval: %q, %v", content, err)
	}

	calls := 0
	tool.Approve = func(context.Context, agent.PermissionRequest) (bool, error) {
		calls++
		return false, nil
	}
	if _, err := tool.Execute(context.Background(), update); err == nil {
		t.Fatal("skill update succeeded after approval was denied")
	}
	if calls != 1 {
		t.Fatalf("approval calls = %d, want 1", calls)
	}
	if _, content, err := manager.Read("review", skills.SkillFile); err != nil || content != original {
		t.Fatalf("denied skill update changed content: %q, %v", content, err)
	}

	tool.Approve = func(context.Context, agent.PermissionRequest) (bool, error) {
		calls++
		return true, nil
	}
	if _, err := tool.Execute(context.Background(), update); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("approval calls = %d, want 2", calls)
	}
	if _, content, err := manager.Read("review", skills.SkillFile); err != nil || content == original {
		t.Fatalf("approved skill update was not applied: %q, %v", content, err)
	}
}
