package permissions

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
)

func TestPlanDeniesMCPLoadAndDynamicTools(t *testing.T) {
	manager := New(ModePlan)
	for _, name := range []string{"load_tool", "mcp__mock__echo"} {
		decision, err := manager.Authorize(context.Background(), agent.PermissionRequest{ToolName: name, Arguments: json.RawMessage(`{}`)})
		if err != nil {
			t.Fatal(err)
		}
		if decision.Allowed {
			t.Fatalf("%s allowed in plan mode", name)
		}
	}
}

func TestBypassAllowsMCPLoadAndDynamicTools(t *testing.T) {
	manager := New(ModeBypass)
	for _, name := range []string{"load_tool", "mcp__mock__echo"} {
		decision, err := manager.Authorize(context.Background(), agent.PermissionRequest{ToolName: name, Arguments: json.RawMessage(`{}`)})
		if err != nil {
			t.Fatal(err)
		}
		if !decision.Allowed {
			t.Fatalf("%s denied in bypass mode", name)
		}
	}
}
