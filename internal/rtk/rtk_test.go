package rtk

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeBinary writes a harmless stand-in for the RTK companion.
func fakeBinary(t *testing.T, body string) string {
	t.Helper()
	t.Setenv("FEATHERAGENT_RTK_BIN", "")
	dir := t.TempDir()
	name := "feather-rtk"
	if runtime.GOOS == "windows" {
		name += ".cmd"
		body = WindowsRTKFixtureBody(body)
	}
	path := filepath.Join(dir, name)
	contents := "#!/bin/sh\n" + body + "\n"
	if runtime.GOOS == "windows" {
		contents = "@echo off\r\n" + body + "\r\n"
	}
	if err := os.WriteFile(path, []byte(contents), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCompressAppliesCommandFilter(t *testing.T) {
	raw := strings.Repeat("raw output line\n", 20)
	compressor := &Compressor{Path: fakeBinary(t, `printf 'compressed'`), Timeout: time.Second}
	result := compressor.Compress(context.Background(), "go test ./...", raw)
	want := "compressed"
	if runtime.GOOS == "windows" {
		want = "compressed\r\n"
	}
	if !result.Applied || result.Output != want {
		t.Fatalf("compression result = %+v", result)
	}
	if result.Filter != "go-test" {
		t.Fatalf("filter = %q, want go-test", result.Filter)
	}
	if result.OriginalBytes != len(raw) || result.CompressedBytes != len(want) {
		t.Fatalf("sizes = %d/%d", result.OriginalBytes, result.CompressedBytes)
	}
	stats := compressor.Stats()
	if stats.Runs != 1 || stats.Applied != 1 || stats.OriginalBytes != int64(len(raw)) {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestCompressFallsBackOnFailure(t *testing.T) {
	raw := strings.Repeat("keep me\n", 20)
	tests := []struct {
		name string
		body string
	}{
		{"nonzero exit", `echo 'filter exploded' >&2; exit 3`},
		{"no reduction", `cat`},
		{"empty output", `exit 0`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			compressor := &Compressor{Path: fakeBinary(t, test.body), Timeout: time.Second}
			result := compressor.Compress(context.Background(), "git diff", raw)
			if result.Applied {
				t.Fatalf("fallback case was applied: %+v", result)
			}
			if result.Output != raw {
				t.Fatal("fallback did not preserve the full original output")
			}
			if result.Err == "" {
				t.Fatal("fallback did not record a diagnostic")
			}
			if result.OriginalBytes != len(raw) {
				t.Fatalf("original size = %d, want %d", result.OriginalBytes, len(raw))
			}
		})
	}
}

func TestCompressUnavailableAndTimeout(t *testing.T) {
	missing := &Compressor{Path: "", Timeout: time.Second}
	raw := strings.Repeat("x", 100)
	if result := missing.Compress(context.Background(), "ls", raw); result.Applied || result.Output != raw {
		t.Fatalf("missing compressor result = %+v", result)
	}
	slow := &Compressor{Path: fakeBinary(t, `sleep 0.2; printf 'short'`), Timeout: 20 * time.Millisecond}
	result := slow.Compress(context.Background(), "ls", raw)
	if result.Applied || result.Output != raw || !strings.Contains(result.Err, "timed out") {
		t.Fatalf("timeout result = %+v", result)
	}
}

func TestFilterForCommand(t *testing.T) {
	for command, want := range map[string]string{
		"go test ./...":   "go-test",
		"go build ./cmd":  "go-build",
		"git status":      "git-status",
		"git diff HEAD~1": "git-diff",
		"cargo test":      "cargo-test",
		"pytest -q":       "pytest",
		"grep -rn foo .":  "grep",
		"cat README.md":   "",
	} {
		if got := FilterForCommand(command); got != want {
			t.Fatalf("FilterForCommand(%q) = %q, want %q", command, got, want)
		}
	}
}

func TestFindBinaryExplicitPath(t *testing.T) {
	t.Setenv("FEATHERAGENT_RTK_BIN", "")
	path := fakeBinary(t, `printf 'x'`)
	if got := FindBinary(path); got == "" || filepath.Base(got) != filepath.Base(path) {
		t.Fatalf("FindBinary = %q, want executable %q", got, path)
	}
	if got := resolveExecutable("/nonexistent/feather-rtk"); got != "" {
		t.Fatalf("missing explicit binary resolved to %q", got)
	}
}

func TestFindBinaryPathOnWindowsWithSpacesAndExtension(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows executable-extension behavior")
	}
	dir := filepath.Join(t.TempDir(), "directory with spaces")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "feather-rtk.cmd")
	if err := os.WriteFile(path, []byte("@echo off\r\necho compressed\r\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if got := FindBinary(filepath.Join(dir, "feather-rtk")); got == "" {
		t.Fatal("extensionless RTK path did not resolve via PATHEXT")
	}
}

func TestCompressForwardsArgsWorkingDirectoryAndSpacedPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture command uses a POSIX shell")
	}
	root := filepath.Join(t.TempDir(), "work directory")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	capture := filepath.Join(t.TempDir(), "arguments.txt")
	path := fakeBinary(t, `printf '%s|%s|%s' "$PWD" "$1" "$2" > "$CAPTURE"; printf short`)
	cmd := exec.Command(path, "pipe", "-f", "go-test")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CAPTURE="+capture)
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "work directory|pipe|-f") {
		t.Fatalf("forwarded execution context=%q", got)
	}
}
