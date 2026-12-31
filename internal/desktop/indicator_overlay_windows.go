//go:build windows

package desktop

import (
	"runtime"
	"sync"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
	"golang.org/x/sys/windows"
)

var overlayUser = windows.NewLazySystemDLL("user32.dll")
var overlayGDI = windows.NewLazySystemDLL("gdi32.dll")
var overlayKernel = windows.NewLazySystemDLL("kernel32.dll")
var overlayCursors sync.Map
var overlayClassOnce sync.Once
var overlayClassOK bool
var overlayClassName, _ = windows.UTF16PtrFromString("FeatherAgentNativeIndicator")
var overlayProc = windows.NewCallback(func(hwnd, msg, wp, lp uintptr) uintptr {
	if msg == 0x000F { // WM_PAINT
		if _, ok := overlayCursors.Load(hwnd); ok {
			var ps struct {
				DC                 uintptr
				Erase              int32
				Rect               [4]int32
				Restore, IncUpdate int32
				Reserved           [32]byte
			}
			overlayUser.NewProc("BeginPaint").Call(hwnd, uintptr(unsafe.Pointer(&ps)))
			size := int32(20)
			if v, ok := overlayCursors.Load(hwnd); ok && v == true {
				size = 36
			}
			brush, _, _ := overlayGDI.NewProc("GetStockObject").Call(18) // DC_BRUSH
			pen, _, _ := overlayGDI.NewProc("GetStockObject").Call(8)    // NULL_PEN
			overlayGDI.NewProc("SelectObject").Call(ps.DC, brush)
			overlayGDI.NewProc("SelectObject").Call(ps.DC, pen)
			overlayGDI.NewProc("SetDCBrushColor").Call(ps.DC, 0x00ffffff)
			overlayGDI.NewProc("Ellipse").Call(ps.DC, 0, 0, uintptr(size), uintptr(size))
			overlayGDI.NewProc("SetDCBrushColor").Call(ps.DC, 0x00ff8325)
			overlayGDI.NewProc("Ellipse").Call(ps.DC, 3, 3, uintptr(size-3), uintptr(size-3))
			overlayUser.NewProc("EndPaint").Call(hwnd, uintptr(unsafe.Pointer(&ps)))
			return 0
		}
	}
	r, _, _ := overlayUser.NewProc("DefWindowProcW").Call(hwnd, msg, wp, lp)
	return r
})

type windowsIndicatorOverlay struct {
	tint, cursor, thread uintptr
	done                 chan struct{}
	bounds               application.Rect
	once                 sync.Once
	visible              bool
	cursorVisible        bool
}

func newNativeIndicatorOverlay(bounds application.Rect) (indicatorOverlay, bool) {
	overlayClassOnce.Do(func() {
		brush, _, _ := overlayGDI.NewProc("CreateSolidBrush").Call(0x00ff6f23)
		class := struct {
			Size, Style                        uint32
			Proc                               uintptr
			ClassExtra, WindowExtra            int32
			Instance, Icon, Cursor, Background uintptr
			Menu, Name                         uintptr
			SmallIcon                          uintptr
		}{Proc: overlayProc, Background: brush, Name: uintptr(unsafe.Pointer(overlayClassName))}
		class.Size = uint32(unsafe.Sizeof(class))
		r, _, _ := overlayUser.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&class)))
		overlayClassOK = r != 0
	})
	if !overlayClassOK {
		return nil, false
	}
	o := &windowsIndicatorOverlay{bounds: bounds, done: make(chan struct{})}
	ready := make(chan bool)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(o.done)
		o.thread, _, _ = overlayKernel.NewProc("GetCurrentThreadId").Call()
		create := overlayUser.NewProc("CreateWindowExW")
		// Layered, transparent to mouse input, tool window, non-activating, topmost.
		const ex = 0x00080000 | 0x00000020 | 0x00000080 | 0x08000000 | 0x00000008
		const popup = 0x80000000
		o.tint, _, _ = create.Call(ex, uintptr(unsafe.Pointer(overlayClassName)), 0, popup, uintptr(bounds.X), uintptr(bounds.Y), uintptr(bounds.Width), uintptr(bounds.Height), 0, 0, 0, 0)
		if o.tint != 0 {
			r, _, _ := overlayUser.NewProc("SetLayeredWindowAttributes").Call(o.tint, 0, 14, 2)
			if r == 0 {
				overlayUser.NewProc("DestroyWindow").Call(o.tint)
				o.tint = 0
			}
		}
		if o.tint != 0 {
			o.cursor, _, _ = create.Call(ex, uintptr(unsafe.Pointer(overlayClassName)), 0, popup, 0, 0, 20, 20, 0, 0, 0, 0)
		}
		if o.cursor != 0 {
			overlayCursors.Store(o.cursor, false)
			// Exclude from capture where supported. Screenshot capture also hides the overlay.
			overlayUser.NewProc("SetWindowDisplayAffinity").Call(o.cursor, 0x11)
			overlayUser.NewProc("SetWindowDisplayAffinity").Call(o.tint, 0x11)
			overlayUser.NewProc("SetLayeredWindowAttributes").Call(o.cursor, 0, 255, 2)
		}
		ready <- o.tint != 0 && o.cursor != 0
		if o.tint != 0 && o.cursor != 0 {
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
		}
		if o.cursor != 0 {
			overlayUser.NewProc("DestroyWindow").Call(o.cursor)
			overlayCursors.Delete(o.cursor)
		}
		if o.tint != 0 {
			overlayUser.NewProc("DestroyWindow").Call(o.tint)
		}
	}()
	if !<-ready {
		<-o.done
		return nil, false
	}
	return o, true
}

func (o *windowsIndicatorOverlay) show() {
	o.visible = true
	overlayUser.NewProc("ShowWindow").Call(o.tint, 4) // SW_SHOWNOACTIVATE
	if o.cursorVisible {
		overlayUser.NewProc("ShowWindow").Call(o.cursor, 4)
	}
}
func (o *windowsIndicatorOverlay) hide() {
	o.visible = false
	overlayUser.NewProc("ShowWindow").Call(o.cursor, 0)
	overlayUser.NewProc("ShowWindow").Call(o.tint, 0)
}
func (o *windowsIndicatorOverlay) update(x, y int, visible, click bool) {
	o.cursorVisible = visible
	if !visible {
		overlayUser.NewProc("ShowWindow").Call(o.cursor, 0)
		return
	}
	overlayCursors.Store(o.cursor, click)
	size := 20
	if click {
		size = 36
	}
	region, _, _ := overlayGDI.NewProc("CreateEllipticRgn").Call(0, 0, uintptr(size), uintptr(size))
	if region != 0 {
		r, _, _ := overlayUser.NewProc("SetWindowRgn").Call(o.cursor, region, 1)
		if r == 0 {
			overlayGDI.NewProc("DeleteObject").Call(region)
		}
	}
	// HWND_TOPMOST, SWP_NOACTIVATE; region ownership transfers to the window.
	overlayUser.NewProc("SetWindowPos").Call(o.cursor, ^uintptr(0), uintptr(x-3), uintptr(y-3), uintptr(size), uintptr(size), 0x0010)
	overlayUser.NewProc("InvalidateRect").Call(o.cursor, 0, 1)
	if o.visible {
		overlayUser.NewProc("ShowWindow").Call(o.cursor, 4)
	}
}
func (o *windowsIndicatorOverlay) close() {
	o.once.Do(func() {
		overlayUser.NewProc("PostThreadMessageW").Call(o.thread, 0x0012, 0, 0) // WM_QUIT
		<-o.done
	})
}
