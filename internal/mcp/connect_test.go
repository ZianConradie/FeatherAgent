package mcp

import (
	"context"
	"errors"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/config"
)

func TestManagerLoadConnectError(t *testing.T) {
	reg, err := agent.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	def := config.Integration{Description: "x", Transport: "http", URL: "https://example.com"}
	m := NewManager(map[string]config.Integration{"int": def}, reg, ManagerOptions{
		Registry: reg,
		Connect: func(context.Context, config.Integration) (*sdk.ClientSession, error) {
			return nil, errors.New("boom")
		},
	})
	if _, err := m.Load(context.Background(), "int"); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("Load error = %v, want boom", err)
	}
}

func TestManagerLoadConnectTimeout(t *testing.T) {
	reg, err := agent.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	def := config.Integration{Description: "x", Transport: "http", URL: "https://example.com", TimeoutSeconds: 1}
	m := NewManager(map[string]config.Integration{"int": def}, reg, ManagerOptions{
		Registry: reg,
		Connect: func(ctx context.Context, def config.Integration) (*sdk.ClientSession, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	})
	_, err = m.Load(context.Background(), "int")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Load error = %v, want DeadlineExceeded", err)
	}
}

func TestManagerLoadConnectCanceled(t *testing.T) {
	reg, err := agent.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	def := config.Integration{Description: "x", Transport: "http", URL: "https://example.com"}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m := NewManager(map[string]config.Integration{"int": def}, reg, ManagerOptions{
		Registry: reg,
		Connect: func(ctx context.Context, def config.Integration) (*sdk.ClientSession, error) {
			return nil, ctx.Err()
		},
	})
	_, err = m.Load(ctx, "int")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Load error = %v, want Canceled", err)
	}
}
