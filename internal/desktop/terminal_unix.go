//go:build !windows

package desktop

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"

	"github.com/creack/pty"
)

func personalTerminalShell() string {
	if shell := strings.TrimSpace(os.Getenv("SHELL")); shell != "" {
		return shell
	}
	return "/bin/sh"
}

type unixTerminalProcess struct {
	cmd       *exec.Cmd
	file      *os.File
	closeOnce sync.Once
	closeErr  error
}

func startPersonalTerminalProcess(shell, dir string, cols, rows int) (terminalProcess, error) {
	cmd := exec.Command(shell)
	cmd.Dir = dir
	file, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
	if err != nil {
		return nil, err
	}
	return &unixTerminalProcess{cmd: cmd, file: file}, nil
}

func (t *unixTerminalProcess) Read(p []byte) (int, error) {
	return t.file.Read(p)
}

func (t *unixTerminalProcess) Write(p []byte) (int, error) {
	return t.file.Write(p)
}

func (t *unixTerminalProcess) Resize(cols, rows int) error {
	return pty.Setsize(t.file, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
}

func (t *unixTerminalProcess) Close() error {
	t.closeOnce.Do(func() {
		if t.cmd.Process != nil {
			_ = t.cmd.Process.Kill()
		}
		if err := t.file.Close(); err != nil && !os.IsNotExist(err) {
			t.closeErr = fmt.Errorf("close terminal PTY: %w", err)
		}
		if t.cmd.Process != nil {
			_ = t.cmd.Wait()
		}
	})
	return t.closeErr
}
