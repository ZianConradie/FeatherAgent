//go:build windows

package tools

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestWindowsConPTYTerminalRunContextCancels(t *testing.T) {
	root := t.TempDir()
	manager := NewProcessManager()
	defer manager.Close()
	tool := &TerminalTool{WorkDir: root, Shell: testShell(t), Manager: manager, Enabled: true}
	ctx, cancel := context.WithTimeout(context.Background(), 750*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := tool.Execute(ctx, commandJSON("Start-Sleep -Seconds 30", "Start-Sleep -Seconds 30"))
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "context deadline exceeded") {
			t.Fatalf("terminal cancellation error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ConPTY terminal did not stop after run context cancellation")
	}
}
