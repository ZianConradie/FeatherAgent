package tools

import (
	"context"
	"os"
	"os/exec"
	"time"
)

func configureCommand(cmd *exec.Cmd) {
	configureProcess(cmd)
	cmd.Cancel = func() error { return killProcess(cmd) }
	cmd.WaitDelay = 2 * time.Second
}

func shellCommand(ctx context.Context, command, workdir string) *exec.Cmd {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	cmd := exec.CommandContext(ctx, shell, "-lc", command)
	cmd.Dir = workdir
	configureCommand(cmd)
	return cmd
}
