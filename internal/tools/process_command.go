package tools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func configureCommand(cmd *exec.Cmd) {
	configureProcess(cmd)
	cmd.Cancel = func() error { return killProcess(cmd) }
	cmd.WaitDelay = 2 * time.Second
}

func shellCommand(ctx context.Context, command, workdir string) *exec.Cmd {
	return shellCommandWithShell(ctx, command, workdir, "")
}

func shellCommandWithShell(ctx context.Context, command, workdir, preferred string) *exec.Cmd {
	shell, args := shellInvocationWithShell(command, preferred)
	cmd := exec.CommandContext(ctx, shell, args...)
	cmd.Dir = workdir
	configureCommand(cmd)
	return cmd
}

func shellInvocation(command string) (string, []string) { return shellInvocationWithShell(command, "") }
func shellInvocationWithShell(command, preferred string) (string, []string) {
	shell := configuredShell()
	if strings.TrimSpace(preferred) != "" {
		shell = preferred
	}
	return invocationForShell(runtime.GOOS, shell, command)
}

func invocationForShell(goos, shell, command string) (string, []string) {
	if goos != "windows" {
		return shell, []string{"-lc", command}
	}
	base := strings.ToLower(filepath.Base(shell))
	prefix := "$ErrorActionPreference = 'Continue'; "
	if strings.HasPrefix(base, "pwsh") {
		prefix += "$PSNativeCommandUseErrorActionPreference = $true; "
	}
	script := prefix + command + "; if ($LASTEXITCODE -ne $null) { exit $LASTEXITCODE }\n"
	return shell, []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-Command", script}
}

func configuredShell() string {
	return resolveShellWithLookPath(runtime.GOOS, os.Getenv("FEATHERAGENT_SHELL"), os.Getenv("SHELL"), os.Getenv("SystemRoot"), exec.LookPath)
}

func resolveShell(goos, preferred, legacy, systemRoot string, lookPath func(string) (string, error)) string {
	return resolveShellWithLookPath(goos, preferred, legacy, systemRoot, lookPath)
}
func windowsPowerShellPath(systemRoot string) string {
	if systemRoot == "" {
		return "powershell.exe"
	}
	return strings.TrimRight(systemRoot, `\/`) + `\System32\WindowsPowerShell\v1.0\powershell.exe`
}

func resolveShellWithLookPath(goos, preferred, legacy, systemRoot string, lookPath func(string) (string, error)) string {
	if preferred = strings.TrimSpace(preferred); preferred != "" {
		return preferred
	}
	if goos != "windows" {
		if legacy = strings.TrimSpace(legacy); legacy != "" {
			return legacy
		}
		return "/bin/sh"
	}
	if shell, err := lookPath("pwsh.exe"); err == nil {
		return shell
	}
	if shell, err := lookPath("pwsh"); err == nil {
		return shell
	}
	if systemRoot != "" {
		return windowsPowerShellPath(systemRoot)
	}
	if shell, err := lookPath("powershell.exe"); err == nil {
		return shell
	}
	return "powershell.exe"
}
