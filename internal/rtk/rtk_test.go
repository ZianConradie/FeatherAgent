package rtk

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeBinary writes a harmless stand-in for the RTK companion.
func fakeBinary(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "feather-rtk")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCompressAppliesCommandFilter(t *testing.T) {
	raw := strings.Repeat("raw output line\n", 20)
	compressor := &Compressor{Path: fakeBinary(t, `printf 'compressed'`), Timeout: time.Second}
	result := compressor.Compress(context.Background(), "go test ./...", raw)
	if !result.Applied || result.Output != "compressed" {
		t.Fatalf("compression result = %+v", result)
	}
	if result.Filter != "go-test" {
		t.Fatalf("filter = %q, want go-test", result.Filter)
	}
	if result.OriginalBytes != len(raw) || result.CompressedBytes != len("compressed") {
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
	path := fakeBinary(t, `printf 'x'`)
	if got := FindBinary(path); got != path {
		t.Fatalf("FindBinary = %q, want %q", got, path)
	}
	if got := FindBinary("/nonexistent/feather-rtk"); got != "" {
		t.Fatalf("missing explicit binary resolved to %q", got)
	}
}
