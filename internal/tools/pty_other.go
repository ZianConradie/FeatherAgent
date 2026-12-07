//go:build !linux

package tools

import (
	"errors"
	"os"
	"os/exec"
)

func setupPTY(*exec.Cmd) (*os.File, func(), error) {
	return nil, nil, errors.New("pseudo-terminals are supported only on Linux")
}
