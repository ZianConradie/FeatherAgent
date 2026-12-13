package mcp

import (
	"context"
	"encoding/json"
	"fmt"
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

func TestManagerLiveEnabledStateControlsLoading(t *testing.T) {
	for _, tc := range []struct {
		name             string
		initial, changed bool
		wantErr          bool
	}{
		{"disable enabled", true, false, true}, {"enable disabled", false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session, done := newMockClientSession(t)
			defer done()
			reg, _ := agent.NewRegistry()
			def := config.Integration{Description: "mock", Transport: "http", URL: "https://mock.invalid", Enabled: &tc.initial}
			calls := 0
			m := NewManager(map[string]config.Integration{"mock": def}, reg, ManagerOptions{Registry: reg, Connect: func(context.Context, config.Integration) (*sdk.ClientSession, error) { calls++; return session, nil }})
			if err := m.SetEnabled("mock", tc.changed); err != nil {
				t.Fatal(err)
			}
			_, err := m.Load(context.Background(), "mock")
			if (err != nil) != tc.wantErr {
				t.Fatalf("Load error=%v wantErr=%v", err, tc.wantErr)
			}
			if tc.wantErr && calls != 0 {
				t.Fatalf("disabled integration connected %d times", calls)
			}
			if !tc.wantErr && !reg.HasDynamic("mcp__mock__echo") {
				t.Fatal("enabled integration did not register tool")
			}
			m.EndTurn()
		})
	}
}

func TestManagerConnectionFailureCanRetry(t *testing.T) {
	reg, _ := agent.NewRegistry()
	attempts := 0
	session, done := newMockClientSession(t)
	defer done()
	def := config.Integration{Description: "retry", Transport: "http", URL: "https://mock.invalid"}
	m := NewManager(map[string]config.Integration{"mock": def}, reg, ManagerOptions{Registry: reg, Connect: func(context.Context, config.Integration) (*sdk.ClientSession, error) {
		attempts++
		if attempts == 1 {
			return nil, fmt.Errorf("temporary secret failure")
		}
		return session, nil
	}})
	if _, err := m.Load(context.Background(), "mock"); err == nil {
		t.Fatal("expected initial connection failure")
	}
	if got := m.List()[0].LastError; got == "" {
		t.Fatal("failed connection status lacks error")
	}
	if _, err := m.Load(context.Background(), "mock"); err != nil {
		t.Fatalf("retry failed: %v", err)
	}
	if attempts != 2 {
		t.Fatalf("attempts=%d", attempts)
	}
	m.EndTurn()
}
