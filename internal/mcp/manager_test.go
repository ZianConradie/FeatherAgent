package mcp

import (
	"context"
	"encoding/json"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/config"
)

type echoArgs struct {
	Message string `json:"message"`
}

func newMockClientSession(t *testing.T) (*sdk.ClientSession, func()) {
	t.Helper()
	ctx := context.Background()
	server := sdk.NewServer(&sdk.Implementation{Name: "mock", Version: "1.0"}, nil)
	sdk.AddTool(server, &sdk.Tool{Name: "echo", Description: "Echo a message"}, func(ctx context.Context, req *sdk.CallToolRequest, args echoArgs) (*sdk.CallToolResult, any, error) {
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "Hi " + args.Message}}}, nil, nil
	})
	serverTransport, clientTransport := sdk.NewInMemoryTransports()
	go func() {
		_, _ = server.Connect(ctx, serverTransport, nil)
	}()
	client := sdk.NewClient(&sdk.Implementation{Name: "client", Version: "1.0"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("connect mock client: %v", err)
	}
	return session, func() { _ = session.Close() }
}

func TestManagerLoadRegistersDynamicTools(t *testing.T) {
	session, done := newMockClientSession(t)
	defer done()
	reg, err := agent.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	def := config.Integration{Description: "Mock", Transport: "http", URL: "https://mock.invalid"}
	m := NewManager(map[string]config.Integration{"mock": def}, reg, ManagerOptions{Registry: reg, Connect: func(context.Context, config.Integration) (*sdk.ClientSession, error) {
		return session, nil
	}})
	result, err := m.Load(context.Background(), "mock")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if result.Name != "mock" || len(result.Tools) != 1 || result.Tools[0] != "echo" {
		t.Fatalf("result = %+v", result)
	}
	if _, ok := reg.Get("mcp__mock__echo"); !ok {
		t.Fatalf("dynamic tool missing: %+v", reg.Specs())
	}
	tool, ok := reg.Get("mcp__mock__echo")
	if !ok {
		t.Fatal("missing dynamic tool")
	}
	output, err := tool.Execute(context.Background(), json.RawMessage(`{"message":"hi"}`))
	if err != nil || output != "Hi hi\n" {
		t.Fatalf("execute = %q, %v", output, err)
	}
	m.EndTurn()
	if reg.HasDynamic("mcp__mock__echo") {
		t.Fatal("dynamic tool still registered after EndTurn")
	}
}

func TestManagerDuplicateLoadIsRejected(t *testing.T) {
	session, done := newMockClientSession(t)
	defer done()
	reg, err := agent.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	def := config.Integration{Description: "Mock", Transport: "http", URL: "https://mock.invalid"}
	m := NewManager(map[string]config.Integration{"mock": def}, reg, ManagerOptions{Registry: reg, Connect: func(context.Context, config.Integration) (*sdk.ClientSession, error) {
		return session, nil
	}})
	if _, err := m.Load(context.Background(), "mock"); err != nil {
		t.Fatalf("first Load: %v", err)
	}
	if _, err := m.Load(context.Background(), "mock"); err == nil {
		t.Fatal("duplicate Load accepted")
	}
	m.EndTurn()
}
