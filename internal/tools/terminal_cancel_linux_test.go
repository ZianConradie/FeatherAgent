//go:build linux

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestCancelledForegroundCommandTerminatesProcessTree(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	root := t.TempDir()
	manager := NewProcessManager()
	t.Cleanup(func() { _ = manager.Close() })
	tool := &TerminalTool{WorkDir: root, Manager: manager, Enabled: true}
	pidFile := filepath.Join(root, "pid")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := tool.Execute(ctx, json.RawMessage(`{"command":"echo $$ > `+pidFile+`; sleep 30","timeout":60}`))
		done <- err
	}()

	var pid int
	deadline := time.Now().Add(2 * time.Second)
	for {
		data, err := os.ReadFile(pidFile)
		if err == nil {
			if value, parseErr := strconv.Atoi(strings.TrimSpace(string(data))); parseErr == nil && value > 0 {
				pid = value
				break
			}
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("foreground command did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}

	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled command reported success")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled foreground command did not return")
	}

	deadline = time.Now().Add(2 * time.Second)
	for {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("foreground process %d is still alive after cancellation (kill error %v)", pid, err)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Intentionally detached background work is owned by the process manager
	// and must not be torn down by a turn cancellation.
	background, err := tool.startBackground(context.Background(), "sleep 30", root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		args, _ := json.Marshal(map[string]any{"action": "kill", "process_id": background})
		_, _ = (&ProcessTool{Manager: manager}).Execute(context.Background(), args)
	})
	process := &ProcessTool{Manager: manager}
	listArgs, _ := json.Marshal(map[string]any{"action": "list"})
	out, err := process.Execute(context.Background(), listArgs)
	if err != nil || !strings.Contains(out, background) || !strings.Contains(out, "running") {
		t.Fatalf("detached background process was not preserved: %q, %v", out, err)
	}
}
