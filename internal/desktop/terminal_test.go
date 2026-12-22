package desktop

import (
	"github.com/wailsapp/wails/v3/pkg/application"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func personalTerminalTestShellAndCommand(t *testing.T) (string, string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		return "/bin/sh", "printf 'pty-%s\\n' ready\n"
	}
	shell, err := exec.LookPath("powershell.exe")
	if err != nil {
		shell = filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		if _, statErr := os.Stat(shell); statErr != nil {
			t.Fatalf("PowerShell not found: %v", err)
		}
	}
	return shell, "[Console]::WriteLine(('pty-'+'ready'))\r\n"
}

func TestPersonalTerminalPTYLifecycle(t *testing.T) {
	shell, command := personalTerminalTestShellAndCommand(t)
	t.Setenv("SHELL", shell)
	b := NewBackendWithAPI(nil)
	app := application.New(application.Options{Services: []application.Service{application.NewService(b)}})
	b.setApp(app)
	var mu sync.Mutex
	var output strings.Builder
	off := app.Event.On("desktop:terminal:data", func(e *application.CustomEvent) {
		if data, ok := e.Data.(map[string]string); ok {
			mu.Lock()
			output.WriteString(data["data"])
			mu.Unlock()
		}
	})
	defer off()
	id, err := b.StartPersonalTerminal(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer b.StopPersonalTerminal(id)
	// ConPTY can accept input before PowerShell has finished initializing.
	// Wait for its prompt so startup cannot consume the test command.
	if runtime.GOOS == "windows" {
		deadline := time.Now().Add(45 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			ready := strings.Contains(output.String(), "PS ") && strings.Contains(output.String(), "> ")
			mu.Unlock()
			if ready {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		mu.Lock()
		ready := strings.Contains(output.String(), "PS ") && strings.Contains(output.String(), "> ")
		got := output.String()
		mu.Unlock()
		if !ready {
			t.Fatalf("PowerShell prompt missing: %q", got)
		}
	}
	if err = b.WritePersonalTerminal(id, command); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		ok := strings.Contains(output.String(), "pty-ready")
		mu.Unlock()
		if ok {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	got := output.String()
	mu.Unlock()
	if !strings.Contains(got, "pty-ready") {
		t.Fatalf("terminal output missing: %q", got)
	}
	if err = b.ResizePersonalTerminal(id, 100, 40); err != nil {
		t.Fatal(err)
	}
	if err = b.StopPersonalTerminal(id); err != nil {
		t.Fatal(err)
	}
	if err = b.WritePersonalTerminal(id, "echo no"); err == nil {
		t.Fatal("write to stopped terminal succeeded")
	}
}
