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

func startInteractiveConPTY(t *testing.T, command string) (*conptyManagedProcess, context.Context, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	p := newConPTYManagedProcess(shellCommandWithShell(ctx, command, "", testShell(t)))
	if err := p.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Cleanup(); cancel() })
	return p, ctx, cancel
}

func sendConPTYLine(t *testing.T, p *conptyManagedProcess, text string) {
	t.Helper()
	input, err := p.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(input, text+"\r"); err != nil {
		t.Fatalf("ConPTY input write: %v", err)
	}
}

func awaitConPTYOutput(t *testing.T, ctx context.Context, p *conptyManagedProcess, want string) {
	t.Helper()
	read := make(chan string, 1)
	go func() {
		b := make([]byte, 1024)
		var s strings.Builder
		for {
			n, e := p.OutputFile().Read(b)
			if n > 0 {
				s.Write(b[:n])
				if strings.Contains(s.String(), want) {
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
		if !strings.Contains(got, want) {
			t.Fatalf("output %q missing %q", got, want)
		}
	case <-ctx.Done():
		t.Fatalf("waiting for output %q: %v", want, ctx.Err())
	}
}

func TestWindowsConPTYBasicASCIIInputOutput(t *testing.T) {
	p, ctx, _ := startInteractiveConPTY(t, "$line = [Console]::ReadLine(); [Console]::WriteLine('got:' + $line); exit 0")
	sendConPTYLine(t, p, "hello")
	awaitConPTYOutput(t, ctx, p, "got:hello")
	code, err := p.Wait()
	if err != nil || code != 0 {
		t.Fatalf("Wait=(%d,%v)", code, err)
	}
}

func TestWindowsConPTYUnicodeInputOutput(t *testing.T) {
	p, ctx, _ := startInteractiveConPTY(t, "[Console]::InputEncoding = [Text.UTF8Encoding]::new($false); [Console]::OutputEncoding = [Text.UTF8Encoding]::new($false); $line = [Console]::ReadLine(); [Console]::WriteLine('got:' + $line); exit 0")
	sendConPTYLine(t, p, "héllo-世界")
	awaitConPTYOutput(t, ctx, p, "got:héllo-世界")
	code, err := p.Wait()
	if err != nil || code != 0 {
		t.Fatalf("Wait=(%d,%v)", code, err)
	}
}

func TestWindowsConPTYResize(t *testing.T) {
	p, _, _ := startInteractiveConPTY(t, "[Console]::Write('ready'); Start-Sleep -Milliseconds 250; exit 0")
	if err := p.Resize(100, 35); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	if _, err := p.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsConPTYNonzeroExitStatus(t *testing.T) {
	p, _, _ := startInteractiveConPTY(t, "exit 7")
	code, err := p.Wait()
	if code != 7 {
		t.Fatalf("exit code=%d err=%v, want 7", code, err)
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
