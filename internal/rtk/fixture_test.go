package rtk

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCompressorForwardsArgumentsWorkingDirectoryAndSpacedPaths(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX cwd recorder; Windows extension lookup covered separately")
	}
	root := filepath.Join(t.TempDir(), "work directory")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	capture := filepath.Join(t.TempDir(), "captured arguments.txt")
	bin := filepath.Join(t.TempDir(), "feather-rtk")
	script := "#!/bin/sh\nprintf '%s|%s|%s' \"$PWD\" \"$1\" \"$2\" > \"$CAPTURE\"\nprintf compact\n"
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CAPTURE", capture)
	old, _ := os.Getwd()
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(old) })
	c := &Compressor{Path: bin}
	result := c.Compress(context.Background(), "go test", strings.Repeat("long raw output ", 30))
	if !result.Applied || result.Output != "compact" {
		t.Fatalf("compression result=%+v", result)
	}
	got, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "work directory|pipe|-f") {
		t.Fatalf("argument/cwd capture=%q", got)
	}
	// A path containing spaces remains one executable path, never shell-parsed.
	spaced := filepath.Join(t.TempDir(), "directory with spaces")
	if err := os.MkdirAll(spaced, 0700); err != nil {
		t.Fatal(err)
	}
	spacedBin := filepath.Join(spaced, "feather-rtk")
	if err := os.WriteFile(spacedBin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(spacedBin, "pipe")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CAPTURE="+capture)
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
}
