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

	// Explicit custom-shell selection is honored by the same command constructor.
	custom := filepath.Join(t.TempDir(), "custom shell", "pwsh.exe")
	if err := os.MkdirAll(filepath.Dir(custom), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(custom, []byte("placeholder"), 0600); err != nil {
		t.Fatal(err)
	}
	customTool := &TerminalTool{WorkDir: root, Shell: shell, Manager: manager, Enabled: true}
	customTool.Shell = custom
	if got := shellCommandWithShell(context.Background(), "Write-Output custom", root, customTool.Shell).Path; got != custom {
		t.Fatalf("custom shell executable = %q, want %q", got, custom)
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
