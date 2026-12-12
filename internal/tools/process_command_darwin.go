//go:build darwin

package tools

import (
	"os/exec"
	"syscall"
)

func configureProcess(cmd *exec.Cmd) {
	// Darwin's /bin/sh may optimize `sh -c '... &'` by exec'ing the final
	// foreground utility, but Setpgid on the initial shell still anchors the
	// whole job in this group.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}
func killProcess(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if err == syscall.ESRCH {
		return nil
	}
	return err
}

func processStarted(cmd *exec.Cmd) error  { return nil }
func processFinished(cmd *exec.Cmd) error { return nil }
