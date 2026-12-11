//go:build windows

package tools

import (
	"fmt"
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
		return fmt.Errorf("CreateJobObject: %w", err)
	}
	if err = windows.AssignProcessToJobObject(h, windows.Handle(cmd.Process.Pid)); err != nil {
		closeErr := windows.CloseHandle(h)
		return fmt.Errorf("AssignProcessToJobObject: %w (CloseHandle after assignment failure: %v)", err, closeErr)
	}
	jobsMu.Lock()
	jobByPID[cmd.Process.Pid] = h
	jobsMu.Unlock()
	return nil
}
func processFinished(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	jobsMu.Lock()
	h := jobByPID[cmd.Process.Pid]
	delete(jobByPID, cmd.Process.Pid)
	jobsMu.Unlock()
	if h != 0 {
		if err := windows.CloseHandle(h); err != nil {
			return fmt.Errorf("CloseHandle (job object, pid %d): %w", cmd.Process.Pid, err)
		}
	}
	return nil
}
func killProcess(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	jobsMu.Lock()
	h := jobByPID[cmd.Process.Pid]
	jobsMu.Unlock()
	if h != 0 {
		if err := windows.TerminateJobObject(h, 1); err != nil {
			return fmt.Errorf("TerminateJobObject: %w", err)
		}
		return nil
	}
	if err := cmd.Process.Kill(); err != nil {
		return fmt.Errorf("Process.Kill (pid %d): %w", cmd.Process.Pid, err)
	}
	return nil
}
