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

func TestAutoClassifiesMCPDiscoveryWithoutAllowingServerLoad(t *testing.T) {
	manager := New(ModeAuto)
	for _, test := range []struct {
		name string
		args string
		want bool
	}{
		{name: "list integrations", args: `{}`, want: true},
		{name: "load named integration", args: `{"name":"workspace"}`, want: false},
	} {
		decision, err := manager.Authorize(context.Background(), agent.PermissionRequest{ToolName: "load_tool", Arguments: json.RawMessage(test.args)})
		if err != nil {
			t.Fatal(err)
		}
		if decision.Allowed != test.want {
			t.Errorf("%s allowed=%v, want %v (reason %q)", test.name, decision.Allowed, test.want, decision.Reason)
		}
	}
}
