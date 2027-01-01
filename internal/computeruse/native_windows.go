//go:build windows

package computeruse

import (
	"context"
	"errors"
	"fmt"
	"image"
	"unsafe"

	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

var user32 = windows.NewLazySystemDLL("user32.dll")
var procSetCursorPos = user32.NewProc("SetCursorPos")

const (
	winLeftDown   = 0x0002
	winLeftUp     = 0x0004
	winRightDown  = 0x0008
	winRightUp    = 0x0010
	winMiddleDown = 0x0020
	winMiddleUp   = 0x0040
	winWheel      = 0x0800
	winHWheel     = 0x1000
	winUnicode    = 0x0004
	winKeyUp      = 0x0002
)

func (n Native) Act(ctx context.Context, a Action) (result Result, err error) {
	ctx, done, err := n.lifecycle.operationContext(ctx)
	if err != nil {
		return Result{}, err
	}
	defer done()
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	release, err := acquireNative(ctx)
	if err != nil {
		return Result{}, err
	}
	defer release()
	before := foregroundFocus()
	defer func() {
		after := foregroundFocus()
		if err == nil {
			result.InputContext = &InputContext{Before: before, After: after, X: a.X, Y: a.Y}
		} else {
			err = fmt.Errorf("%w (foreground before pid=%d window=%d; after pid=%d window=%d)", err, before.PID, before.Window, after.PID, after.Window)
		}
	}()
	ds, err := n.Displays(ctx)
	if err != nil {
		return Result{}, err
	}
	var d *Display
	for i := range ds {
		if ds[i].ID == a.Display || (a.Display == "" && ds[i].Primary) {
			d = &ds[i]
			break
		}
	}
	if d == nil {
		return Result{}, errors.New("unknown display")
	}
	if a.Type != "type" && a.Type != "key" && a.Type != "scroll" && !image.Pt(a.X, a.Y).In(d.Bounds) {
		return Result{}, errors.New("coordinates outside display")
	}
	if a.Type == "drag" && !image.Pt(a.ToX, a.ToY).In(d.Bounds) {
		return Result{}, errors.New("drag destination outside display")
	}
	if a.Type == "click" && n.lifecycle != nil {
		n.lifecycle.inputTarget.Store(0)
		n.lifecycle.inputTargetPID.Store(0)
	}
	var clicked WindowFocus
	if a.Type == "click" || a.Type == "drag" || a.Type == "scroll" {
		clicked = windowAt(a.X, a.Y)
		if !allowedInputWindow(clicked) {
			return Result{}, fmt.Errorf("refusing pointer input to FeatherAgent or unknown window (pid=%d window=%d)", clicked.PID, clicked.Window)
		}
	}
	if a.Type == "key" || a.Type == "type" {
		if err := n.requireInputTarget(); err != nil {
			return Result{}, err
		}
	}
	move := func(x, y int) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		r, _, callErr := procSetCursorPos.Call(uintptr(int32(x)), uintptr(int32(y)))
		if r == 0 {
			return callErr
		}
		return nil
	}
	mouseRaw := func(flags uint32, data int32) error {
		input := win.MOUSE_INPUT{Type: win.INPUT_MOUSE, Mi: win.MOUSEINPUT{MouseData: uint32(data), DwFlags: flags}}
		if win.SendInput(1, unsafe.Pointer(&input), int32(unsafe.Sizeof(input))) != 1 {
			return errors.New("Windows SendInput rejected the mouse event")
		}
		return nil
	}
	mouse := func(flags uint32, data int32) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		return mouseRaw(flags, data)
	}
	keyRaw := func(vk, scan uint16, flags uint32) error {
		input := win.KEYBD_INPUT{Type: win.INPUT_KEYBOARD, Ki: win.KEYBDINPUT{WVk: vk, WScan: scan, DwFlags: flags}}
		if win.SendInput(1, unsafe.Pointer(&input), int32(unsafe.Sizeof(input))) != 1 {
			return errors.New("Windows SendInput rejected the keyboard event")
		}
		return nil
	}
	key := func(vk uint16, flags uint32) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		return keyRaw(vk, 0, flags)
	}
	switch a.Type {
	case "move":
		err = move(a.X, a.Y)
	case "click":
		if err = move(a.X, a.Y); err == nil {
			down, up, e := winButton(a.Button)
			if e != nil {
				return Result{}, e
			}
			n := a.Clicks
			if n == 0 {
				n = 1
			}
			for i := 0; i < n && err == nil; i++ {
				err = mouse(down, 0)
				if err == nil {
					err = mouseRaw(up, 0)
				}
			}
		}
		if err == nil && (a.Button == "" || a.Button == "left") {
			if !waitForInputTarget(clicked) {
				if n.lifecycle != nil {
					n.lifecycle.inputTarget.Store(0)
				}
				return Result{}, fmt.Errorf("clicked window did not acquire foreground (target pid=%d window=%d)", clicked.PID, clicked.Window)
			}
			if n.lifecycle != nil {
				n.lifecycle.inputTargetPID.Store(clicked.PID)
				n.lifecycle.inputTarget.Store(clicked.Window)
			}
		}
	case "drag":
		down, up, e := winButton(a.Button)
		if e != nil {
			return Result{}, e
		}
		err = move(a.X, a.Y)
		pressed := false
		if err == nil {
			err = mouse(down, 0)
			pressed = err == nil
		}
		if pressed {
			moveErr := move(a.ToX, a.ToY)
			releaseErr := mouseRaw(up, 0)
			if moveErr != nil {
				err = moveErr
			} else {
				err = releaseErr
			}
		}
	case "scroll":
		if err = move(a.X, a.Y); err == nil && a.DeltaY != 0 {
			// The public API uses positive Y for scrolling down. Windows' wheel
			// convention uses positive values for scrolling up.
			err = mouse(winWheel, int32(-a.DeltaY*120))
		}
		if err == nil && a.DeltaX != 0 {
			err = mouse(winHWheel, int32(-a.DeltaX*120))
		}
	case "key":
		keys := make([]uint16, 0, len(a.Keys))
		for _, name := range a.Keys {
			vk, ok := winKey(name)
			if !ok {
				return Result{}, fmt.Errorf("unsupported Windows key %q", name)
			}
			keys = append(keys, vk)
		}
		keyIDs := make([]uint32, len(keys))
		for i, vk := range keys {
			keyIDs[i] = uint32(vk)
		}
		err = runKeySequence(ctx, keyIDs,
			func(v uint32) error {
				if err := n.requireInputTarget(); err != nil {
					return err
				}
				return key(uint16(v), 0)
			},
			func(v uint32) error { return keyRaw(uint16(v), 0, winKeyUp) })
	case "type":
		err = sendUnicodeText(a.Text, ctx.Err, func(unit uint16) error {
			if err := n.requireInputTarget(); err != nil {
				return err
			}
			return sendUnicodePair(unit)
		}, func() error { return waitUnicodeKeyInterval(ctx) })
	default:
		return Result{}, fmt.Errorf("unsupported action %q", a.Type)
	}
	if err != nil {
		return Result{}, err
	}
	return Result{OK: true, Action: a.Type, Message: "desktop action completed"}, nil
}
func sendUnicodePair(unit uint16) error {
	pair := unicodeKeyPair(unit)
	if n := win.SendInput(2, unsafe.Pointer(&pair[0]), int32(unsafe.Sizeof(pair[0]))); n != 2 {
		if n == 1 {
			// Best effort release: do not leave an injected key down.
			_ = win.SendInput(1, unsafe.Pointer(&pair[1]), int32(unsafe.Sizeof(pair[1])))
		}
		return errors.New("Windows SendInput rejected the keyboard event")
	}
	return nil
}
func winButton(s string) (uint32, uint32, error) {
	switch s {
	case "", "left":
		return winLeftDown, winLeftUp, nil
	case "right":
		return winRightDown, winRightUp, nil
	case "middle":
		return winMiddleDown, winMiddleUp, nil
	}
	return 0, 0, errors.New("button must be left, right or middle")
}
func winKey(s string) (uint16, bool) {
	s = normalizeKeyName(s)
	if len(s) == 1 {
		c := s[0]
		if c >= 'a' && c <= 'z' {
			return uint16(c-'a') + 0x41, true
		}
		if c >= 'A' && c <= 'Z' {
			return uint16(c), true
		}
		if c >= '0' && c <= '9' {
			return uint16(c), true
		}
	}
	m := map[string]uint16{"enter": 0x0D, "return": 0x0D, "tab": 0x09, "space": 0x20, "escape": 0x1B, "esc": 0x1B, "backspace": 0x08, "delete": 0x2E, "insert": 0x2D, "shift": 0x10, "rightshift": 0xA1, "ctrl": 0x11, "rightctrl": 0xA3, "alt": 0x12, "rightalt": 0xA5, "super": 0x5B, "rightsuper": 0x5C, "capslock": 0x14, "left": 0x25, "up": 0x26, "right": 0x27, "down": 0x28, "home": 0x24, "end": 0x23, "pageup": 0x21, "pagedown": 0x22, "minus": 0xBD, "equal": 0xBB, "bracketleft": 0xDB, "bracketright": 0xDD, "semicolon": 0xBA, "apostrophe": 0xDE, "grave": 0xC0, "backslash": 0xDC, "comma": 0xBC, "period": 0xBE, "slash": 0xBF, "f1": 0x70, "f2": 0x71, "f3": 0x72, "f4": 0x73, "f5": 0x74, "f6": 0x75, "f7": 0x76, "f8": 0x77, "f9": 0x78, "f10": 0x79, "f11": 0x7A, "f12": 0x7B}
	v, ok := m[s]
	return v, ok
}
