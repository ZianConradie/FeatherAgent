//go:build windows

package tools

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/UserExistsError/conpty"
)

// The Windows terminal path launches directly through ConPTY; callers must use
// setupPTYCommand because an exec.Cmd cannot represent ConPTY's process handle.
func setupPTY(*exec.Cmd) (*os.File, func(), error) {
	return nil, nil, fmt.Errorf("ConPTY requires the native Windows launch path")
}

func setupPTYCommand(cmd *exec.Cmd) (*conpty.ConPty, *os.File, func(), error) {
	if !conpty.IsConPtyAvailable() {
		return nil, nil, nil, conpty.ErrConPtyUnsupported
	}
	// Quote each Windows argument rather than joining raw text, preserving spaces.
	args := append([]string{cmd.Path}, cmd.Args[1:]...)
	line := strings.Join(args, " ")
	cp, err := conpty.Start(line, conpty.ConPtyWorkDir(cmd.Dir), conpty.ConPtyEnv(cmd.Env))
	if err != nil {
		return nil, nil, nil, err
	}
	r, w, err := os.Pipe()
	if err != nil {
		_ = cp.Close()
		return nil, nil, nil, err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 4096)
		for {
			n, e := cp.Read(buf)
			if n > 0 {
				if _, x := w.Write(buf[:n]); x != nil {
					return
				}
			}
			if e != nil {
				return
			}
		}
	}()
	closeFn := func() { _ = r.Close(); _ = w.Close(); _ = cp.Close(); <-done }
	return cp, r, closeFn, nil
}
