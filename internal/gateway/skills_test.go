package gateway

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/permissions"
)

func writeTestSkill(t *testing.T, root, body string) {
	t.Helper()
	dir := filepath.Join(root, "review")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: review\ndescription: "+body+"\n---\n"+body), 0600); err != nil {
		t.Fatal(err)
	}
}
func TestGatewaySkillsListReadInvokeAndSessionIsolation(t *testing.T) {
	g, dir := testGateway(t)
	first, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	second, err := g.Create(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeTestSkill(t, filepath.Join(dir, ".featheragent", "skills"), "Review the change")
	items, err := g.ListSkills(first.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range items {
		if item.Name == "review" && item.Scope == "project" && item.Description != "" {
			found = true
		}
	}
	if !found {
		t.Fatalf("project skill missing: %+v", items)
	}
	if _, err = g.ReadSkill(second.Session.ID, "review", "SKILL.md"); err == nil {
		t.Fatal("project skill leaked to another session")
	}
	doc, err := g.ReadSkill(first.Session.ID, "review", "SKILL.md")
	if err != nil || !strings.Contains(doc.Content, "Review the change") {
		t.Fatalf("read skill=%+v err=%v", doc, err)
	}
	h, err := g.InvokeSkill(context.Background(), first.Session.ID, "review", "inspect this")
	if err != nil {
		t.Fatal(err)
	}
	result := await(t, h)
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	persisted, err := g.store.Load(first.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(persisted.Messages) == 0 || !strings.Contains(persisted.Messages[0].Content, "Apply the installed Agent Skill \"review\"") {
		t.Fatalf("skill invocation did not use ordinary turn: %+v", persisted.Messages)
	}
}
func TestGatewaySkillPersistentChangesRequireBrokerApproval(t *testing.T) {
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	e := g.sessions[s.Session.ID]
	manager := e.session.Agent.Authorizer.(*permissions.Manager)
	turn := &turn{id: "skill-approval-turn", done: make(chan struct{})}
	t.Cleanup(func() {
		select {
		case <-turn.done:
		default:
			close(turn.done)
		}
		e.mu.Lock()
		if e.active == turn {
			e.active = nil
		}
		e.mu.Unlock()
	})
	e.mu.Lock()
	e.active = turn
	e.mu.Unlock()
	attachInteractionHandlers(g, e, turn)
	type approvalResult struct {
		approved bool
		err      error
	}
	done := make(chan approvalResult, 1)
	go func() {
		approved, err := manager.Broker().Approve(context.Background(), permissions.ApprovalInfo{ToolName: "skill", Reason: "persistent skill changes always require explicit approval"})
		done <- approvalResult{approved, err}
	}()
	deadline := time.After(time.Second)
	var pending []Interaction
	for len(pending) == 0 {
		pending, _ = g.PendingInteractions(s.Session.ID)
		select {
		case <-deadline:
			t.Fatal("skill approval not exposed")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	if pending[0].ToolName != "skill" || !strings.Contains(pending[0].Reason, "explicit approval") {
		t.Fatalf("unexpected interaction: %+v", pending[0])
	}
	if err := g.RespondApproval(s.Session.ID, turn.id, pending[0].ID, false); err != nil {
		t.Fatal(err)
	}
	r := <-done
	if r.err != nil || r.approved {
		t.Fatalf("denied skill mutation result approved=%v err=%v", r.approved, r.err)
	}
}

func TestReadSkillRedactsConfiguredCredential(t *testing.T) {
	g, dir := testGateway(t)
	t.Setenv("SKILL_SECRET", "SkillCredential-f0c42")
	if err := os.MkdirAll(filepath.Join(dir, ".featheragent"), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := []byte("providers:\n  test:\n    base_url: https://example.invalid/v1\n    api_key_env: SKILL_SECRET\n")
	if err := os.WriteFile(filepath.Join(dir, ".featheragent", "config.yaml"), cfg, 0600); err != nil {
		t.Fatal(err)
	}
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	writeTestSkill(t, filepath.Join(dir, ".featheragent", "skills"), "Review SkillCredential-f0c42")
	doc, err := g.ReadSkill(s.Session.ID, "review", "SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(doc.Content, "SkillCredential-f0c42") {
		t.Fatalf("skill content leaked credential: %q", doc.Content)
	}
	if !strings.Contains(doc.Content, "[REDACTED]") {
		t.Fatalf("expected credential redaction: %q", doc.Content)
	}
}

func TestInvokeSkillHonorsRestartPermissionGate(t *testing.T) {
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	writeTestSkill(t, filepath.Join(dir, ".featheragent", "skills"), "Safe invocation")
	mode := "plan"
	if err = g.UpdateConfig(context.Background(), s.Session.ID, ConfigUpdate{Scope: ConfigProject, Patch: config.ManagedPatch{Permissions: &config.Permissions{Mode: mode}}}); err != nil {
		t.Fatal(err)
	}
	if _, err = g.InvokeSkill(context.Background(), s.Session.ID, "review", "do it"); !errors.Is(err, ErrPermissionRestartRequired) {
		t.Fatalf("skill invocation bypassed stale permission gate: %v", err)
	}
}
