//go:build windows

package tools

import (
	"os/exec"
	"testing"

	"golang.org/x/sys/windows"
)

func TestConfigureProcessHidesCapturedCommandShell(t *testing.T) {
	cmd := exec.Command("powershell.exe")
	configureProcess(cmd)
	attr := cmd.SysProcAttr
	if attr == nil {
		t.Fatal("process attributes are nil")
	}
	if !attr.HideWindow {
		t.Fatal("captured command shell can create a visible console window")
	}
	if attr.CreationFlags&windows.CREATE_NO_WINDOW == 0 {
		t.Fatalf("process creation flags=%#x, missing CREATE_NO_WINDOW", attr.CreationFlags)
	}
}
