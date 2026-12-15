package desktop

import (
	"github.com/wailsapp/wails/v3/pkg/application"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPersonalTerminalPTYLifecycle(t *testing.T) {
	old := os.Getenv("SHELL")
	_ = os.Setenv("SHELL", "/bin/sh")
	defer os.Setenv("SHELL", old)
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
	if err = b.WritePersonalTerminal(id, "printf 'pty-ready\\n'\n"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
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
