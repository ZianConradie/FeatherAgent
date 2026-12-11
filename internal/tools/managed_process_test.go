package tools

import (
	"errors"
	"os/exec"
	"testing"
)

func TestExecManagedProcessLifecycleContract(t *testing.T) {
	cmd := shellCommandWithShell(t.Context(), "exit 7", t.TempDir(), testShell(t))
	p := newExecManagedProcess(cmd)
	if got := p.PID(); got != 0 {
		t.Fatalf("pre-start PID = %d, want 0", got)
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	if got := p.PID(); got <= 0 {
		t.Fatalf("started PID = %d", got)
	}
	code, err := p.Wait()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 7 {
		t.Fatalf("Wait error = %v, want exit status 7", err)
	}
	if code != 7 {
		t.Fatalf("exit code = %d, want 7", code)
	}
	if err := p.Cleanup(); err != nil {
		t.Fatal(err)
	}
	if err := p.Cleanup(); err != nil {
		t.Fatalf("second Cleanup: %v", err)
	}
}

func TestExecManagedProcessWaitSeparatesLifecycleErrors(t *testing.T) {
	cmd := exec.Command("/definitely/not/a/real/executable")
	p := newExecManagedProcess(cmd)
	if err := p.Start(); err == nil {
		t.Fatal("Start unexpectedly succeeded")
	}
	if _, err := p.Wait(); err == nil {
		t.Fatal("Wait on unstarted command unexpectedly succeeded")
	}
	if err := p.Cleanup(); err != nil {
		t.Fatalf("Cleanup returned error: %v", err)
	}
}
