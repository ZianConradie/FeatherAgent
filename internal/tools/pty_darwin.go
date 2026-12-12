//go:build darwin

package tools

import (
	"github.com/creack/pty"
	"os"
	"os/exec"
	"syscall"
)

func setupPTY(cmd *exec.Cmd) (*os.File, func(), error) {
	master, slave, err := pty.Open()
	if err != nil {
		return nil, nil, err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	return master, func() { _ = slave.Close() }, nil
}
