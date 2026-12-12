package config

import (
	"os"
	"path/filepath"
	"testing"
)

func loadProjectConfig(t *testing.T, contents string) (Config, error) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "user-config"))
	project := filepath.Join(root, "project")
	if err := os.MkdirAll(filepath.Join(project, ".featheragent"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".featheragent", "config.yaml"), []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return Load(project)
}

func TestPermissionAndRTKConfiguration(t *testing.T) {
	cfg, err := loadProjectConfig(t, "permissions:\n  mode: auto\nrtk:\n  enabled: false\n  path: /tmp/feather-rtk\n  timeout_seconds: 3\n")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PermissionMode() != "auto" {
		t.Fatalf("permission mode = %q", cfg.PermissionMode())
	}
	if cfg.RTKEnabled() {
		t.Fatal("rtk.enabled=false was ignored")
	}
	if cfg.RTK.Path != "/tmp/feather-rtk" || cfg.RTK.TimeoutSeconds != 3 {
		t.Fatalf("rtk config = %+v", cfg.RTK)
	}
}

func TestPermissionAndRTKDefaults(t *testing.T) {
	cfg, err := loadProjectConfig(t, "")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PermissionMode() != "manual" {
		t.Fatalf("default permission mode = %q, want manual", cfg.PermissionMode())
	}
	if !cfg.RTKEnabled() {
		t.Fatal("RTK should auto-enable when rtk.enabled is omitted")
	}
}

func TestInvalidPermissionModeRejected(t *testing.T) {
	if _, err := loadProjectConfig(t, "permissions:\n  mode: yolo\n"); err == nil {
		t.Fatal("invalid permission mode was accepted")
	}
}
