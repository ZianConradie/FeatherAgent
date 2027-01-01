//go:build windows

package computeruse

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/lxn/win"
)

// This test takes foreground control of a disposable window. It is deliberately
// opt-in and refuses to inject into any other foreground window.
func TestWindowsInteractiveProductionInput(t *testing.T) {
	if os.Getenv("FEATHER_INTERACTIVE_TEST") != "1" {
		t.Skip("requires explicit interactive desktop authorization")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "fixture.ps1")
	fixture := `param([string]$Dir)
Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName System.Drawing
[System.Windows.Forms.Application]::EnableVisualStyles()
$f = New-Object System.Windows.Forms.Form
$f.Text = 'FeatherAgent disposable input qualification'
$f.StartPosition = 'CenterScreen'
$f.TopMost = $true
$f.ClientSize = New-Object System.Drawing.Size(580,280)
$b = New-Object System.Windows.Forms.TextBox
$b.Multiline = $true
$b.Dock = 'Fill'
$f.Controls.Add($b)
$f.Add_Shown({
 $b.Focus()
 $p = $b.PointToScreen((New-Object System.Drawing.Point(30,30)))
 $data = @{ x=$p.X; y=$p.Y; hwnd=$f.Handle.ToInt64() } | ConvertTo-Json -Compress
 [IO.File]::WriteAllText((Join-Path $Dir 'window.json'), $data)
})
$timer = New-Object System.Windows.Forms.Timer
$timer.Interval = 100
$timer.Add_Tick({ [IO.File]::WriteAllText((Join-Path $Dir 'text.txt'), $b.Text) })
$timer.Start()
[System.Windows.Forms.Application]::Run($f)
$timer.Dispose()
$f.Dispose()
`
	if err := os.WriteFile(script, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("powershell.exe", "-NoProfile", "-STA", "-File", script, dir)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	var window struct {
		X, Y int
		Hwnd uintptr
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(filepath.Join(dir, "window.json"))
		if err == nil && json.Unmarshal(data, &window) == nil && window.Hwnd != 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if window.Hwnd == 0 {
		t.Fatal("fixture did not open")
	}
	hwnd := win.HWND(window.Hwnd)
	win.SetForegroundWindow(hwnd)
	foreground := func() {
		t.Helper()
		if win.GetForegroundWindow() != hwnd {
			t.Fatal("fixture is not foreground; refusing input")
		}
	}
	backend := NewNative()
	defer backend.Close()
	act := func(a Action) {
		t.Helper()
		foreground()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if _, err := backend.Act(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want string) {
		t.Helper()
		until := time.Now().Add(3 * time.Second)
		var got string
		for time.Now().Before(until) {
			data, err := os.ReadFile(filepath.Join(dir, "text.txt"))
			if err == nil {
				got = string(data)
				if got == want {
					return
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("fixture content = %q, want %q", got, want)
	}
	act(Action{Type: "click", X: window.X, Y: window.Y})
	act(Action{Type: "type", Text: "FeatherAgent Windows Test 123"})
	check("FeatherAgent Windows Test 123")
	act(Action{Type: "key", Keys: []string{"ctrl", "a"}})
	act(Action{Type: "type", Text: "FeatherAgent Computer Use works!"})
	check("FeatherAgent Computer Use works!")
	act(Action{Type: "key", Keys: []string{"ctrl", "a"}})
	act(Action{Type: "type", Text: "Aa Zz 09 !@#$%^&*() café 😀"})
	check("Aa Zz 09 !@#$%^&*() café 😀")
	act(Action{Type: "key", Keys: []string{"enter"}})
	act(Action{Type: "type", Text: "second line"})
	check("Aa Zz 09 !@#$%^&*() café 😀\r\nsecond line")
	act(Action{Type: "key", Keys: []string{"ctrl", "a"}})
	act(Action{Type: "type", Text: "first line\r\nsecond line"})
	check("first line\r\nsecond line")
	foreground()
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Millisecond)
	_, err := backend.Act(ctx, Action{Type: "type", Text: "cancellation should stop this long text"})
	cancel()
	if err == nil {
		t.Fatal("expected cancellation")
	}
}
