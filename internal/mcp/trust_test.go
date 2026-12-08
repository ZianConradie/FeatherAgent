package mcp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/config"
)

func writeStdioProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	project := filepath.Join(root, "project")
	integrationDir := filepath.Join(project, ".featheragent", "integrations")
	if err := os.MkdirAll(integrationDir, 0700); err != nil {
		t.Fatal(err)
	}
	body := "description: stdio\ntransport: stdio\ncommand: mock\nargs: [\"--flag\"]\n"
	if err := os.WriteFile(filepath.Join(integrationDir, "int.yaml"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", configDir)
	return project
}

func TestLocalStdioRequiresAuthorization(t *testing.T) {
	reg, err := agent.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	def := config.Integration{Description: "x", Transport: "stdio", Command: "mock", Args: []string{"--flag"}}
	m := NewManager(map[string]config.Integration{"int": def}, reg, ManagerOptions{Registry: reg})
	_, err = m.Load(context.Background(), "int")
	if err == nil || !strings.Contains(err.Error(), "requires explicit user authorization") {
		t.Fatalf("Load error = %v, want authorization requirement", err)
	}
}

func TestLocalStdioTrustAuthorizationAndModifiedConfig(t *testing.T) {
	project := writeStdioProject(t)
	cfg, err := config.Load(project)
	if err != nil {
		t.Fatal(err)
	}
	def := cfg.MCP["int"]
	if def.Transport != "stdio" {
		t.Fatalf("transport = %s", def.Transport)
	}
	trustStore := NewTrustStore(filepath.Join(t.TempDir(), "trust.json"))
	signature := integrationSignature("int", def)
	if err := trustStore.Approve(signature); err != nil {
		t.Fatal(err)
	}
	reg, err := agent.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	session, done := newMockClientSession(t)
	defer done()
	m := NewManager(map[string]config.Integration{"int": def}, reg, ManagerOptions{
		Registry:   reg,
		TrustStore: trustStore,
		Connect: func(context.Context, config.Integration) (*sdk.ClientSession, error) {
			return session, nil
		},
	})
	if _, err := m.Load(context.Background(), "int"); err != nil {
		t.Fatalf("Load with trust: %v", err)
	}

	if err := os.WriteFile(filepath.Join(project, ".featheragent", "integrations", "int.yaml"), []byte("description: stdio\ntransport: stdio\ncommand: mock2\nargs: [\"--flag\"]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg2, err := config.Load(project)
	if err != nil {
		t.Fatal(err)
	}
	def2 := cfg2.MCP["int"]
	reg2, err := agent.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	m2 := NewManager(map[string]config.Integration{"int": def2}, reg2, ManagerOptions{
		Registry:   reg2,
		TrustStore: trustStore,
	})
	_, err = m2.Load(context.Background(), "int")
	if err == nil || !strings.Contains(err.Error(), "requires explicit user authorization") {
		t.Fatalf("Load after config change = %v, want authorization requirement", err)
	}
}
