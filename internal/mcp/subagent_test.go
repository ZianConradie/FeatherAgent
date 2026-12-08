package mcp

import (
	"context"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/permissions"
)

func TestSubagentMCPPermissionInheritanceAndRegistryCleanup(t *testing.T) {
	parentPerms := permissions.New(permissions.ModePlan)
	childPerms := parentPerms.Fork()
	if got := childPerms.Mode(); got != permissions.ModePlan {
		t.Fatalf("child permission mode = %v, want %v", got, permissions.ModePlan)
	}

	def := config.Integration{Description: "mock", Transport: "http", URL: "https://mock.invalid"}
	parentReg, err := agent.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	childReg, err := agent.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	parentSession, parentDone := newMockClientSession(t)
	defer parentDone()
	childSession, childDone := newMockClientSession(t)
	defer childDone()

	parentMgr := NewManager(map[string]config.Integration{"int": def}, parentReg, ManagerOptions{
		Registry: parentReg,
		Connect: func(context.Context, config.Integration) (*sdk.ClientSession, error) {
			return parentSession, nil
		},
	})
	childMgr := NewManager(map[string]config.Integration{"int": def}, childReg, ManagerOptions{
		Registry: childReg,
		Connect: func(context.Context, config.Integration) (*sdk.ClientSession, error) {
			return childSession, nil
		},
	})

	if _, err := parentMgr.Load(context.Background(), "int"); err != nil {
		t.Fatalf("parent Load: %v", err)
	}
	if _, err := childMgr.Load(context.Background(), "int"); err != nil {
		t.Fatalf("child Load: %v", err)
	}
	dynamicName := "mcp__int__echo"
	if !parentReg.HasDynamic(dynamicName) || !childReg.HasDynamic(dynamicName) {
		t.Fatal("dynamic tools missing after load")
	}

	childMgr.EndTurn()
	if childReg.HasDynamic(dynamicName) {
		t.Fatal("child registry still has dynamic tool after EndTurn")
	}
	if !parentReg.HasDynamic(dynamicName) {
		t.Fatal("parent registry lost dynamic tool after child EndTurn")
	}
}
