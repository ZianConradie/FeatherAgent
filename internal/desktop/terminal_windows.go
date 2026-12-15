//go:build windows

package desktop

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/UserExistsError/conpty"
	"golang.org/x/sys/windows"
)

func personalTerminalShell() string {
	if shell := strings.TrimSpace(os.Getenv("SHELL")); shell != "" {
		return shell
	}
	for _, name := range []string{"pwsh.exe", "pwsh"} {
		if shell, err := exec.LookPath(name); err == nil {
			return shell
		}
	}
	if root := strings.TrimSpace(os.Getenv("SystemRoot")); root != "" {
		shell := filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		if _, err := os.Stat(shell); err == nil {
			return shell
		}
	}
	if shell := strings.TrimSpace(os.Getenv("COMSPEC")); shell != "" {
		return shell
	}
	if shell, err := exec.LookPath("powershell.exe"); err == nil {
		return shell
	}
	return "powershell.exe"
}

type conptyTerminalProcess struct {
	cp        *conpty.ConPty
	job       windows.Handle
	closeOnce sync.Once
	closeErr  error
}

func startPersonalTerminalProcess(shell, dir string, cols, rows int) (terminalProcess, error) {
	if !conpty.IsConPtyAvailable() {
		return nil, conpty.ErrConPtyUnsupported
	}
	cmd := exec.Command(shell)
	cmd.Dir = dir
	commandLine := windowsQuoteArg(cmd.Path)
	cp, err := conpty.Start(
		commandLine,
		conpty.ConPtyWorkDir(dir),
		conpty.ConPtyDimensions(cols, rows),
		conpty.ConPtyEnv(cmd.Env),
	)
	if err != nil {
		return nil, fmt.Errorf("ConPTY startup: %w", err)
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		_ = cp.Close()
		return nil, fmt.Errorf("CreateJobObject (ConPTY pid %d): %w", cp.Pid(), err)
	}
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cp.Pid()))
	if err != nil {
		_ = windows.CloseHandle(job)
		_ = cp.Close()
		return nil, fmt.Errorf("OpenProcess for ConPTY job assignment (pid %d): %w", cp.Pid(), err)
	}
	assignErr := windows.AssignProcessToJobObject(job, process)
	_ = windows.CloseHandle(process)
	if assignErr != nil {
		_ = windows.CloseHandle(job)
		_ = cp.Close()
		return nil, fmt.Errorf("AssignProcessToJobObject (pid %d): %w", cp.Pid(), assignErr)
	}
	return &conptyTerminalProcess{cp: cp, job: job}, nil
}

func (t *conptyTerminalProcess) Read(p []byte) (int, error) {
	return t.cp.Read(p)
}

func (t *conptyTerminalProcess) Write(p []byte) (int, error) {
	return t.cp.Write(p)
}

func (t *conptyTerminalProcess) Resize(cols, rows int) error {
	return t.cp.Resize(cols, rows)
}

func (t *conptyTerminalProcess) Close() error {
	t.closeOnce.Do(func() {
		var errs []error
		if t.job != 0 {
			// Terminate the shell and any children it spawned. If the process
			// already exited, ignore the termination error and continue cleanup.
			_ = windows.TerminateJobObject(t.job, 1)
		}
		if err := t.cp.Close(); err != nil {
			errs = append(errs, fmt.Errorf("ConPTY Close: %w", err))
		}
		if t.job != 0 {
			if err := windows.CloseHandle(t.job); err != nil {
				errs = append(errs, fmt.Errorf("CloseHandle (ConPTY job object): %w", err))
			}
		}
		t.closeErr = errors.Join(errs...)
	})
	return t.closeErr
}

func windowsQuoteArg(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	slashes := 0
	for _, r := range s {
		if r == '\\' {
			slashes++
			continue
		}
		if r == '"' {
			b.WriteString(strings.Repeat("\\", slashes*2+1))
			b.WriteRune(r)
			slashes = 0
			continue
		}
		b.WriteString(strings.Repeat("\\", slashes))
		slashes = 0
		b.WriteRune(r)
	}
	b.WriteString(strings.Repeat("\\", slashes*2))
	b.WriteByte('"')
	return b.String()
}
