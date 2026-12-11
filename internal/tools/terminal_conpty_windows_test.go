//go:build windows

package tools

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

func TestWindowsConPTYProcessStartupAndCompletion(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	p := newConPTYManagedProcess(shellCommandWithShell(ctx, "[Console]::Write('ready'); exit 0", "", testShell(t)))
	if p.PID() != 0 {
		t.Fatalf("pre-start PID=%d", p.PID())
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	if p.PID() <= 0 {
		t.Fatalf("invalid PID %d", p.PID())
	}
	out := make(chan string, 1)
	go func() {
		b := make([]byte, 256)
		var s strings.Builder
		for {
			n, e := p.OutputFile().Read(b)
			if n > 0 {
				s.Write(b[:n])
				if strings.Contains(s.String(), "ready") {
					out <- s.String()
					return
				}
			}
			if e != nil {
				out <- s.String()
				return
			}
		}
	}()
	select {
	case got := <-out:
		if !strings.Contains(got, "ready") {
			t.Fatalf("output=%q", got)
		}
	case <-ctx.Done():
		t.Fatal("startup output timeout")
	}
	code, err := p.Wait()
	if err != nil || code != 0 {
		t.Fatalf("Wait=(%d,%v), want (0,nil)", code, err)
	}
	if err := p.Cleanup(); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsConPTYInteractiveInputUnicodeResizeAndNumericExit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := shellCommandWithShell(ctx, "$line = [Console]::ReadLine(); [Console]::WriteLine('got:' + $line); exit 7", "", testShell(t))
	p := newConPTYManagedProcess(cmd)
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	defer p.Cleanup()
	if err := p.Resize(100, 35); err != nil {
		t.Fatalf("resize: %v", err)
	}
	input, err := p.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.WriteString(input, "héllo-世界\r\n"); err != nil {
		t.Fatal(err)
	}
	read := make(chan string, 1)
	go func() {
		b := make([]byte, 1024)
		var s strings.Builder
		for {
			n, e := p.OutputFile().Read(b)
			if n > 0 {
				s.Write(b[:n])
				if strings.Contains(s.String(), "got:héllo-世界") {
					read <- s.String()
					return
				}
			}
			if e != nil {
				read <- s.String()
				return
			}
		}
	}()
	select {
	case got := <-read:
		if !strings.Contains(got, "got:héllo-世界") {
			t.Fatalf("unicode output=%q", got)
		}
	case <-ctx.Done():
		t.Fatal("interactive input/output timeout")
	}
	code, waitErr := p.Wait()
	if code != 7 {
		t.Fatalf("numeric exit code=%d err=%v, want 7", code, waitErr)
	}
}

func TestWindowsConPTYCancelAndRepeatedCleanup(t *testing.T) {
	for i := 0; i < 5; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		p := newConPTYManagedProcess(shellCommandWithShell(ctx, "Start-Sleep -Seconds 30", "", testShell(t)))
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
		t.Fatalf("ordinary output=%q", out)
	}
}
