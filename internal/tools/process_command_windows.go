//go:build windows

package tools

import (
	"golang.org/x/sys/windows"
	"os/exec"
	"sync"
)

var jobsMu sync.Mutex
var jobByPID = map[int]windows.Handle{}

func configureProcess(cmd *exec.Cmd) {}
func processStarted(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	h, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	if err = windows.AssignProcessToJobObject(h, windows.Handle(cmd.Process.Pid)); err != nil {
		_ = windows.CloseHandle(h)
		return err
	}
	jobsMu.Lock()
	jobByPID[cmd.Process.Pid] = h
	jobsMu.Unlock()
	return nil
}
func processFinished(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	jobsMu.Lock()
	h := jobByPID[cmd.Process.Pid]
	delete(jobByPID, cmd.Process.Pid)
	jobsMu.Unlock()
	if h != 0 {
		_ = windows.CloseHandle(h)
	}
}
func killProcess(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	jobsMu.Lock()
	h := jobByPID[cmd.Process.Pid]
	jobsMu.Unlock()
	if h != 0 {
		return windows.TerminateJobObject(h, 1)
	}
	return cmd.Process.Kill()
}
