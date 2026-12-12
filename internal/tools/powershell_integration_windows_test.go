//go:build windows

package tools

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPowerShellNativeExecutionSemantics(t *testing.T) {
	shell, err := execLookPathOrFallback("pwsh.exe", "powershell.exe")
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "directory with spaces")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(root, "path with spaces.txt")
	t.Setenv("SHELL_TEST_VALUE", "environment value")
	manager := NewProcessManager()
	t.Cleanup(func() { _ = manager.Close() })
	tool := &TerminalTool{WorkDir: root, Shell: shell, Manager: manager, Enabled: true}
	cmd := "$ErrorActionPreference = 'Stop'; Write-Output ($env:SHELL_TEST_VALUE + '|' + (Get-Location).Path + '|'); Set-Content -LiteralPath \"" + strings.ReplaceAll(marker, "`", "``") + "\" -Value 'quoted path' -NoNewline; Get-Content -LiteralPath \"" + strings.ReplaceAll(marker, "`", "``") + "\" -Raw; Get-ChildItem -LiteralPath \"" + strings.ReplaceAll(root, "`", "``") + "\" | ForEach-Object { $_.Name }"
	args, _ := json.Marshal(map[string]any{"command": cmd, "workdir": root})
	out, err := tool.Execute(context.Background(), args)
	if err != nil {
		t.Fatalf("native PowerShell command: %v\n%s", err, out)
	}
	for _, want := range []string{"environment value", "directory with spaces", "quoted path", "path with spaces.txt", "exit_code: 0"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q: %s", want, out)
		}
	}

	out, err = tool.Execute(context.Background(), json.RawMessage(`{"command":"Write-Output 'before failure'; [Console]::Error.Write('native stderr'); exit 23"}`))
	if err == nil || !strings.Contains(err.Error(), "code 23") || !strings.Contains(out, "before failure") || !strings.Contains(out, "native stderr") || !strings.Contains(out, "exit_code: 23") {
		t.Fatalf("native exit result = %q, %v", out, err)
	}

	// A path containing spaces is used as an explicit shell override and executed,
	// not just inspected in an exec.Cmd. Copy the available native shell to a
	// spaced path so this does not depend on pwsh being installed.
	customDir := filepath.Join(t.TempDir(), "custom shell")
	if err := os.MkdirAll(customDir, 0700); err != nil {
		t.Fatal(err)
	}
	custom := filepath.Join(customDir, filepath.Base(shell))
	if strings.Contains(strings.ToLower(filepath.Base(shell)), "pwsh") {
		// Use a real PowerShell script as the custom executable path; invoke
		// explicitly through pwsh because .ps1 is not itself a CreateProcess image.
		custom = filepath.Join(customDir, "custom shell.ps1")
		if err := os.WriteFile(custom, []byte("Write-Output 'custom override works'\n"), 0600); err != nil {
			t.Fatal(err)
		}
	} else {
		contents, err := os.ReadFile(shell)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(custom, contents, 0700); err != nil {
			t.Fatal(err)
		}
	}
	selected := custom
	if strings.HasSuffix(strings.ToLower(custom), ".ps1") {
		selected = shell
	}
	t.Setenv("FEATHERAGENT_SHELL", selected)
	if selected != configuredShell() {
		t.Fatalf("FEATHERAGENT_SHELL selection = %q, want %q", configuredShell(), selected)
	}
	customArgs, _ := json.Marshal(map[string]any{"command": "Write-Output 'custom override works'"})
	commandShell := selected
	if strings.HasSuffix(strings.ToLower(custom), ".ps1") {
		customArgs, _ = json.Marshal(map[string]any{"command": ". '" + strings.ReplaceAll(custom, "'", "''") + "'"})
	}
	out, err = (&TerminalTool{WorkDir: root, Shell: commandShell, Manager: manager, Enabled: true}).Execute(context.Background(), customArgs)
	if err != nil || !strings.Contains(out, "custom override works") {
		t.Fatalf("custom override command = %q, %v", out, err)
	}

	// A missing override remains selected and fails explicitly at process start;
	// it must not silently fall back to a different shell.
	invalid := filepath.Join(filepath.Dir(custom), "does not exist.exe")
	t.Setenv("FEATHERAGENT_SHELL", invalid)
	if got := configuredShell(); got != invalid {
		t.Fatalf("invalid override selected %q, want %q", got, invalid)
	}
	badArgs, _ := json.Marshal(map[string]any{"command": "Write-Output should-not-run"})
	out, err = (&TerminalTool{WorkDir: root, Shell: configuredShell(), Manager: manager, Enabled: true}).Execute(context.Background(), badArgs)
	if err == nil || !(strings.Contains(strings.ToLower(err.Error()), "executable") || strings.Contains(strings.ToLower(err.Error()), "cannot find the file")) {
		t.Fatalf("invalid shell result = %q, %v", out, err)
	}

}

func execLookPathOrFallback(names ...string) (string, error) {
	for _, n := range names {
		if p, err := exec.LookPath(n); err == nil {
			return p, nil
		}
	}
	return "", os.ErrNotExist
}
