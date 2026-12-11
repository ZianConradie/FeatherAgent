package config

import (
	"os"
	"path/filepath"
	"testing"
)

func writeIntegrationFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadDiscoversGlobalAndProjectIntegrations(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "user-config"))
	globalDir := filepath.Join(root, "user-config", "featheragent")
	project := filepath.Join(root, "project")
	if err := os.MkdirAll(globalDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(project, ".featheragent"), 0700); err != nil {
		t.Fatal(err)
	}
	writeIntegrationFile(t, filepath.Join(globalDir, "integrations"), "global-one.yaml", "description: Global one\ntransport: http\nurl: https://example.com/mcp\n")
	writeIntegrationFile(t, filepath.Join(project, ".featheragent", "integrations"), "project-two.yml", "description: Project two\ntransport: stdio\ncommand: mock\nargs: [\"--flag\"]\nenv:\n  MOCK_TOKEN: env:MOCK_TOKEN\n")
	cfg, err := Load(project)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.MCP["global-one"]; !ok {
		t.Fatalf("global integration missing: %+v", cfg.MCP)
	}
	if cfg.MCP["global-one"].Transport != "http" || cfg.MCP["global-one"].URL != "https://example.com/mcp" {
		t.Fatalf("global integration = %+v", cfg.MCP["global-one"])
	}
	if _, ok := cfg.MCP["project-two"]; !ok {
		t.Fatalf("project integration missing: %+v", cfg.MCP)
	}
	if cfg.MCP["project-two"].Command != "mock" || len(cfg.MCP["project-two"].Args) != 1 || cfg.MCP["project-two"].Args[0] != "--flag" {
		t.Fatalf("project stdio integration = %+v", cfg.MCP["project-two"])
	}
}

func TestIntegrationValidation(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
	}{
		{"invalid name", Config{MCP: map[string]Integration{"bad name": {}}}},
		{"missing description", Config{MCP: map[string]Integration{"int": {}}}},
		{"missing transport", Config{MCP: map[string]Integration{"int": {Description: "x"}}}},
		{"bad transport", Config{MCP: map[string]Integration{"int": {Description: "x", Transport: "ftp"}}}},
		{"stdio missing command", Config{MCP: map[string]Integration{"int": {Description: "x", Transport: "stdio"}}}},
		{"stdio with headers", Config{MCP: map[string]Integration{"int": {Description: "x", Transport: "stdio", Command: "x", Headers: map[string]string{"X": "env:Y"}}}}},
		{"http missing url", Config{MCP: map[string]Integration{"int": {Description: "x", Transport: "http"}}}},
		{"http bad url", Config{MCP: map[string]Integration{"int": {Description: "x", Transport: "http", URL: "ftp://example.com"}}}},
		{"bad env reference", Config{MCP: map[string]Integration{"int": {Description: "x", Transport: "stdio", Command: "x", Env: map[string]string{"TOKEN": "secret"}}}}},
		{"bad header reference", Config{MCP: map[string]Integration{"int": {Description: "x", Transport: "http", URL: "https://example.com", Headers: map[string]string{"X": "secret"}}}}},
		{"timeout too large", Config{MCP: map[string]Integration{"int": {Description: "x", Transport: "stdio", Command: "x", TimeoutSeconds: 301}}}},
	}
	for _, tc := range cases {
		if err := tc.cfg.Validate(); err == nil {
			t.Fatalf("%s accepted", tc.name)
		}
	}
}

func TestIntegrationCredentialSeparation(t *testing.T) {
	cfg := Config{MCP: map[string]Integration{"int": {Description: "x", Transport: "http", URL: "https://example.com", Headers: map[string]string{"X": "secret"}}}}
	if err := cfg.Validate(); err == nil {
		t.Fatal("literal header value accepted")
	}
	cfg = Config{MCP: map[string]Integration{"int": {Description: "x", Transport: "stdio", Command: "x", Env: map[string]string{"TOKEN": "secret"}}}}
	if err := cfg.Validate(); err == nil {
		t.Fatal("literal env value accepted")
	}
}
