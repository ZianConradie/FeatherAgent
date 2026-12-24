//go:build linux

package computeruse

import (
	"context"
	"errors"
	"fmt"
	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
	"github.com/jezek/xgb/xtest"
	"image"
	"os"
)

func (n Native) Act(ctx context.Context, a Action) (Result, error) {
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
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		if n.wayland != nil {
			return n.wayland.Act(ctx, a)
		}
		return Result{}, errors.New("Wayland input requires compositor RemoteDesktop portal support; operation was not attempted")
	}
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
	c, err := xgb.NewConn()
	if err != nil {
		return Result{}, fmt.Errorf("connect to X11: %w", err)
	}
	defer c.Close()
	if err = xtest.Init(c); err != nil {
		return Result{}, fmt.Errorf("XTEST extension unavailable: %w", err)
	}
	screen := xproto.Setup(c).DefaultScreen(c)
	root := screen.Root
	raw := func(typ, detail byte, x, y int) error {
		cookie := xtest.FakeInputChecked(c, typ, detail, 0, root, int16(x), int16(y), 0)
		return cookie.Check()
	}
	send := func(typ, detail byte, x, y int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return raw(typ, detail, x, y)
	}
	move := func(x, y int) error { return send(xproto.MotionNotify, 0, x, y) }
	switch a.Type {
	case "move":
		err = move(a.X, a.Y)
	case "click":
		button := buttonCode(a.Button)
		if button == 0 {
			return Result{}, errors.New("button must be left, right or middle")
		}
		clicks := a.Clicks
		if clicks == 0 {
			clicks = 1
		}
		err = move(a.X, a.Y)
		for i := 0; i < clicks && err == nil; i++ {
			err = send(xproto.ButtonPress, button, a.X, a.Y)
			if err == nil {
				err = raw(xproto.ButtonRelease, button, a.X, a.Y)
			}
		}
	case "scroll":
		err = move(a.X, a.Y)
		buttonY := byte(0)
		if a.DeltaY < 0 {
			buttonY = 4
		} else if a.DeltaY > 0 {
			buttonY = 5
		}
		buttonX := byte(0)
		if a.DeltaX < 0 {
			buttonX = 6
		} else if a.DeltaX > 0 {
			buttonX = 7
		}
		for _, entry := range []struct {
			b byte
			n int
		}{{buttonY, abs(a.DeltaY)}, {buttonX, abs(a.DeltaX)}} {
			if entry.b == 0 {
				continue
			}
			if entry.n > 20 {
				entry.n = 20
			}
			for i := 0; i < entry.n && err == nil; i++ {
				err = send(xproto.ButtonPress, entry.b, a.X, a.Y)
				if err == nil {
					err = raw(xproto.ButtonRelease, entry.b, a.X, a.Y)
				}
			}
		}
	case "drag":
		button := buttonCode(a.Button)
		if button == 0 {
			button = 1
		}
		err = move(a.X, a.Y)
		if err == nil {
			err = send(xproto.ButtonPress, button, a.X, a.Y)
		}
		if err == nil {
			err = move(a.ToX, a.ToY)
		}
		releaseErr := raw(xproto.ButtonRelease, button, a.ToX, a.ToY)
		if err == nil {
			err = releaseErr
		}
	case "key":
		codes := make([]byte, 0, len(a.Keys))
		for _, k := range a.Keys {
			code, ok := keyCode(k)
			if !ok {
				return Result{}, fmt.Errorf("unsupported X11 key %q", k)
			}
			codes = append(codes, code)
		}
		keyIDs := make([]uint32, len(codes))
		for i, code := range codes {
			keyIDs[i] = uint32(code)
		}
		err = runKeySequence(ctx, keyIDs,
			func(v uint32) error { return send(xproto.KeyPress, byte(v), 0, 0) },
			func(v uint32) error { return raw(xproto.KeyRelease, byte(v), 0, 0) })
	case "type":
		for _, r := range a.Text {
			code, shift, ok := asciiKey(r)
			if !ok {
				return Result{}, fmt.Errorf("unsupported X11 text character %q", r)
			}
			if shift {
				err = send(xproto.KeyPress, 50, 0, 0)
			}
			if err == nil {
				err = send(xproto.KeyPress, code, 0, 0)
			}
			releaseKeyErr := raw(xproto.KeyRelease, code, 0, 0)
			if err == nil {
				err = releaseKeyErr
			}
			if shift {
				releaseShiftErr := raw(xproto.KeyRelease, 50, 0, 0)
				if err == nil {
					err = releaseShiftErr
				}
			}
			if err != nil {
				break
			}
		}
	default:
		return Result{}, fmt.Errorf("unsupported action %q", a.Type)
	}
	if err != nil {
		return Result{}, err
	}
	return Result{OK: true, Action: a.Type, Message: "desktop action completed"}, nil
}
func buttonCode(s string) byte {
	switch s {
	case "", "left":
		return 1
	case "middle":
		return 2
	case "right":
		return 3
	}
	return 0
}
func keyCode(k string) (byte, bool) {
	k = normalizeKeyName(k)
	m := map[string]byte{"escape": 9, "esc": 9, "1": 10, "2": 11, "3": 12, "4": 13, "5": 14, "6": 15, "7": 16, "8": 17, "9": 18, "0": 19, "minus": 20, "equal": 21, "backspace": 22, "tab": 23, "q": 24, "w": 25, "e": 26, "r": 27, "t": 28, "y": 29, "u": 30, "i": 31, "o": 32, "p": 33, "bracketleft": 34, "bracketright": 35, "enter": 36, "return": 36, "ctrl": 37, "rightctrl": 105, "a": 38, "s": 39, "d": 40, "f": 41, "g": 42, "h": 43, "j": 44, "k": 45, "l": 46, "semicolon": 47, "apostrophe": 48, "grave": 49, "shift": 50, "rightshift": 62, "backslash": 51, "z": 52, "x": 53, "c": 54, "v": 55, "b": 56, "n": 57, "m": 58, "comma": 59, "period": 60, "slash": 61, "alt": 64, "rightalt": 108, "space": 65, "capslock": 66, "f1": 67, "f2": 68, "f3": 69, "f4": 70, "f5": 71, "f6": 72, "f7": 73, "f8": 74, "f9": 75, "f10": 76, "f11": 95, "f12": 96, "right": 114, "left": 113, "down": 116, "up": 111, "delete": 119, "insert": 118, "home": 110, "end": 115, "pageup": 112, "pagedown": 117, "super": 133, "rightsuper": 134}
	v, ok := m[k]
	return v, ok
}
func asciiKey(r rune) (byte, bool, bool) {
	shift := false
	if r >= 'A' && r <= 'Z' {
		shift = true
		r += 'a' - 'A'
	}
	if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
		c, ok := keyCode(string(r))
		return c, shift, ok
	}
	pairs := map[rune]struct {
		k     string
		shift bool
	}{' ': {"space", false}, '-': {"minus", false}, '_': {"minus", true}, '=': {"equal", false}, '+': {"equal", true}, '[': {"bracketleft", false}, '{': {"bracketleft", true}, ']': {"bracketright", false}, '}': {"bracketright", true}, ';': {"semicolon", false}, ':': {"semicolon", true}, '\'': {"apostrophe", false}, '"': {"apostrophe", true}, '`': {"grave", false}, '~': {"grave", true}, '\\': {"backslash", false}, '|': {"backslash", true}, ',': {"comma", false}, '<': {"comma", true}, '.': {"period", false}, '>': {"period", true}, '/': {"slash", false}, '?': {"slash", true}, '!': {"1", true}, '@': {"2", true}, '#': {"3", true}, '$': {"4", true}, '%': {"5", true}, '^': {"6", true}, '&': {"7", true}, '*': {"8", true}, '(': {"9", true}, ')': {"0", true}}
	v, ok := pairs[r]
	if !ok {
		return 0, false, false
	}
	c, ok := keyCode(v.k)
	return c, v.shift, ok
}
func abs(i int) int {
	if i < 0 {
		return -i
	}
	return i
}
