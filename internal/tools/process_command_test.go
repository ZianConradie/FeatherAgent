package tools

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestShellInvocationUsesPlatformSyntax(t *testing.T) {
	name, args := invocationForShell("linux", "/bin/bash", "echo $HOME")
	if name != "/bin/bash" || !reflect.DeepEqual(args, []string{"-lc", "echo $HOME"}) {
		t.Fatalf("Unix invocation = %q %#v", name, args)
	}
	name, args = invocationForShell("windows", `C:\Program Files\PowerShell\pwsh.exe`, "Write-Output 'hello world'")
	if name != `C:\Program Files\PowerShell\pwsh.exe` || len(args) != 5 || args[0] != "-NoLogo" || args[1] != "-NoProfile" || args[2] != "-NonInteractive" || args[3] != "-Command" {
		t.Fatalf("PowerShell invocation arguments = %q %#v", name, args)
	}
	for _, expected := range []string{"$ErrorActionPreference = 'Continue'", "Write-Output 'hello world'", "exit $LASTEXITCODE"} {
		if !strings.Contains(args[4], expected) {
			t.Errorf("PowerShell script missing %q: %s", expected, args[4])
		}
	}
}

func TestResolveShellPreferenceAndWindowsFallback(t *testing.T) {
	lookup := func(names map[string]string) func(string) (string, error) {
		return func(s string) (string, error) {
			if v := names[s]; v != "" {
				return v, nil
			}
			return "", errors.New("not found")
		}
	}
	if got := resolveShell("windows", `C:\custom\shell.exe`, "", "", lookup(nil)); got != `C:\custom\shell.exe` {
		t.Fatalf("configured shell=%q", got)
	}
	if got := resolveShell("windows", "", "ignored", "", lookup(map[string]string{"pwsh.exe": `C:\pwsh.exe`})); got != `C:\pwsh.exe` {
		t.Fatalf("pwsh preference=%q", got)
	}
	if got := resolveShell("windows", "", "ignored", "", lookup(map[string]string{"powershell.exe": `C:\legacy\powershell.exe`})); got != `C:\legacy\powershell.exe` {
		t.Fatalf("legacy fallback=%q", got)
	}
	if got := resolveShell("windows", "", "ignored", `C:\Windows`, lookup(nil)); got != `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe` {
		t.Fatalf("system Windows PowerShell fallback=%q", got)
	}
	if got := resolveShell("darwin", "", "/bin/zsh", "", lookup(nil)); got != "/bin/zsh" {
		t.Fatalf("Unix SHELL=%q", got)
	}
	if got := resolveShell("linux", "", "", "", lookup(nil)); got != "/bin/sh" {
		t.Fatalf("Unix fallback=%q", got)
	}
}
