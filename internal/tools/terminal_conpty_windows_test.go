//go:build windows

package tools

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

func TestWindowsConPTYInteractiveInputOutputUnicodeResizeAndExit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := shellCommandWithShell(ctx, "$line = [Console]::ReadLine(); [Console]::WriteLine('got:' + $line); exit 7", "", testShell(t))
	p := newConPTYManagedProcess(cmd)
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	defer p.Cleanup()
	if p.PID() <= 0 {
		t.Fatalf("PID=%d", p.PID())
	}
	if err := p.Resize(100, 35); err != nil {
		t.Fatalf("resize: %v", err)
	}
	input, err := p.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(input, "héllo-世界\r\n"); err != nil {
		t.Fatal(err)
	}
	if err := input.Close(); err != nil {
		t.Fatalf("closing input adapter closed/failed session: %v", err)
	}
	readDone := make(chan string, 1)
	go func() {
		b := make([]byte, 1024)
		var out strings.Builder
		for {
			n, e := p.OutputFile().Read(b)
			if n > 0 {
				out.Write(b[:n])
				if strings.Contains(out.String(), "got:héllo-世界") {
					readDone <- out.String()
					return
				}
			}
			if e != nil {
				readDone <- out.String()
				return
			}
		}
	}()
	select {
	case out := <-readDone:
		if !strings.Contains(out, "got:héllo-世界") {
			t.Fatalf("missing unicode output: %q", out)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for PTY output")
	}
	code, waitErr := p.Wait()
	if code != 7 {
		t.Fatalf("Wait code=%d err=%v, want 7", code, waitErr)
	}
	if waitErr == nil || !strings.Contains(waitErr.Error(), "7") {
		t.Fatalf("nonzero exit wait error=%v", waitErr)
	}
}

func TestWindowsConPTYCancelAndRepeatedCleanup(t *testing.T) {
	for i := 0; i < 5; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		cmd := shellCommandWithShell(ctx, "Start-Sleep -Seconds 30", "", testShell(t))
		p := newConPTYManagedProcess(cmd)
		if err := p.Start(); err != nil {
			cancel()
			t.Fatal(err)
		}
		if err := p.Cancel(); err != nil {
			cancel()
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() { _, _ = p.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = p.Cleanup()
			cancel()
			t.Fatal("ConPTY wait timed out after cancellation")
		}
		if err := p.Cleanup(); err != nil {
			t.Fatal(err)
		}
		if err := p.Cleanup(); err != nil {
			t.Fatal(err)
		}
		cancel()
	}
}

func TestWindowsOrdinaryTerminalExecutionUnaffected(t *testing.T) {
	root := t.TempDir()
	manager := NewProcessManager()
	defer manager.Close()
	tool := &TerminalTool{WorkDir: root, Shell: testShell(t), Manager: manager, Enabled: true}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	out, err := tool.Execute(ctx, commandJSON("[Console]::Write('ordinary'); exit 0", "printf ordinary"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "ordinary") || !strings.Contains(out, "exit_code: 0") {
		t.Fatalf("ordinary terminal output=%q", out)
	}
}
