package tools

import (
	"runtime"
	"strings"
)

// ShellEnvironment describes the actual shell contract used by terminal commands.
func ShellEnvironment() (osName, shell, syntax string) {
	osName = runtime.GOOS
	shell = configuredShell()
	base := strings.ToLower(shell)
	if i := strings.LastIndexAny(base, `/\\`); i >= 0 {
		base = base[i+1:]
	}
	if runtime.GOOS == "windows" {
		if strings.Contains(base, "pwsh") {
			return osName, shell, "PowerShell 7 syntax"
		}
		return osName, shell, "Windows PowerShell syntax"
	}
	if strings.Contains(base, "zsh") {
		return osName, shell, "zsh/POSIX shell syntax"
	}
	return osName, shell, "POSIX shell syntax"
}
