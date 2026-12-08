package mcp

import (
	"fmt"
	"strings"
	"testing"

	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/web"
)

func TestBoundMCPOutputLineLimit(t *testing.T) {
	var out strings.Builder
	for i := 0; i < 2500; i++ {
		fmt.Fprintf(&out, "line %d\n", i)
	}
	input := out.String()

	expectedBody, _, _, truncated := web.Paginate(input, 1, maxMCPModelOutputLines, maxMCPModelOutputBytes)
	expected := expectedBody
	if truncated {
		expected += "\n[output limited; request next_offset for more]"
	}
	got := boundMCPOutput(input)
	if got != expected {
		t.Fatalf("boundMCPOutput mismatch:\ngot  %q\nwant %q", got, expected)
	}
	if !strings.Contains(got, "[output limited; request next_offset for more]") {
		t.Fatal("missing truncation notice")
	}
}

func TestBoundMCPOutputByteLimit(t *testing.T) {
	var out strings.Builder
	for i := 0; i < 2000; i++ {
		fmt.Fprintf(&out, "line %04d %s\n", i, strings.Repeat("x", 40))
	}
	input := out.String()

	expectedBody, _, _, truncated := web.Paginate(input, 1, maxMCPModelOutputLines, maxMCPModelOutputBytes)
	expected := expectedBody
	if truncated {
		expected += "\n[output limited; request next_offset for more]"
	}
	got := boundMCPOutput(input)
	if got != expected {
		t.Fatalf("boundMCPOutput mismatch:\ngot  %q\nwant %q", got, expected)
	}
	if !strings.Contains(got, "[output limited; request next_offset for more]") {
		t.Fatal("missing truncation notice")
	}
}

func TestStdioEnvCredentialReferenceResolution(t *testing.T) {
	t.Setenv("MCP_TEST_TOKEN", "secret")
	def := config.Integration{
		Command: "mock",
		Env:     map[string]string{"TOKEN": "env:MCP_TEST_TOKEN"},
	}
	env, err := stdioEnvForConfig(def)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range env {
		if entry == "TOKEN=secret" {
			found = true
		}
	}
	if !found {
		t.Fatalf("resolved env missing TOKEN=secret: %v", env)
	}

	def = config.Integration{
		Command: "mock",
		Env:     map[string]string{"TOKEN": "env:FEATHERAGENT_UNSET_TOKEN"},
	}
	if _, err := stdioEnvForConfig(def); err == nil {
		t.Fatal("expected error for unset environment variable")
	}
}
