//go:build windows

package desktop

import (
	"github.com/wailsapp/wails/v3/pkg/application"
	"os"
	"testing"
	"unsafe"
)

func TestWindowsNativeIndicatorLifecycle(t *testing.T) {
	if os.Getenv("FEATHER_INTERACTIVE_TEST") != "1" {
		t.Skip("requires interactive desktop")
	}
	for n := 0; n < 3; n++ {
		overlay, ok := newNativeIndicatorOverlay(application.Rect{X: 40, Y: 40, Width: 80, Height: 80})
		if !ok {
			t.Fatal("could not create native layered indicator")
		}
		o := overlay.(*windowsIndicatorOverlay)
		overlay.show()
		visible, _, _ := overlayUser.NewProc("IsWindowVisible").Call(o.tint)
		if visible == 0 {
			t.Error("tint is not visible")
		}
		var color uint32
		var alpha byte
		var flags uint32
		result, _, _ := overlayUser.NewProc("GetLayeredWindowAttributes").Call(o.tint, uintptr(unsafe.Pointer(&color)), uintptr(unsafe.Pointer(&alpha)), uintptr(unsafe.Pointer(&flags)))
		if result == 0 || alpha != 14 || flags&2 == 0 {
			t.Errorf("invalid tint alpha: %d flags: %d", alpha, flags)
		}
		overlay.update(60, 60, true, true)
		visible, _, _ = overlayUser.NewProc("IsWindowVisible").Call(o.cursor)
		if visible == 0 {
			t.Error("cursor is not visible")
		}
		overlay.hide()
		visible, _, _ = overlayUser.NewProc("IsWindowVisible").Call(o.tint)
		if visible != 0 {
			t.Error("tint remained visible")
		}
		tint, cursor := o.tint, o.cursor
		overlay.close()
		for _, hwnd := range []uintptr{tint, cursor} {
			exists, _, _ := overlayUser.NewProc("IsWindow").Call(hwnd)
			if exists != 0 {
				t.Error("indicator window leaked")
			}
		}
	}
}
