//go:build windows

package computeruse

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

func windowFocus(hwnd win.HWND) WindowFocus {
	if hwnd == 0 {
		return WindowFocus{}
	}
	root := win.GetAncestor(hwnd, 2) // GA_ROOT
	if root == 0 {
		root = hwnd
	}
	var pid uint32
	win.GetWindowThreadProcessId(root, &pid)
	f := WindowFocus{Window: uintptr(root), PID: pid}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return f
	}
	defer windows.CloseHandle(handle)
	buf := make([]uint16, 32768)
	size := uint32(len(buf))
	if windows.QueryFullProcessImageName(handle, 0, &buf[0], &size) == nil {
		f.Process = filepath.Base(windows.UTF16ToString(buf[:size]))
	}
	return f
}

func foregroundFocus() WindowFocus { return windowFocus(win.GetForegroundWindow()) }

func allowedInputWindow(f WindowFocus) bool {
	if f.Window == 0 || f.PID == 0 || f.Process == "" || f.PID == uint32(os.Getpid()) {
		return false
	}
	exe, _ := os.Executable()
	return !strings.EqualFold(f.Process, filepath.Base(exe)) && !strings.EqualFold(f.Process, "featheragent.exe")
}

func windowAt(x, y int) WindowFocus {
	// WindowFromPoint takes a POINT by value. On 64-bit Windows both
	// signed 32-bit coordinates occupy one argument register.
	proc := user32.NewProc("WindowFromPoint")
	var hwnd uintptr
	if runtime.GOARCH == "386" {
		hwnd, _, _ = proc.Call(uintptr(uint32(x)), uintptr(uint32(y)))
	} else {
		packed := uint64(uint32(x)) | uint64(uint32(y))<<32
		hwnd, _, _ = proc.Call(uintptr(packed))
	}
	return windowFocus(win.HWND(hwnd))
}

func (n Native) requireInputTarget() error {
	f := foregroundFocus()
	var target uintptr
	var pid uint32
	if n.lifecycle != nil {
		target = n.lifecycle.inputTarget.Load()
		pid = n.lifecycle.inputTargetPID.Load()
	}
	return validateInputFocus(f, target, pid)
}

func validateInputFocus(f WindowFocus, target uintptr, pid uint32) error {
	if !allowedInputWindow(f) {
		return fmt.Errorf("refusing keyboard input to FeatherAgent or unknown foreground window (pid=%d window=%d)", f.PID, f.Window)
	}
	if target == 0 || target != f.Window || pid != f.PID {
		return fmt.Errorf("foreground changed or no target was clicked (pid=%d window=%d); take a screenshot and click the intended window first", f.PID, f.Window)
	}
	return nil
}

func waitForInputTarget(target WindowFocus) bool {
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		f := foregroundFocus()
		if f.Window == target.Window && f.PID == target.PID {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}
