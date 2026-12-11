package tools

import "os/exec"

// ManagedProcess exposes the lifecycle operations used by ProcessManager.
type ManagedProcess interface {
	Wait() error
	Cancel() error
}

type execManagedProcess struct{ cmd *exec.Cmd }

func (p *execManagedProcess) Wait() error   { return p.cmd.Wait() }
func (p *execManagedProcess) Cancel() error { return killProcess(p.cmd) }
