package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/permissions"
	"github.com/featheragent/featheragent/internal/sessions"
)

func modelWithPermissions(mode permissions.Mode) (*Model, *permissions.Manager) {
	manager := permissions.New(mode)
	broker := manager.Broker()
	manager.SetPrompter(broker)
	return New(&sessions.Runtime{Agent: agent.Runtime{Authorizer: manager}}), manager
}

func waitForApproval(t *testing.T, model *Model) {
	t.Helper()
	done := make(chan tea.Msg, 1)
	go func() { done <- model.waitApproval()() }()
	select {
	case msg := <-done:
		model.Update(msg)
	case <-time.After(time.Second):
		t.Fatal("approval request was not delivered")
	}
	if model.approval == nil || model.overlay == "" {
		t.Fatal("approval overlay did not open")
	}
}

func TestApprovalOverlayApprovesAndDenies(t *testing.T) {
	for _, test := range []struct {
		name     string
		key      tea.KeyMsg
		expected bool
	}{
		{"approve", tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}}, true},
		{"deny", tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}}, false},
		{"escape denies", tea.KeyMsg{Type: tea.KeyEsc}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			model, manager := modelWithPermissions(permissions.ModeManual)
			decided := make(chan bool, 1)
			go func() {
				allowed, _ := manager.Broker().Approve(context.Background(), permissions.ApprovalInfo{ToolName: "terminal", Arguments: `{"command":"ls"}`, Reason: "manual mode"})
				decided <- allowed
			}()
			waitForApproval(t, model)
			if !strings.Contains(model.overlay, "terminal") || !strings.Contains(model.overlay, "manual mode") {
				t.Fatalf("overlay = %q", model.overlay)
			}
			model.Update(test.key)
			if allowed := <-decided; allowed != test.expected {
				t.Fatalf("approval decision = %v, want %v", allowed, test.expected)
			}
			if model.approval != nil || model.overlay != "" {
				t.Fatal("approval state was not cleared")
			}
		})
	}
}

func TestPermissionCommandSwitchesModes(t *testing.T) {
	model, manager := modelWithPermissions(permissions.ModeManual)
	model.handleInput("/permissions plan")
	if manager.Mode() != permissions.ModePlan {
		t.Fatalf("mode = %s, want plan", manager.Mode())
	}
	model.handleInput("/permissions")
	if !strings.Contains(model.overlay, "Permission mode: plan") {
		t.Fatalf("permissions overlay = %q", model.overlay)
	}
	model.handleInput("/permissions yolo")
	if manager.Mode() != permissions.ModePlan {
		t.Fatalf("invalid mode changed permissions to %s", manager.Mode())
	}
	if !strings.Contains(model.overlay, "unknown permission mode") {
		t.Fatalf("invalid mode overlay = %q", model.overlay)
	}
}
