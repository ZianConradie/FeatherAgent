package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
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

func TestLoadToolListsIntegrationsWithoutConnecting(t *testing.T) {
	reg, err := agent.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	session, done := newMockClientSession(t)
	defer done()
	connects := 0
	disabled := false
	defs := map[string]config.Integration{
		"mock":     {Description: "Mock integration", Transport: "http", URL: "https://mock.invalid"},
		"second":   {Description: "Second integration", Transport: "http", URL: "https://second.invalid"},
		"disabled": {Description: "Disabled integration", Transport: "http", URL: "https://disabled.invalid", Enabled: &disabled},
	}
	m := NewManager(defs, reg, ManagerOptions{
		Registry: reg,
		Connect: func(context.Context, config.Integration) (*sdk.ClientSession, error) {
			connects++
			return session, nil
		},
	})
	// Ordinary manager inspection must not connect or list server tools.
	_ = m.Index()
	_ = m.List()
	if connects != 0 {
		t.Fatalf("ordinary inspection connected %d times", connects)
	}
	tool, ok := reg.Get("load_tool")
	if !ok {
		t.Fatal("load_tool missing")
	}
	output, err := tool.Execute(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("list integrations: %v", err)
	}
	if !strings.Contains(output, "mock: Mock integration") || !strings.Contains(output, "second: Second integration") {
		t.Fatalf("listing output = %q", output)
	}
	if strings.Contains(output, "disabled") {
		t.Fatalf("listing advertised disabled integration: %q", output)
	}
	if connects != 0 {
		t.Fatalf("discovery listing connected %d times", connects)
	}
	// Disabling an integration removes it from explicit discovery without connecting.
	if err := m.SetEnabled("second", false); err != nil {
		t.Fatal(err)
	}
	output, err = tool.Execute(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("list after disable: %v", err)
	}
	if strings.Contains(output, "second") || !strings.Contains(output, "mock: Mock integration") {
		t.Fatalf("listing after disable = %q", output)
	}
	if connects != 0 {
		t.Fatalf("listing after disable connected %d times", connects)
	}
	// An actual load still connects, discovers tools and registers them.
	output, err = tool.Execute(context.Background(), json.RawMessage(`{"name":"mock"}`))
	if err != nil {
		t.Fatalf("load integration: %v", err)
	}
	if connects != 1 || !strings.Contains(output, "loaded integration mock") || !strings.Contains(output, "- echo") {
		t.Fatalf("load output=%q connects=%d", output, connects)
	}
	if !reg.HasDynamic("mcp__mock__echo") {
		t.Fatal("dynamic MCP tool not registered")
	}
	m.EndTurn()
	if reg.HasDynamic("mcp__mock__echo") {
		t.Fatal("dynamic MCP tool survived EndTurn")
	}
}

func TestLoadToolEmptyDiscoveryMessages(t *testing.T) {
	disabled := false
	for _, tc := range []struct {
		name string
		defs map[string]config.Integration
		want string
	}{
		{"none configured", nil, "No MCP integrations configured."},
		{"all disabled", map[string]config.Integration{
			"disabled": {Description: "Disabled", Transport: "http", URL: "https://disabled.invalid", Enabled: &disabled},
		}, "No MCP integrations enabled."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg, err := agent.NewRegistry()
			if err != nil {
				t.Fatal(err)
			}
			_ = NewManager(tc.defs, reg, ManagerOptions{Registry: reg})
			tool, ok := reg.Get("load_tool")
			if !ok {
				t.Fatal("load_tool missing")
			}
			output, err := tool.Execute(context.Background(), json.RawMessage(`{}`))
			if err != nil || output != tc.want {
				t.Fatalf("discovery output = %q, %v; want %q", output, err, tc.want)
			}
		})
	}
}

func TestLoadToolRejectsMalformedAndUnknownRequests(t *testing.T) {
	reg, err := agent.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	def := config.Integration{Description: "mock", Transport: "http", URL: "https://mock.invalid"}
	_ = NewManager(map[string]config.Integration{"mock": def}, reg, ManagerOptions{Registry: reg})
	tool, ok := reg.Get("load_tool")
	if !ok {
		t.Fatal("load_tool missing")
	}
	if _, err := tool.Execute(context.Background(), json.RawMessage(`not-json`)); err == nil {
		t.Fatal("malformed load_tool request succeeded")
	}
	if _, err := tool.Execute(context.Background(), json.RawMessage(`{"name":"missing"}`)); err == nil {
		t.Fatal("unknown integration load succeeded")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	reg2, err := agent.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	m2 := NewManager(map[string]config.Integration{"mock": def}, reg2, ManagerOptions{
		Registry: reg2,
		Connect: func(ctx context.Context, _ config.Integration) (*sdk.ClientSession, error) {
			return nil, ctx.Err()
		},
	})
	if _, err := m2.Load(ctx, "mock"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled load error = %v, want context.Canceled", err)
	}
}

func TestManagerConcurrentDisableAbortsInFlightLoad(t *testing.T) {
	reg, err := agent.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	session, done := newMockClientSession(t)
	defer done()
	started := make(chan struct{})
	release := make(chan struct{})
	def := config.Integration{Description: "mock", Transport: "http", URL: "https://mock.invalid"}
	m := NewManager(map[string]config.Integration{"mock": def}, reg, ManagerOptions{
		Registry: reg,
		Connect: func(context.Context, config.Integration) (*sdk.ClientSession, error) {
			close(started)
			<-release
			return session, nil
		},
	})
	loadErr := make(chan error, 1)
	go func() {
		_, err := m.Load(context.Background(), "mock")
		loadErr <- err
	}()
	<-started
	if err := m.SetEnabled("mock", false); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-loadErr; err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("load error = %v, want disabled", err)
	}
	if reg.HasDynamic("mcp__mock__echo") {
		t.Fatal("disabled integration registered dynamic tools")
	}
	for _, status := range m.List() {
		if status.State == "loaded" || status.ToolCount != 0 {
			t.Fatalf("disabled integration retained loaded state: %+v", status)
		}
	}
}

func TestManagerConcurrentLoadRejectsDuplicate(t *testing.T) {
	reg, err := agent.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	session, done := newMockClientSession(t)
	defer done()
	started := make(chan struct{})
	release := make(chan struct{})
	var connects atomic.Int32
	def := config.Integration{Description: "mock", Transport: "http", URL: "https://mock.invalid"}
	m := NewManager(map[string]config.Integration{"mock": def}, reg, ManagerOptions{
		Registry: reg,
		Connect: func(context.Context, config.Integration) (*sdk.ClientSession, error) {
			if connects.Add(1) == 1 {
				close(started)
			}
			<-release
			return session, nil
		},
	})
	first := make(chan error, 1)
	go func() {
		_, err := m.Load(context.Background(), "mock")
		first <- err
	}()
	<-started
	if _, err := m.Load(context.Background(), "mock"); err == nil || !strings.Contains(err.Error(), "already loading") {
		t.Fatalf("concurrent duplicate Load error = %v, want already loading", err)
	}
	if got := connects.Load(); got != 1 {
		t.Fatalf("connect calls = %d, want 1", got)
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatalf("first Load: %v", err)
	}
	if !reg.HasDynamic("mcp__mock__echo") {
		t.Fatal("dynamic tool missing after first Load")
	}
	m.EndTurn()
	if reg.HasDynamic("mcp__mock__echo") {
		t.Fatal("dynamic tool survived EndTurn")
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
