package tools

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/rtk"
)

type errorServiceDetector struct{}

func (errorServiceDetector) ClassifyService(context.Context, string, string) (bool, error) {
	return false, errors.New("classifier offline")
}

func fakeRTK(t *testing.T, body string) string {
	t.Helper()
	t.Setenv("FEATHERAGENT_RTK_BIN", "")
	dir := t.TempDir()
	name := "feather-rtk"
	if runtime.GOOS == "windows" {
		name += ".cmd"
		body = rtk.WindowsRTKFixtureBody(body)
	}
	path := filepath.Join(dir, name)
	contents := "#!/bin/sh\n" + body + "\n"
	if runtime.GOOS == "windows" {
		contents = "@echo off\r\n" + body + "\r\n"
	}
	if err := os.WriteFile(path, []byte(contents), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func spoolPath(t *testing.T, output string) string {
	t.Helper()
	for _, line := range strings.Split(output, "\n") {
		if strings.HasPrefix(line, "output_file: ") {
			return strings.TrimPrefix(line, "output_file: ")
		}
	}
	t.Fatalf("output_file missing from %q", output)
	return ""
}

// TestTerminalRTKCompressionKeepsFullOutput verifies that the model receives
// compressed output while the user-accessible spool keeps the complete text.
func TestTerminalRTKCompressionKeepsFullOutput(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHELL", "/bin/sh")
	manager := NewProcessManager()
	t.Cleanup(func() { _ = manager.Close() })
	raw := strings.Repeat("raw-output-", 20)
	command := commandForOS(t, "[Console]::Write(\""+raw+"`n\")", "printf '"+raw+"\\n'")
	arguments, _ := json.Marshal(map[string]any{"command": command})
	tool := &TerminalTool{WorkDir: root, Manager: manager, Enabled: true, RTK: &rtk.Compressor{Path: fakeRTK(t, `printf 'COMPRESSED'`), Timeout: time.Second}}

	out, err := tool.Execute(context.Background(), arguments)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "COMPRESSED") || !strings.Contains(out, "rtk_applied: true") {
		t.Fatalf("model output was not compressed: %q", out)
	}
	if strings.Contains(out, raw) {
		t.Fatal("model output leaked the full uncompressed text")
	}
	if !strings.Contains(out, "rtk_original_bytes: "+strconv.Itoa(len(raw)+1)) {
		t.Fatalf("original size missing from %q", out)
	}
	data, err := os.ReadFile(spoolPath(t, out))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != raw+"\n" {
		t.Fatalf("full spool output = %q, want %q", string(data), raw+"\n")
	}
}

// TestTerminalRTKReportsTokenSavings verifies savings use token counts rather
// than byte lengths.
func TestTerminalRTKReportsTokenSavings(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHELL", "/bin/sh")
	manager := NewProcessManager()
	t.Cleanup(func() { _ = manager.Close() })
	raw := strings.Repeat("raw-output-", 20)
	command := commandForOS(t, "[Console]::Write(\""+raw+"`n\")", "printf '"+raw+"\\n'")
	arguments, _ := json.Marshal(map[string]any{"command": command})
	tool := &TerminalTool{
		WorkDir: root, Manager: manager, Enabled: true,
		RTK:        &rtk.Compressor{Path: fakeRTK(t, `printf 'COMPRESSED'`), Timeout: time.Second},
		TokenCount: func(value string) int { return len(value) },
	}
	out, err := tool.Execute(context.Background(), arguments)
	if err != nil {
		t.Fatal(err)
	}
	// Windows cmd.exe fixtures emit a CRLF after echoing their payload; those
	// two bytes are counted as tokens by this deliberately byte-based estimator.
	compressedTokens := len("COMPRESSED")
	if runtime.GOOS == "windows" {
		compressedTokens += 2
	}
	if !strings.Contains(out, "rtk_original_tokens: "+strconv.Itoa(len(raw)+1)) || !strings.Contains(out, "rtk_saved_tokens: "+strconv.Itoa(len(raw)+1-compressedTokens)) {
		t.Fatalf("token savings missing from %q", out)
	}
}

// TestTerminalRTKFallbackKeepsRawOutput verifies graceful fallback when the
// companion is unavailable or fails.
func TestTerminalRTKFallbackKeepsRawOutput(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHELL", "/bin/sh")
	manager := NewProcessManager()
	t.Cleanup(func() { _ = manager.Close() })
	raw := strings.Repeat("fallback-", 20)
	command := commandForOS(t, "[Console]::Write(\""+raw+"`n\")", "printf '"+raw+"\\n'")
	arguments, _ := json.Marshal(map[string]any{"command": command})
	tool := &TerminalTool{WorkDir: root, Manager: manager, Enabled: true, RTK: &rtk.Compressor{Path: fakeRTK(t, `echo 'broken' >&2; exit 2`), Timeout: time.Second}}

	out, err := tool.Execute(context.Background(), arguments)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, raw) {
		t.Fatalf("fallback output lost the raw text: %q", out)
	}
	if !strings.Contains(out, "rtk_applied: false") {
		t.Fatalf("fallback was reported as applied: %q", out)
	}
}

func TestServiceClassificationModes(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SHELL", "/bin/sh")
	manager := NewProcessManager()
	t.Cleanup(func() { _ = manager.Close() })
	tool := &TerminalTool{WorkDir: root, Manager: manager, Enabled: true}

	// A non-service command above the threshold runs in the foreground.
	manager.Classifier = fixedServiceDetector(false)
	args, _ := json.Marshal(map[string]any{"command": commandForOS(t, "Write-Output 'foreground'", "printf 'foreground'"), "timeout": 601})
	out, err := tool.Execute(context.Background(), args)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "foreground") || strings.Contains(out, "status: running") {
		t.Fatalf("non-service did not run in the foreground: %q", out)
	}

	// Classification errors are reported instead of silently backgrounding.
	manager.Classifier = errorServiceDetector{}
	args, _ = json.Marshal(map[string]any{"command": commandForOS(t, "Write-Output 'x'", "printf 'x'"), "timeout": 601})
	if _, err := tool.Execute(context.Background(), args); err == nil || !strings.Contains(err.Error(), "service classification") {
		t.Fatalf("classification error = %v", err)
	}

	// Timeouts at or below the threshold never invoke the classifier.
	manager.Classifier = errorServiceDetector{}
	args, _ = json.Marshal(map[string]any{"command": commandForOS(t, "Write-Output 'short'", "printf 'short'"), "timeout": 600})
	out, err = tool.Execute(context.Background(), args)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "short") {
		t.Fatalf("short command output = %q", out)
	}
}
