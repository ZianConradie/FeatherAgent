package tools

import (
	"io"
	"os"
	"os/exec"
)

// ManagedProcess describes the started-process lifecycle shared with the
// process manager. Command configuration remains an execution concern.
type ManagedProcess interface {
	Start() error
	Wait() error
	Cancel() error
	Process() *os.Process
	StdinPipe() (io.WriteCloser, error)
}

type execManagedProcess struct{ cmd *exec.Cmd }

func newExecManagedProcess(cmd *exec.Cmd) *execManagedProcess    { return &execManagedProcess{cmd: cmd} }
func (p *execManagedProcess) Start() error                       { return p.cmd.Start() }
func (p *execManagedProcess) Wait() error                        { return p.cmd.Wait() }
func (p *execManagedProcess) Cancel() error                      { return killProcess(p.cmd) }
func (p *execManagedProcess) Process() *os.Process               { return p.cmd.Process }
func (p *execManagedProcess) StdinPipe() (io.WriteCloser, error) { return p.cmd.StdinPipe() }
