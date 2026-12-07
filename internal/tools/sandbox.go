package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// sandboxedShellCommand builds a shell command that runs inside Bubblewrap.
// The host is mounted read-only; writable temporary space and HOME live in a
// private tmpfs under /run, so the host filesystem cannot be modified. All
// namespaces, including the network and PID namespaces, are unshared.
func (t *TerminalTool) sandboxedShellCommand(ctx context.Context, command, workdir string) (*exec.Cmd, error) {
	path, err := t.sandboxBinary()
	if err != nil {
		return nil, err
	}
	if err := probeSandbox(ctx, path, workdir); err != nil {
		return nil, err
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	cmd := exec.CommandContext(ctx, path, sandboxArgs(workdir, shell, "-lc", command)...)
	cmd.Dir = workdir
	configureCommand(cmd)
	return cmd, nil
}

func (t *TerminalTool) sandboxBinary() (string, error) {
	if runtime.GOOS != "linux" {
		return "", errors.New("plan mode isolation requires Linux with bubblewrap (bwrap); terminal execution is denied")
	}
	if t.BwrapPath != "" {
		return t.BwrapPath, nil
	}
	path, err := exec.LookPath("bwrap")
	if err != nil {
		return "", errors.New("plan mode isolation requires bubblewrap (bwrap); install bwrap or terminal execution is denied")
	}
	return path, nil
}

// probeSandbox verifies that Bubblewrap can initialize the same mounts and
// namespaces used for the real command. Any failure is fatal for Plan-mode
// terminal execution, never a reason to run unsandboxed.
func probeSandbox(ctx context.Context, path, workdir string) error {
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, path, sandboxArgs(workdir, "/bin/true")...)
	cmd.Dir = workdir
	configureCommand(cmd)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail != "" {
			return fmt.Errorf("bubblewrap sandbox initialization failed: %v: %s", err, detail)
		}
		return fmt.Errorf("bubblewrap sandbox initialization failed: %w", err)
	}
	return nil
}

func sandboxArgs(workdir string, argv ...string) []string {
	path := os.Getenv("PATH")
	if path == "" {
		path = "/usr/local/bin:/usr/bin:/bin"
	}
	args := []string{
		"--die-with-parent",
		"--new-session",
		"--unshare-all",
		"--clearenv",
		"--ro-bind", "/", "/",
		"--dev", "/dev",
		"--proc", "/proc",
		"--tmpfs", "/run",
		"--dir", "/run/featheragent",
		"--dir", "/run/featheragent/home",
		"--dir", "/run/featheragent/tmp",
		"--dir", "/run/featheragent/cache",
		"--setenv", "HOME", "/run/featheragent/home",
		"--setenv", "TMPDIR", "/run/featheragent/tmp",
		"--setenv", "XDG_CACHE_HOME", "/run/featheragent/cache",
		"--setenv", "PATH", path,
		"--setenv", "GIT_OPTIONAL_LOCKS", "0",
		"--setenv", "GIT_TERMINAL_PROMPT", "0",
		"--chdir", workdir,
		"--",
	}
	return append(args, argv...)
}
