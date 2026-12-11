//go:build !windows

package tools

import "os/exec"

func newPlatformPTYProcess(*exec.Cmd) ManagedProcess { return nil }
