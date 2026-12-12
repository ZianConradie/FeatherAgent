//go:build windows

package tools

import "os/exec"

func newPlatformPTYProcess(cmd *exec.Cmd) ManagedProcess { return newConPTYManagedProcess(cmd) }
