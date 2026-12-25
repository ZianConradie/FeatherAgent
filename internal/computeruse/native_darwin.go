//go:build darwin && cgo

package computeruse

/*
#cgo LDFLAGS: -framework CoreGraphics -framework ApplicationServices
#include <ApplicationServices/ApplicationServices.h>
static int featherAccessibilityTrusted(void) { return AXIsProcessTrusted() ? 1 : 0; }
static int featherMove(double x,double y) { CGEventRef e=CGEventCreateMouseEvent(NULL,kCGEventMouseMoved,CGPointMake(x,y),kCGMouseButtonLeft); if(!e)return 0; CGEventPost(kCGHIDEventTap,e); CFRelease(e); return 1; }
static int featherMouse(unsigned int type,double x,double y,unsigned int button) { CGEventRef e=CGEventCreateMouseEvent(NULL,(CGEventType)type,CGPointMake(x,y),(CGMouseButton)button); if(!e)return 0; CGEventPost(kCGHIDEventTap,e); CFRelease(e); return 1; }
static int featherClick(unsigned int downType,unsigned int upType,double x,double y,unsigned int button) { CGPoint point=CGPointMake(x,y); CGEventRef down=CGEventCreateMouseEvent(NULL,(CGEventType)downType,point,(CGMouseButton)button); if(!down)return 0; CGEventRef up=CGEventCreateMouseEvent(NULL,(CGEventType)upType,point,(CGMouseButton)button); if(!up){CFRelease(down);return 0;} CGEventPost(kCGHIDEventTap,down); CGEventPost(kCGHIDEventTap,up); CFRelease(down); CFRelease(up); return 1; }
static int featherScroll(int dx,int dy) { CGEventRef e=CGEventCreateScrollWheelEvent(NULL,kCGScrollEventUnitLine,2,-dy,-dx); if(!e)return 0; CGEventPost(kCGHIDEventTap,e); CFRelease(e); return 1; }
static int featherKey(unsigned short key,int down) { CGEventRef e=CGEventCreateKeyboardEvent(NULL,(CGKeyCode)key,down); if(!e)return 0; CGEventPost(kCGHIDEventTap,e); CFRelease(e); return 1; }
static int featherUnicode(unsigned short *text,unsigned int len) { CGEventRef down=CGEventCreateKeyboardEvent(NULL,0,true); if(!down)return 0; CGEventRef up=CGEventCreateKeyboardEvent(NULL,0,false); if(!up){CFRelease(down);return 0;} CGEventKeyboardSetUnicodeString(down,len,text); CGEventKeyboardSetUnicodeString(up,len,text); CGEventPost(kCGHIDEventTap,down); CGEventPost(kCGHIDEventTap,up); CFRelease(down); CFRelease(up); return 1; }
*/
import "C"
import (
	"context"
	"errors"
	"fmt"
	"image"
	"unicode/utf16"
	"unsafe"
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
	if C.featherAccessibilityTrusted() == 0 {
		return Result{}, errors.New("macOS Accessibility permission is required for desktop input; grant it in System Settings > Privacy & Security > Accessibility")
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
	postMove := func(x, y int) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if C.featherMove(C.double(x), C.double(y)) == 0 {
			return errors.New("CoreGraphics could not create a mouse event")
		}
		return nil
	}
	switch a.Type {
	case "move":
		err = postMove(a.X, a.Y)
	case "click":
		if err = postMove(a.X, a.Y); err == nil {
			button, down, up, e := macButton(a.Button)
			if e != nil {
				return Result{}, e
			}
			count := a.Clicks
			if count == 0 {
				count = 1
			}
			for i := 0; i < count && err == nil; i++ {
				if e = ctx.Err(); e != nil {
					err = e
					break
				}
				if C.featherClick(C.uint(down), C.uint(up), C.double(a.X), C.double(a.Y), C.uint(button)) == 0 {
					err = errors.New("CoreGraphics could not create a complete mouse click")
				}
			}
		}
	case "drag":
		button, down, up, e := macButton(a.Button)
		if e != nil {
			return Result{}, e
		}
		err = postMove(a.X, a.Y)
		if err == nil {
			if C.featherMouse(C.uint(down), C.double(a.X), C.double(a.Y), C.uint(button)) == 0 {
				err = errors.New("CoreGraphics could not create a mouse-down event")
			} else {
				moveErr := postMove(a.ToX, a.ToY)
				upErr := error(nil)
				if C.featherMouse(C.uint(up), C.double(a.ToX), C.double(a.ToY), C.uint(button)) == 0 {
					upErr = errors.New("CoreGraphics could not create a mouse-up event")
				}
				if moveErr != nil {
					err = moveErr
				} else {
					err = upErr
				}
			}
		}
	case "scroll":
		if err = postMove(a.X, a.Y); err == nil {
			if C.featherScroll(C.int(a.DeltaX), C.int(a.DeltaY)) == 0 {
				err = errors.New("CoreGraphics could not create a scroll event")
			}
		}
	case "key":
		codes := make([]uint16, 0, len(a.Keys))
		for _, k := range a.Keys {
			v, ok := macKey(k)
			if !ok {
				return Result{}, fmt.Errorf("unsupported macOS key %q", k)
			}
			codes = append(codes, v)
		}
		keyIDs := make([]uint32, len(codes))
		for i, code := range codes {
			keyIDs[i] = uint32(code)
		}
		err = runKeySequence(ctx, keyIDs,
			func(v uint32) error {
				if C.featherKey(C.ushort(v), 1) == 0 {
					return errors.New("CoreGraphics could not create a key-down event")
				}
				return nil
			},
			func(v uint32) error {
				if C.featherKey(C.ushort(v), 0) == 0 {
					return errors.New("CoreGraphics could not create a key-up event")
				}
				return nil
			})
	case "type":
		units := utf16.Encode([]rune(a.Text))
		for i := 0; i < len(units); {
			if err = ctx.Err(); err != nil {
				break
			}
			end := i + 64
			if end > len(units) {
				end = len(units)
			}
			if C.featherUnicode((*C.ushort)(unsafe.Pointer(&units[i])), C.uint(end-i)) == 0 {
				err = errors.New("CoreGraphics could not create a Unicode keyboard event")
				break
			}
			i = end
		}
	default:
		return Result{}, fmt.Errorf("unsupported action %q", a.Type)
	}
	if err != nil {
		return Result{}, err
	}
	return Result{OK: true, Action: a.Type, Message: "desktop action completed"}, nil
}
func macButton(s string) (uint8, uint32, uint32, error) {
	switch s {
	case "", "left":
		return 0, 1, 2, nil
	case "right":
		return 1, 3, 4, nil
	case "middle":
		return 2, 25, 26, nil
	}
	return 0, 0, 0, errors.New("button must be left, right or middle")
}
func macKey(s string) (uint16, bool) {
	s = normalizeKeyName(s)
	if len(s) == 1 {
		c := s[0]
		if c >= 'A' && c <= 'Z' {
			c += 32
		}
		if v, ok := map[byte]uint16{'a': 0, 's': 1, 'd': 2, 'f': 3, 'h': 4, 'g': 5, 'z': 6, 'x': 7, 'c': 8, 'v': 9, 'b': 11, 'q': 12, 'w': 13, 'e': 14, 'r': 15, 'y': 16, 't': 17, '1': 18, '2': 19, '3': 20, '4': 21, '6': 22, '5': 23, '=': 24, '9': 25, '7': 26, '-': 27, '8': 28, '0': 29, ']': 30, 'o': 31, 'u': 32, '[': 33, 'i': 34, 'p': 35, 'l': 37, 'j': 38, '\'': 39, 'k': 40, ';': 41, '\\': 42, ',': 43, '/': 44, 'n': 45, 'm': 46, '.': 47, '`': 50, ' ': 49}[c]; ok {
			return v, true
		}
	}
	m := map[string]uint16{"enter": 36, "return": 36, "tab": 48, "space": 49, "backspace": 51, "escape": 53, "esc": 53, "meta": 55, "super": 55, "rightsuper": 54, "shift": 56, "rightshift": 60, "capslock": 57, "alt": 58, "rightalt": 61, "ctrl": 59, "rightctrl": 62, "right": 124, "left": 123, "down": 125, "up": 126, "delete": 117, "home": 115, "end": 119, "pageup": 116, "pagedown": 121, "minus": 27, "equal": 24, "bracketleft": 33, "bracketright": 30, "semicolon": 41, "apostrophe": 39, "grave": 50, "backslash": 42, "comma": 43, "period": 47, "slash": 44, "f1": 122, "f2": 120, "f3": 99, "f4": 118, "f5": 96, "f6": 97, "f7": 98, "f8": 100, "f9": 101, "f10": 109, "f11": 103, "f12": 111}
	v, ok := m[s]
	return v, ok
}
