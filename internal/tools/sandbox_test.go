package tools

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func requireBwrap(t *testing.T) string {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("Bubblewrap isolation is Linux-only")
	}
	path, err := exec.LookPath("bwrap")
	if err != nil {
		t.Skip("bwrap is not installed")
	}
	cmd := exec.Command(path, "--die-with-parent", "--unshare-all", "--ro-bind", "/", "/", "--", "/bin/true")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("bwrap namespaces are unavailable: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return path
}

func planTerminal(t *testing.T, root, bwrap string) *TerminalTool {
	t.Helper()
	t.Setenv("SHELL", "/bin/sh")
	manager := NewProcessManager()
	t.Cleanup(func() { _ = manager.Close() })
	return &TerminalTool{
		WorkDir:   root,
		Manager:   manager,
		Enabled:   true,
		BwrapPath: bwrap,
		PlanMode:  func() bool { return true },
	}
}

func TestPlanSandboxPreservesReadsAndBlocksHostWrites(t *testing.T) {
	bwrap := requireBwrap(t)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "keep.txt"), []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	tool := planTerminal(t, root, bwrap)
	out, err := tool.Execute(context.Background(), json.RawMessage(`{"command":"printf 'read: '; cat keep.txt; printf 'mutate: '; printf hacked > keep.txt; printf escaped > escaped.txt"}`))
	if err == nil {
		t.Fatal("sandboxed write succeeded")
	}
	if !strings.Contains(out, "read: original") || !strings.Contains(out, "sandbox: bwrap") {
		t.Fatalf("inspection output = %q", out)
	}
	if content, readErr := os.ReadFile(filepath.Join(root, "keep.txt")); readErr != nil || string(content) != "original" {
		t.Fatalf("host file changed: %q, %v", content, readErr)
	}
	if _, statErr := os.Stat(filepath.Join(root, "escaped.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("sandbox created a host file: %v", statErr)
	}
}

func TestPlanSandboxCancellationKillsSandboxedProcess(t *testing.T) {
	bwrap := requireBwrap(t)
	tool := planTerminal(t, t.TempDir(), bwrap)
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := tool.Execute(ctx, json.RawMessage(`{"command":"sleep 5","timeout":30}`))
	if err == nil {
		t.Fatal("cancelled sandboxed command succeeded")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("sandboxed cancellation took %s", elapsed)
	}
}

func TestPlanSandboxFailsClosedWhenMissing(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Bubblewrap isolation is Linux-only")
	}
	root := t.TempDir()
	tool := planTerminal(t, root, filepath.Join(root, "missing-bwrap"))
	_, err := tool.Execute(context.Background(), json.RawMessage(`{"command":"touch marker"}`))
	if err == nil || !strings.Contains(err.Error(), "sandbox initialization failed") {
		t.Fatalf("error = %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(root, "marker")); !os.IsNotExist(statErr) {
		t.Fatalf("command ran without isolation: %v", statErr)
	}
}

func TestPlanSandboxFailsClosedWhenInitializationFails(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Bubblewrap isolation is Linux-only")
	}
	root := t.TempDir()
	fake := filepath.Join(root, "bwrap")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho 'bwrap: user namespaces are disabled' >&2\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	tool := planTerminal(t, root, fake)
	_, err := tool.Execute(context.Background(), json.RawMessage(`{"command":"touch marker"}`))
	if err == nil || !strings.Contains(err.Error(), "user namespaces are disabled") {
		t.Fatalf("error = %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(root, "marker")); !os.IsNotExist(statErr) {
		t.Fatalf("command ran after failed sandbox initialization: %v", statErr)
	}
}

func TestPlanModeDeniesBackgroundService(t *testing.T) {
	root := t.TempDir()
	manager := NewProcessManager()
	t.Cleanup(func() { _ = manager.Close() })
	manager.Classifier = fixedServiceDetector(true)
	tool := &TerminalTool{WorkDir: root, Manager: manager, Enabled: true, PlanMode: func() bool { return true }}
	args, err := json.Marshal(map[string]any{"command": commandForOS(t, "Start-Sleep -Seconds 5", "sleep 5"), "timeout": 601})
	if err != nil {
		t.Fatal(err)
	}
	_, err = tool.Execute(context.Background(), args)
	if err == nil || !strings.Contains(err.Error(), "background service") {
		t.Fatalf("error = %v", err)
	}
}

func TestNonPlanTerminalRemainsUnsandboxed(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHELL", "/bin/sh")
	manager := NewProcessManager()
	t.Cleanup(func() { _ = manager.Close() })
	tool := &TerminalTool{WorkDir: root, Manager: manager, Enabled: true, PlanMode: func() bool { return false }}
	args, _ := json.Marshal(map[string]any{"command": commandForOS(t,
		`[IO.File]::WriteAllText('plain.txt','plain')`,
		"printf plain > plain.txt")})
	if _, err := tool.Execute(context.Background(), args); err != nil {
		t.Fatal(err)
	}
	if content, err := os.ReadFile(filepath.Join(root, "plain.txt")); err != nil || string(content) != "plain" {
		t.Fatalf("non-plan command was sandboxed: %q, %v", content, err)
	}
}
