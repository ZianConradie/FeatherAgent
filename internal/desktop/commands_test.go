package desktop

import (
	"context"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/tui"
	"path/filepath"
	"testing"
)

func TestSlashCommandRegistryAndUnsupportedCommands(t *testing.T) {
	commands := (&Backend{}).SlashCommands()
	if len(commands) < 6 {
		t.Fatal("desktop command registry is unexpectedly small")
	}
	known := map[string]bool{}
	for _, command := range tui.Commands {
		known[command.Name] = true
	}
	advertised := map[string]bool{}
	for _, command := range commands {
		if !known[command.Name] {
			t.Errorf("desktop advertises %s which is not a TUI command", command.Name)
		}
		advertised[command.Name] = true
	}
	for _, name := range []string{"/copy", "/clear", "/cancel", "/new", "/permissions", "/usage"} {
		if !advertised[name] {
			t.Errorf("desktop does not advertise supported command %s", name)
		}
	}
	// Commands the desktop client cannot implement must not be advertised.
	for _, name := range []string{"/btw", "/compact", "/help", "/mcp", "/providers", "/quit", "/sessions", "/skills", "/steer"} {
		if advertised[name] {
			t.Errorf("desktop advertises unsupported command %s", name)
		}
	}
	b := &Backend{}
	if err := b.RunCommand("/unknown"); err == nil {
		t.Fatal("unsupported command was silently accepted")
	}
	if err := b.RunCommand("/permissions"); err == nil {
		t.Fatal("missing permission argument should be reported")
	}
}

func TestDesktopSessionConfigurationUsesGatewayOverride(t *testing.T) {
	b, _, done := setupBackend(t)
	defer done()
	session, err := b.api.Create(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.OpenSession(session.ID); err != nil {
		t.Fatal(err)
	}
	model, effort, permission := "desktop-model", "high", "plan"
	if err = b.UpdateSessionConfig(&model, &effort, &permission); err != nil {
		t.Fatal(err)
	}
	cfg, err := b.Config()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SessionModel != model || cfg.SessionEffort != effort || cfg.SessionPermission != permission {
		t.Fatalf("configuration mismatch: %+v", cfg)
	}
}

func TestDesktopManagedSettingsAndDirectoryValidation(t *testing.T) {
	b, _, done := setupBackend(t)
	defer done()
	root := t.TempDir()
	session, err := b.NewSession(root)
	if err != nil {
		t.Fatal(err)
	}
	view, err := b.ManagedConfig("project")
	if err != nil {
		t.Fatal(err)
	}
	if view.Scope != "project" {
		t.Fatalf("scope=%q", view.Scope)
	}
	max := 2
	if err = b.UpdateManagedConfig("project", config.ManagedPatch{MaxPanes: &max}); err != nil {
		t.Fatal(err)
	}
	view, err = b.ManagedConfig("project")
	if err != nil || view.Layer.MaxPanes != max {
		t.Fatalf("managed config %+v %v", view, err)
	}
	// Independently deserialize the project layer from disk to verify the
	// desktop update persisted beyond the in-memory gateway view.
	persisted, err := config.ReadManaged(root, config.ScopeProject)
	if err != nil || persisted.MaxPanes != max {
		t.Fatalf("persisted project config %+v %v", persisted, err)
	}
	view, err = b.ManagedConfig("project")
	if err != nil || view.Layer.MaxPanes != max {
		t.Fatalf("second managed config read %+v %v", view, err)
	}
	if err = b.ValidateDirectory(root); err != nil {
		t.Fatal(err)
	}
	if err = b.ValidateDirectory(filepath.Join(root, "missing")); err == nil {
		t.Fatal("invalid directory accepted")
	}
	if session.WorkingDir != root {
		t.Fatal("session directory changed")
	}
}
