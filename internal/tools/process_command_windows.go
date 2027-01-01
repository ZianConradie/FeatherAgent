//go:build windows

package tools

import (
	"fmt"
	"os/exec"
	"sync"
	"syscall"

	"golang.org/x/sys/windows"
)

var jobsMu sync.Mutex
var jobByPID = map[int]windows.Handle{}

func configureProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
}

// assignProcessToJob opens the PID as a real Windows process handle. A PID is
// not an OS handle and must never be converted to windows.Handle.
func assignProcessToJob(job windows.Handle, pid int) error {
	if job == 0 {
		return fmt.Errorf("AssignProcessToJobObject: invalid job handle")
	}
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("OpenProcess for job assignment (pid %d): %w", pid, err)
	}
	defer windows.CloseHandle(process)
	if err := windows.AssignProcessToJobObject(job, process); err != nil {
		return fmt.Errorf("AssignProcessToJobObject (pid %d): %w", pid, err)
	}
	return nil
}

func processStarted(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return fmt.Errorf("CreateJobObject: %w", err)
	}
	if err = assignProcessToJob(job, cmd.Process.Pid); err != nil {
		closeErr := windows.CloseHandle(job)
		killErr := cmd.Process.Kill()
		return fmt.Errorf("%w (CloseHandle job after assignment failure: %v; Process.Kill after assignment failure: %v)", err, closeErr, killErr)
	}
	jobsMu.Lock()
	jobByPID[cmd.Process.Pid] = job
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
