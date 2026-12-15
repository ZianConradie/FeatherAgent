//go:build !windows

package deployment

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnixProcessStatusClassification(t *testing.T) {
	if got := checkProcess(os.Getpid()); got != processAlive {
		t.Fatalf("current process status = %v, want alive", got)
	}
	if got := checkProcess(1 << 30); got != processDead {
		t.Fatalf("nonexistent process status = %v, want dead", got)
	}
}

func TestUnixIdentityPermissionsEnforced(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.identity")
	if err := writeIdentityFile(path, strings.Repeat("t", 32)); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateIdentityFile(path, st); err != nil {
		t.Fatalf("restricted identity file rejected: %v", err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	st, err = os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateIdentityFile(path, st); err == nil {
		t.Fatal("broad identity file permissions were accepted")
	}
}
