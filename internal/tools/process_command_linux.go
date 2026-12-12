//go:build linux

package tools

import (
	"os/exec"
	"syscall"
)

func configureProcess(cmd *exec.Cmd)      { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }
func processStarted(cmd *exec.Cmd) error  { return nil }
func processFinished(cmd *exec.Cmd) error { return nil }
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
