package tools

import (
	"encoding/json"
	"runtime"
	"testing"
)

func testShell(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return ""
	}
	return "/bin/sh"
}

func commandJSON(windows, unix string) json.RawMessage {
	command := unix
	if runtime.GOOS == "windows" {
		command = windows
	}
	data, _ := json.Marshal(map[string]string{"command": command})
	return data
}

func commandForOS(t *testing.T, windows, unix string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return windows
	}
	return unix
}
