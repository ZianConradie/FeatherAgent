package tools

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/featheragent/featheragent/internal/agent"
)

func processCall(t *testing.T, tool *ProcessTool, action, id, data string, timeout, offset, limit int) (string, error) {
	t.Helper()
	args, err := json.Marshal(map[string]any{"action": action, "process_id": id, "data": data, "timeout": timeout, "offset": offset, "limit": limit})
	if err != nil {
		t.Fatal(err)
	}
	return tool.Execute(context.Background(), args)
}

func TestProcessDocumentedActionsAndHandoff(t *testing.T) {
	t.Setenv("FEATHERAGENT_SHELL", testShell(t))
	root := t.TempDir()
	parent, child := NewProcessManager(), NewProcessManager()
	t.Cleanup(func() { _ = parent.Close(); _ = child.Close() })
	if err := child.SetParent(parent); err != nil {
		t.Fatal(err)
	}
	terminal := &TerminalTool{WorkDir: root, Manager: child, Enabled: true}
	process := &ProcessTool{Manager: child}

	command := `echo ready; IFS= read -r first; IFS= read -r second; echo "$first|$second"`
	if runtime.GOOS == "windows" {
		command = `Write-Output ready; $first = [Console]::ReadLine(); $second = [Console]::ReadLine(); Write-Output ($first + '|' + $second)`
	}
	id, err := terminal.startBackground(context.Background(), command, root)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := processCall(t, process, "list", "", "", 0, 0, 0); err != nil || !strings.Contains(out, id) {
		t.Fatalf("list = %q, %v", out, err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		out, err := processCall(t, process, "poll", id, "", 0, 0, 0)
		if err == nil && strings.Contains(out, "ready") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("background process did not start: %q, %v", out, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := processCall(t, process, "write", id, "one\n", 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := processCall(t, process, "submit", id, "two", 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	if out, err := processCall(t, process, "wait", id, "", 2, 0, 0); err != nil || !strings.Contains(out, "status: completed") {
		t.Fatalf("wait = %q, %v", out, err)
	}
	if out, err := processCall(t, process, "poll", id, "", 0, 0, 0); err != nil || !strings.Contains(out, "one|two") {
		t.Fatalf("poll = %q, %v", out, err)
	}
	if out, err := processCall(t, process, "log", id, "", 0, 0, 1); err != nil || !strings.Contains(out, "ready") || !strings.Contains(out, "truncated: true") {
		t.Fatalf("first log page = %q, %v", out, err)
	}
	if out, err := processCall(t, process, "log", id, "", 0, 1, 2); err != nil || !strings.Contains(out, "one|two") {
		t.Fatalf("second log page = %q, %v", out, err)
	}
	if _, err := processCall(t, process, "handoff", id, "needed by parent", 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := processCall(t, process, "poll", id, "", 0, 0, 0); err == nil {
		t.Fatal("child retained access after handoff")
	}
	if out, err := processCall(t, &ProcessTool{Manager: parent}, "list", "", "", 0, 0, 0); err != nil || !strings.Contains(out, "needed by parent") {
		t.Fatalf("parent list = %q, %v", out, err)
	}

	stdinID, err := terminal.startBackground(context.Background(), commandForOS(t,
		`$null = [Console]::In.ReadToEnd(); Write-Output eof`,
		"cat >/dev/null; echo eof"), root)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := processCall(t, process, "close", stdinID, "", 0, 0, 0); err != nil || !strings.Contains(out, "stdin closed") {
		t.Fatalf("close = %q, %v", out, err)
	}
	if out, err := processCall(t, process, "wait", stdinID, "", 2, 0, 0); err != nil || !strings.Contains(out, "eof") {
		t.Fatalf("wait after close = %q, %v", out, err)
	}

	killID, err := terminal.startBackground(context.Background(), commandForOS(t, "Start-Sleep -Seconds 30", "sleep 30"), root)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := processCall(t, process, "kill", killID, "", 0, 0, 0); err != nil || !strings.Contains(out, "sent kill") {
		t.Fatalf("kill = %q, %v", out, err)
	}
	if _, err := processCall(t, process, "wait", killID, "", 2, 0, 0); err != nil {
		t.Fatal(err)
	}

	noParent := NewProcessManager()
	defer noParent.Close()
	noParentTerminal := &TerminalTool{WorkDir: root, Manager: noParent, Enabled: true}
	noParentID, err := noParentTerminal.startBackground(context.Background(), commandForOS(t, "Start-Sleep -Seconds 30", "sleep 30"), root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := processCall(t, &ProcessTool{Manager: noParent}, "handoff", noParentID, "purpose", 0, 0, 0); err == nil || !strings.Contains(err.Error(), "requires a parent") {
		t.Fatalf("handoff without parent error = %v", err)
	}
}

func TestTerminalKeepsCompleteOutputBeyondModelLimit(t *testing.T) {
	t.Setenv("FEATHERAGENT_SHELL", testShell(t))
	manager := NewProcessManager()
	t.Cleanup(func() { _ = manager.Close() })
	terminal := &TerminalTool{WorkDir: t.TempDir(), Manager: manager, Enabled: true}
	var completion json.RawMessage
	command := `head -c 4500000 /dev/zero | tr '\000' x; printf END`
	if runtime.GOOS == "windows" {
		command = "$s = 'x' * 4500000; [Console]::Write($s + 'END')"
	}
	args, _ := json.Marshal(map[string]string{"command": command})
	out, err := terminal.ExecuteWithEvents(context.Background(), args, func(event agent.ToolEvent) bool {
		if event.Type == agent.EventProcessComplete || event.Type == agent.EventProcessFailed {
			completion = event.Data
		}
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	manager.mu.Lock()
	var entry *processEntry
	for _, candidate := range manager.items {
		entry = candidate
	}
	manager.mu.Unlock()
	if entry == nil {
		t.Fatal("foreground process was not registered")
	}
	var metadata struct {
		Truncated            bool `json:"truncated"`
		ModelOutputTruncated bool `json:"model_output_truncated"`
	}
	if err := json.Unmarshal(completion, &metadata); err != nil || !metadata.Truncated || !metadata.ModelOutputTruncated {
		t.Fatalf("completion truncation metadata = %s, %v", completion, err)
	}
	if !strings.Contains(out, "output (first 32 KiB") || !strings.Contains(out, "output_file: "+entry.output.Path()) {
		t.Fatal("terminal result lacks bounded-output guidance or retrieval path")
	}
	if got, want := entry.output.Size(), int64(4500003); got != want || !entry.output.Truncated() {
		t.Fatalf("spooled output size/truncation = %d/%t, want %d/true", got, entry.output.Truncated(), want)
	}
	if got := len(entry.output.String()); got != maxProcessOutput {
		t.Fatalf("in-memory prefix size = %d, want %d", got, maxProcessOutput)
	}
	process := &ProcessTool{Manager: manager}
	firstPage, err := processCall(t, process, "poll", entry.id, "", 0, 0, 0)
	if err != nil || !strings.Contains(firstPage, fmt.Sprintf("next_offset: %d", maxModelOutputBytes)) {
		t.Fatalf("first output page = %q, %v", firstPage[:min(len(firstPage), 120)], err)
	}
	var lastPage string
	for pages := 0; pages < int(entry.output.Size()/maxModelOutputBytes)+2; pages++ {
		lastPage, err = processCall(t, process, "poll", entry.id, "", 0, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(lastPage, "END") {
			break
		}
	}
	if !strings.Contains(lastPage, "END") || !strings.Contains(lastPage, "next_offset: 4500003") {
		t.Fatalf("last output page = %q, %v", lastPage, err)
	}
	waitResult, err := processCall(t, process, "wait", entry.id, "", 0, 0, 0)
	if err != nil || len(waitResult) > maxModelOutputBytes+1000 || !strings.Contains(waitResult, "output limited to first 32 KiB") {
		t.Fatalf("wait output was not model-bounded: len=%d err=%v", len(waitResult), err)
	}
	path := entry.output.Path()
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("completed spool remains after manager cleanup: %v", err)
	}
}

func TestProcessManagerCleanupStopsProcessesAndRemovesSpools(t *testing.T) {
	t.Setenv("FEATHERAGENT_SHELL", testShell(t))
	root := t.TempDir()
	manager := NewProcessManager()
	terminal := &TerminalTool{WorkDir: root, Manager: manager, Enabled: true}
	completedID, err := terminal.startBackground(context.Background(), commandForOS(t, "Write-Output done", "printf done"), root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := processCall(t, &ProcessTool{Manager: manager}, "wait", completedID, "", 2, 0, 0); err != nil {
		t.Fatal(err)
	}
	runningID, err := terminal.startBackground(context.Background(), commandForOS(t, "Start-Sleep -Seconds 30", "sleep 30"), root)
	if err != nil {
		t.Fatal(err)
	}
	completed, _ := manager.lookup(completedID)
	running, _ := manager.lookup(runningID)
	paths := []string{completed.output.Path(), running.output.Path()}
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("spool %q remains after cleanup: %v", path, err)
		}
	}
}

func waitForTestFile(t *testing.T, path string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitForTestFileOrProcess(t *testing.T, path string, timeout time.Duration, result <-chan error) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		select {
		case err := <-result:
			if err != nil {
				t.Fatalf("command ended before creating %s: %v", path, err)
			}
			t.Fatalf("command completed before creating %s", path)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// foregroundChildCommand starts a descendant that records its startup, waits,
// then writes a completion marker. The outer shell waits for the descendant, so
// cancellation must terminate the process tree to prevent the marker.
func foregroundChildCommand(t *testing.T, root, marker, started string, delayMS int) string {
	t.Helper()
	if runtime.GOOS != "windows" {
		return fmt.Sprintf("sh -c 'touch %q; sleep %.2f; touch %q' & wait", started, float64(delayMS)/1000, marker)
	}
	escape := func(value string) string { return strings.ReplaceAll(value, "'", "''") }
	content := fmt.Sprintf("Set-Content -LiteralPath '%s' -Value x\nStart-Sleep -Milliseconds %d\nSet-Content -LiteralPath '%s' -Value x\n",
		escape(started), delayMS, escape(marker))
	words := utf16.Encode([]rune(content))
	encoded := make([]byte, len(words)*2)
	for index, word := range words {
		binary.LittleEndian.PutUint16(encoded[index*2:], word)
	}
	encodedCommand := base64.StdEncoding.EncodeToString(encoded)
	shell := escape(configuredShell())
	return fmt.Sprintf(`$child = Start-Process -FilePath '%s' -ArgumentList '-NoLogo -NoProfile -EncodedCommand %s' -PassThru -WindowStyle Hidden; Wait-Process -Id $child.Id`, shell, encodedCommand)
}

func TestForegroundCancellationStopsChildProcess(t *testing.T) {
	t.Setenv("FEATHERAGENT_SHELL", testShell(t))
	root := t.TempDir()
	manager := NewProcessManager()
	t.Cleanup(func() { _ = manager.Close() })
	terminal := &TerminalTool{WorkDir: root, Manager: manager, Enabled: true}
	marker := filepath.Join(root, "child-finished")
	started := marker + ".started"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Keep a real descendant alive while the outer shell waits. The marker
	// distinguishes killing only the shell from terminating its process group.
	command := foregroundChildCommand(t, root, marker, started, 250)
	result := make(chan error, 1)
	go func() {
		_, err := terminal.Execute(ctx, json.RawMessage(fmt.Sprintf(`{"command":%q}`, command)))
		result <- err
	}()
	waitForTestFileOrProcess(t, started, 5*time.Second, result)
	cancel()
	if err := <-result; err == nil {
		t.Fatal("cancelled foreground command succeeded")
	}
	time.Sleep(400 * time.Millisecond)
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("child process survived cancellation and created marker: %v", err)
	}
}

func TestForegroundTimeoutStopsChildProcess(t *testing.T) {
	t.Setenv("FEATHERAGENT_SHELL", testShell(t))
	root := t.TempDir()
	manager := NewProcessManager()
	t.Cleanup(func() { _ = manager.Close() })
	terminal := &TerminalTool{WorkDir: root, Manager: manager, Enabled: true}
	marker := filepath.Join(root, "timeout-child-finished")
	started := marker + ".started"
	// Leave enough startup headroom for loaded native Windows runners. The
	// child still outlives the command timeout, so the marker assertion proves
	// that timeout cleanup terminates the descendant before it can finish.
	command := foregroundChildCommand(t, root, marker, started, 12000)
	args, err := json.Marshal(map[string]any{"command": command, "timeout": 10})
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		_, err := terminal.Execute(context.Background(), args)
		result <- err
	}()
	waitForTestFileOrProcess(t, started, 9*time.Second, result)
	if err := <-result; err == nil {
		t.Fatal("timed out foreground command succeeded")
	}
	time.Sleep(500 * time.Millisecond)
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("child process survived timeout and created marker: %v", err)
	}
}

func TestBackgroundKillStopsChildProcess(t *testing.T) {
	t.Setenv("FEATHERAGENT_SHELL", testShell(t))
	root := t.TempDir()
	manager := NewProcessManager()
	t.Cleanup(func() { _ = manager.Close() })
	terminal := &TerminalTool{WorkDir: root, Manager: manager, Enabled: true}
	marker := filepath.Join(root, "background-child-finished")
	started := marker + ".started"
	// The background shell waits for a real descendant. Killing only the shell
	// would leave the descendant alive to create the marker.
	command := foregroundChildCommand(t, root, marker, started, 300)
	id, err := terminal.startBackground(context.Background(), command, root)
	if err != nil {
		t.Fatal(err)
	}
	waitForTestFile(t, started, 5*time.Second)
	if out, err := processCall(t, &ProcessTool{Manager: manager}, "kill", id, "", 0, 0, 0); err != nil {
		t.Fatalf("kill = %q, %v", out, err)
	}
	if _, err := processCall(t, &ProcessTool{Manager: manager}, "wait", id, "", 2, 0, 0); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("background child process survived kill and created marker: %v", err)
	}
}

func TestProcessManagerCleanupStopsBackgroundChildProcess(t *testing.T) {
	t.Setenv("FEATHERAGENT_SHELL", testShell(t))
	root := t.TempDir()
	manager := NewProcessManager()
	terminal := &TerminalTool{WorkDir: root, Manager: manager, Enabled: true}
	marker := filepath.Join(root, "cleanup-child-finished")
	started := marker + ".started"
	command := foregroundChildCommand(t, root, marker, started, 300)
	if _, err := terminal.startBackground(context.Background(), command, root); err != nil {
		t.Fatal(err)
	}
	waitForTestFile(t, started, 5*time.Second)
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("background child process survived manager cleanup and created marker: %v", err)
	}
}

func TestProcessManagerCleanupRejectsClosedParent(t *testing.T) {
	parent, child := NewProcessManager(), NewProcessManager()
	if err := parent.Close(); err != nil {
		t.Fatal(err)
	}
	if err := child.SetParent(parent); err == nil {
		t.Fatal("accepted closed parent manager")
	}
	_ = child.Close()
}

type failingServiceClassifier struct{ err error }

func (c failingServiceClassifier) ClassifyService(context.Context, string, string) (bool, error) {
	return false, c.err
}

func TestTerminalRequiresEnabledAndServiceClassifier(t *testing.T) {
	root := t.TempDir()
	manager := NewProcessManager()
	t.Cleanup(func() { _ = manager.Close() })
	args := json.RawMessage(`{"command":"true","timeout":601}`)
	if _, err := (&TerminalTool{WorkDir: root, Manager: manager}).Execute(context.Background(), args); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("default-disabled terminal error = %v", err)
	}
	tool := &TerminalTool{WorkDir: root, Manager: manager, Enabled: true}
	if _, err := tool.Execute(context.Background(), args); err == nil || !strings.Contains(err.Error(), "require a service classifier") {
		t.Fatalf("missing classifier error = %v", err)
	}
	want := errors.New("classification unavailable")
	manager.Classifier = failingServiceClassifier{err: want}
	if _, err := tool.Execute(context.Background(), args); !errors.Is(err, want) {
		t.Fatalf("classifier error = %v, want wrapped %v", err, want)
	}
}
