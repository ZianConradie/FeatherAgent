package tools

import (
	"fmt"
	"io"
	"os/exec"
	"sync"
)

// ProcessWaitError indicates a process completed unsuccessfully, distinct from
// an infrastructure/lifecycle error. Numeric status is always returned by Wait.
type ProcessWaitError interface {
	error
	ExitCode() int
}
type processExitError struct {
	code  int
	cause error
}

func (e processExitError) Error() string { return e.cause.Error() }
func (e processExitError) Unwrap() error { return e.cause }
func (e processExitError) ExitCode() int { return e.code }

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
func (p *execManagedProcess) Start() error {
	if err := p.cmd.Start(); err != nil {
		return fmt.Errorf("exec.Cmd.Start: %w", err)
	}
	return nil
}
func (p *execManagedProcess) Wait() (int, error) {
	err := p.cmd.Wait()
	if err == nil {
		return 0, nil
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode(), processExitError{code: ee.ExitCode(), cause: ee}
	}
	return 0, fmt.Errorf("exec.Cmd.Wait: %w", err)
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
	p.cleanupOnce.Do(func() { p.cleanupErr = processFinished(p.cmd) })
	return p.cleanupErr
}
