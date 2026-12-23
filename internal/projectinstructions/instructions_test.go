package projectinstructions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func put(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoveryPrecedenceScopeAndDeduplication(t *testing.T) {
	root := t.TempDir()
	put(t, filepath.Join(root, "AGENTS.md"), "root agent")
	put(t, filepath.Join(root, "FEATHER.md"), "root feather")
	put(t, filepath.Join(root, "src", "AGENTS.md"), "nested agent")
	put(t, filepath.Join(root, "src", "FEATHER.md"), "nested feather")
	put(t, filepath.Join(root, "src", "pkg", "AGENTS.md"), "root agent")
	manager, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := manager.Resolve(".")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(snapshot.Content, "nested agent") {
		t.Fatal("nested instructions activated at root")
	}
	if strings.Index(snapshot.Content, "root agent") > strings.Index(snapshot.Content, "root feather") {
		t.Fatal("FEATHER.md must follow AGENTS.md at same scope")
	}
	snapshot, err = manager.Resolve(filepath.Join(root, "src", "pkg", "file.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"root agent", "root feather", "nested agent", "nested feather"} {
		if !strings.Contains(snapshot.Content, want) {
			t.Fatalf("missing %q in %s", want, snapshot.Content)
		}
	}
	if strings.Count(snapshot.Content, "root agent") != 1 {
		t.Fatalf("duplicate content injected: %s", snapshot.Content)
	}
	if strings.Index(snapshot.Content, "nested feather") < strings.Index(snapshot.Content, "root feather") {
		t.Fatal("nested instruction must have later precedence")
	}
	if !snapshot.Changed {
		t.Fatal("new nested scope not marked changed")
	}
}

func TestRefreshChangedAndRemovedFiles(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "AGENTS.md")
	put(t, file, "first")
	manager, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := manager.Resolve(".")
	if err != nil || !strings.Contains(snapshot.Content, "first") {
		t.Fatalf("initial = %+v, %v", snapshot, err)
	}
	put(t, file, "second-long")
	snapshot, err = manager.Resolve(".")
	if err != nil || !snapshot.Changed || !strings.Contains(snapshot.Content, "second-long") {
		t.Fatalf("refresh = %+v, %v", snapshot, err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	snapshot, err = manager.Resolve(".")
	if err != nil || snapshot.Content != "" || !snapshot.Changed {
		t.Fatalf("remove = %+v, %v", snapshot, err)
	}
}

func TestIgnoresExternalAndSymlinkInstructions(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	put(t, filepath.Join(outside, "AGENTS.md"), "secret outside")
	put(t, filepath.Join(root, "AGENTS.md"), "inside")
	if err := os.Symlink(filepath.Join(outside, "AGENTS.md"), filepath.Join(root, "FEATHER.md")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "linked")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	manager, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := manager.Resolve(filepath.Join(root, "linked", "file.go"), filepath.Join(outside, "file.go"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(snapshot.Content, "secret outside") {
		t.Fatalf("symlink/outside content included: %s", snapshot.Content)
	}
}

func TestOversizedInstructionIsIgnored(t *testing.T) {
	root := t.TempDir()
	put(t, filepath.Join(root, "AGENTS.md"), strings.Repeat("x", maxInstructionBytes+1))
	manager, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := manager.Resolve(".")
	if err != nil || snapshot.Content != "" {
		t.Fatalf("oversized file should be ignored safely: %+v %v", snapshot, err)
	}
}

func TestResetDropsPreviouslyActiveNestedScope(t *testing.T) {
	root := t.TempDir()
	put(t, filepath.Join(root, "AGENTS.md"), "root")
	put(t, filepath.Join(root, "nested", "FEATHER.md"), "nested")
	manager, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = manager.Resolve(filepath.Join(root, "nested", "file.go")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(manager.Active().Content, "--- nested/FEATHER.md ---") {
		t.Fatal("nested scope not active")
	}
	manager.Reset()
	snapshot, err := manager.Resolve(".")
	if err != nil || strings.Contains(snapshot.Content, "--- nested/FEATHER.md ---") || !strings.Contains(snapshot.Content, "root") {
		t.Fatalf("reset snapshot %+v %v", snapshot, err)
	}
}

func TestRemovingOrReplacingNestedDirectoryDropsItsInstructions(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	nested := filepath.Join(root, "nested")
	put(t, filepath.Join(nested, "FEATHER.md"), "scoped-secret")
	put(t, filepath.Join(outside, "FEATHER.md"), "outside-secret")
	manager, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Resolve(filepath.Join(nested, "file.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(nested); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, nested); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	snapshot, err := manager.Resolve(".")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(snapshot.Content, "scoped-secret") || strings.Contains(snapshot.Content, "outside-secret") {
		t.Fatalf("stale or external scoped guidance retained: %s", snapshot.Content)
	}
}

func TestRefreshDetectsSameSizeContentChangeWithRestoredTimestamp(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "FEATHER.md")
	put(t, file, "alpha")
	manager, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Resolve("."); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	put(t, file, "bravo")
	if err := os.Chtimes(file, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	snapshot, err := manager.Resolve(".")
	if err != nil || !snapshot.Changed || !strings.Contains(snapshot.Content, "bravo") {
		t.Fatalf("same-size refresh = %+v %v", snapshot, err)
	}
}

func TestCanonicalRootAlsoDiscoversThroughSymlinkAlias(t *testing.T) {
	realRoot, aliasParent := t.TempDir(), t.TempDir()
	put(t, filepath.Join(realRoot, "AGENTS.md"), "root")
	put(t, filepath.Join(realRoot, "nested", "FEATHER.md"), "nested alias")
	alias := filepath.Join(aliasParent, "project")
	if err := os.Symlink(realRoot, alias); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	manager, err := New(alias)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := manager.Resolve(filepath.Join(alias, "nested", "new.go"))
	if err != nil || !strings.Contains(snapshot.Content, "nested alias") {
		t.Fatalf("alias scope = %+v %v", snapshot, err)
	}
}
