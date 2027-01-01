//go:build windows

package desktop

import (
	"runtime"
	"sync"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
	"golang.org/x/sys/windows"
)

var stopCallbacks sync.Map
var stopClassOnce sync.Once
var stopClassOK bool
var stopClassName, _ = windows.UTF16PtrFromString("FeatherAgentNativeStop")
var stopLabel, _ = windows.UTF16PtrFromString("Stop Computer Use")
var stopProc = windows.NewCallback(func(hwnd, msg, wp, lp uintptr) uintptr {
	switch msg {
	case 0x0021: // WM_MOUSEACTIVATE
		return 3 // MA_NOACTIVATE
	case 0x0111: // WM_COMMAND, button clicked
		if wp>>16 == 0 {
			if fn, ok := stopCallbacks.Load(hwnd); ok {
				go fn.(func())()
			}
		}
		return 0
	}
	r, _, _ := overlayUser.NewProc("DefWindowProcW").Call(hwnd, msg, wp, lp)
	return r
})

type nativeIndicatorStop struct {
	hwnd, thread uintptr
	done         chan struct{}
	once         sync.Once
}

func newNativeIndicatorStop(bounds application.Rect, stop func()) (indicatorOverlay, bool) {
	stopClassOnce.Do(func() {
		class := struct {
			Size, Style                        uint32
			Proc                               uintptr
			ClassExtra, WindowExtra            int32
			Instance, Icon, Cursor, Background uintptr
			Menu, Name                         uintptr
			SmallIcon                          uintptr
		}{Proc: stopProc, Name: uintptr(unsafe.Pointer(stopClassName))}
		class.Size = uint32(unsafe.Sizeof(class))
		r, _, _ := overlayUser.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&class)))
		stopClassOK = r != 0
	})
	if !stopClassOK {
		return nil, false
	}
	o := &nativeIndicatorStop{done: make(chan struct{})}
	ready := make(chan bool)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(o.done)
		o.thread, _, _ = overlayKernel.NewProc("GetCurrentThreadId").Call()
		create := overlayUser.NewProc("CreateWindowExW")
		// Tool window, topmost, no activation.
		o.hwnd, _, _ = create.Call(0x80|0x08|0x08000000, uintptr(unsafe.Pointer(stopClassName)), uintptr(unsafe.Pointer(stopLabel)), 0x80000000, uintptr(bounds.X+max(0, bounds.Width-290)), uintptr(bounds.Y+12), 270, 48, 0, 0, 0, 0)
		if o.hwnd != 0 {
			stopCallbacks.Store(o.hwnd, stop)
			buttonClass, _ := windows.UTF16PtrFromString("BUTTON")
			button, _, _ := create.Call(0, uintptr(unsafe.Pointer(buttonClass)), uintptr(unsafe.Pointer(stopLabel)), 0x40000000|0x10000000|0x00010000, 0, 0, 270, 48, o.hwnd, 1, 0, 0)
			if button == 0 {
				overlayUser.NewProc("DestroyWindow").Call(o.hwnd)
				stopCallbacks.Delete(o.hwnd)
				o.hwnd = 0
			}
		}
		ready <- o.hwnd != 0
		if o.hwnd != 0 {
			var msg struct {
				Hwnd           uintptr
				Message        uint32
				WParam, LParam uintptr
				Time           uint32
				Point          [2]int32
				Private        uint32
			}
			for {
				r, _, _ := overlayUser.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
				if int32(r) <= 0 {
					break
				}
				overlayUser.NewProc("TranslateMessage").Call(uintptr(unsafe.Pointer(&msg)))
				overlayUser.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&msg)))
			}
			overlayUser.NewProc("DestroyWindow").Call(o.hwnd)
			stopCallbacks.Delete(o.hwnd)
		}
	}()
	if !<-ready {
		<-o.done
		return nil, false
	}
	return o, true
}
func (o *nativeIndicatorStop) show()                       { overlayUser.NewProc("ShowWindow").Call(o.hwnd, 4) }
func (o *nativeIndicatorStop) hide()                       { overlayUser.NewProc("ShowWindow").Call(o.hwnd, 0) }
func (o *nativeIndicatorStop) update(int, int, bool, bool) {}
func (o *nativeIndicatorStop) close() {
	o.once.Do(func() { overlayUser.NewProc("PostThreadMessageW").Call(o.thread, 0x12, 0, 0); <-o.done })
}
