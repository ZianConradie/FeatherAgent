package tools

import (
	"io"
	"os/exec"
	"sync"
)

// ManagedProcess describes the lifecycle operations needed by terminal
// execution and process management.
type ManagedProcess interface {
	Start() error
	Wait() (exitCode int, err error)
	Cancel() error
	PID() int
	StdinPipe() (io.WriteCloser, error)
	Cleanup() error
}

type execManagedProcess struct {
	cmd         *exec.Cmd
	cleanupOnce sync.Once
	cleanupErr  error
}

func newExecManagedProcess(cmd *exec.Cmd) *execManagedProcess { return &execManagedProcess{cmd: cmd} }
func (p *execManagedProcess) Start() error                    { return p.cmd.Start() }
func (p *execManagedProcess) Wait() (int, error) {
	err := p.cmd.Wait()
	if err == nil {
		return 0, nil
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode(), ee
	}
	return 0, err
}
func (p *execManagedProcess) Cancel() error { return killProcess(p.cmd) }
func (p *execManagedProcess) PID() int {
	if p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}
func (p *execManagedProcess) StdinPipe() (io.WriteCloser, error) { return p.cmd.StdinPipe() }
func (p *execManagedProcess) Cleanup() error {
	p.cleanupOnce.Do(func() { processFinished(p.cmd) })
	return p.cleanupErr
}
