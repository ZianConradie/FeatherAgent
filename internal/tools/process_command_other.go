//go:build !linux && !darwin && !windows

package tools

import "os/exec"

func configureProcess(cmd *exec.Cmd)      {}
func processStarted(cmd *exec.Cmd) error  { return nil }
func processFinished(cmd *exec.Cmd) error { return nil }
func killProcess(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	return cmd.Process.Kill()
}
