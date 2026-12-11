//go:build windows

package tools

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/UserExistsError/conpty"
)

func setupPTY(*exec.Cmd) (*os.File, func(), error) {
	return nil, nil, fmt.Errorf("ConPTY requires the native Windows launch path")
}

func setupPTYCommand(cmd *exec.Cmd) (*conpty.ConPty, *os.File, func(), error) {
	if !conpty.IsConPtyAvailable() {
		return nil, nil, nil, conpty.ErrConPtyUnsupported
	}
	args := append([]string{cmd.Path}, cmd.Args[1:]...)
	for i := range args {
		args[i] = windowsQuoteArg(args[i])
	}
	cp, err := conpty.Start(strings.Join(args, " "), conpty.ConPtyWorkDir(cmd.Dir), conpty.ConPtyEnv(cmd.Env))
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

// windowsQuoteArg implements the CommandLineToArgvW escaping convention.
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
