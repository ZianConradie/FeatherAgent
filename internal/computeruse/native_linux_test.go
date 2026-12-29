//go:build linux

package computeruse

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
)

func TestNativeX11AgainstIsolatedXvfb(t *testing.T) {
	xvfb, err := exec.LookPath("Xvfb")
	if err != nil {
		t.Skip("Xvfb is not installed; native X11 fixture test skipped")
	}
	cmd := exec.Command(xvfb, "-displayfd", "1", "-screen", "0", "800x600x24", "-nolisten", "tcp", "-noreset")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	displayLine := make(chan string, 1)
	go func() { line, _ := bufio.NewReader(stdout).ReadString('\n'); displayLine <- line }()
	var line string
	select {
	case line = <-displayLine:
	case <-time.After(15 * time.Second):
		t.Fatal("Xvfb did not allocate a display")
	}
	displayNumber, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatalf("Xvfb display number: %q: %v", line, err)
	}
	oldDisplay, hadDisplay := os.LookupEnv("DISPLAY")
	oldSession, hadSession := os.LookupEnv("XDG_SESSION_TYPE")
	oldWayland, hadWayland := os.LookupEnv("WAYLAND_DISPLAY")
	_ = os.Setenv("DISPLAY", fmt.Sprintf(":%d", displayNumber))
	_ = os.Setenv("XDG_SESSION_TYPE", "x11")
	_ = os.Unsetenv("WAYLAND_DISPLAY")
	defer func() {
		if hadDisplay {
			_ = os.Setenv("DISPLAY", oldDisplay)
		} else {
			_ = os.Unsetenv("DISPLAY")
		}
		if hadSession {
			_ = os.Setenv("XDG_SESSION_TYPE", oldSession)
		} else {
			_ = os.Unsetenv("XDG_SESSION_TYPE")
		}
		if hadWayland {
			_ = os.Setenv("WAYLAND_DISPLAY", oldWayland)
		} else {
			_ = os.Unsetenv("WAYLAND_DISPLAY")
		}
	}()
	native := Native{}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	caps, err := native.Capabilities(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !caps.Supported || !caps.Screenshot || !caps.Mouse || !caps.Keyboard {
		t.Fatalf("Xvfb capabilities=%+v", caps)
	}
	conn, err := xgb.NewConn()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	screen := xproto.Setup(conn).DefaultScreen(conn)
	window, err := xproto.NewWindowId(conn)
	if err != nil {
		t.Fatal(err)
	}
	if err = xproto.CreateWindowChecked(conn, screen.RootDepth, window, screen.Root, 20, 20, 80, 80, 0, xproto.WindowClassInputOutput, screen.RootVisual,
		xproto.CwBackPixel|xproto.CwEventMask, []uint32{0x0000ff00, xproto.EventMaskButtonPress | xproto.EventMaskKeyPress | xproto.EventMaskKeyRelease}).Check(); err != nil {
		t.Fatal(err)
	}
	defer xproto.DestroyWindow(conn, window)
	if err = xproto.MapWindowChecked(conn, window).Check(); err != nil {
		t.Fatal(err)
	}
	if err = xproto.SetInputFocusChecked(conn, xproto.InputFocusPointerRoot, window, xproto.TimeCurrentTime).Check(); err != nil {
		t.Fatal(err)
	}
	shot, err := native.Screenshot(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(shot.Screenshot) == 0 || shot.Width != 800 || shot.Height != 600 {
		t.Fatalf("Xvfb screenshot metadata width=%d height=%d image=%dx%d display=%v bytes=%d", shot.Width, shot.Height, shot.ScreenshotWidth, shot.ScreenshotHeight, shot.DisplayBounds, len(shot.Screenshot))
	}
	if shot.DisplayBounds != image.Rect(0, 0, 800, 600) || shot.ScreenshotWidth != 800 || shot.ScreenshotHeight != 600 {
		t.Fatalf("Xvfb coordinate metadata display=%v image=%dx%d", shot.DisplayBounds, shot.ScreenshotWidth, shot.ScreenshotHeight)
	}
	decoded, err := jpeg.Decode(bytes.NewReader(shot.Screenshot))
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, _ := decoded.At(40, 40).RGBA()
	if g>>8 < 150 || r>>8 > 100 || b>>8 > 100 {
		t.Fatalf("captured controlled test window pixel = (%d,%d,%d), expected green", r>>8, g>>8, b>>8)
	}
	if err = nativeSessionError(); err != nil {
		t.Fatal(err)
	}
	if _, err = native.Act(ctx, Action{Type: "click", X: 33, Y: 44}); err != nil {
		t.Fatal(err)
	}
	buttonEvent := waitX11Event(t, conn, func(event xgb.Event) bool {
		press, ok := event.(xproto.ButtonPressEvent)
		return ok && press.Event == window && press.Detail == 1
	})
	if buttonEvent == nil {
		t.Fatal("controlled X11 window did not receive the authorized click")
	}
	pointer, err := xproto.QueryPointer(conn, screen.Root).Reply()
	if err != nil {
		t.Fatal(err)
	}
	if int(pointer.RootX) != 33 || int(pointer.RootY) != 44 {
		t.Fatalf("pointer position=(%d,%d), want (33,44)", pointer.RootX, pointer.RootY)
	}
	focus, err := xproto.GetInputFocus(conn).Reply()
	if err != nil {
		t.Fatal(err)
	}
	if focus.Focus != window {
		t.Fatalf("fixture focus=%d, want controlled window %d", focus.Focus, window)
	}
	if _, err = native.Act(ctx, Action{Type: "key", Keys: []string{"a"}}); err != nil {
		t.Fatal(err)
	}
	keyEvent := waitX11Event(t, conn, func(event xgb.Event) bool {
		press, ok := event.(xproto.KeyPressEvent)
		return ok && press.Event == window && press.Detail == 38
	})
	if keyEvent == nil {
		t.Fatal("controlled X11 window did not receive the authorized key input")
	}
	canceled, stop := context.WithCancel(context.Background())
	stop()
	if _, err = native.Act(canceled, Action{Type: "move", X: 2, Y: 2}); err != context.Canceled {
		t.Fatalf("canceled native input error=%v, want context canceled", err)
	}
	stopNative := Native{lifecycle: newNativeLifecycle()}
	stopDone := make(chan error, 1)
	go func() {
		_, err := stopNative.Act(context.Background(), Action{Type: "type", Text: strings.Repeat("a", 1_000_000)})
		stopDone <- err
	}()
	if event := waitX11Event(t, conn, func(event xgb.Event) bool {
		press, ok := event.(xproto.KeyPressEvent)
		return ok && press.Event == window && press.Detail == 38
	}); event == nil {
		t.Fatal("long synthetic typing action did not reach the controlled window")
	}
	if err := stopNative.EmergencyStop(); err != nil {
		t.Fatalf("emergency stop: %v", err)
	}
	select {
	case err := <-stopDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("interrupted typing error=%v, want context canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("emergency stop did not interrupt the active typing action")
	}
	keymap, err := xproto.QueryKeymap(conn).Reply()
	if err != nil {
		t.Fatalf("query key state after emergency stop: %v", err)
	}
	if keymap.Keys[38/8]&(1<<(38%8)) != 0 {
		t.Fatal("emergency stop left the synthetic 'a' key pressed")
	}
	capabilities, err := stopNative.Capabilities(context.Background())
	if err != nil || capabilities.Supported || !capabilities.EmergencyStop {
		t.Fatalf("post-stop capabilities=%+v error=%v", capabilities, err)
	}
	if _, err := stopNative.Act(context.Background(), Action{Type: "click", X: 33, Y: 44}); err == nil {
		t.Fatal("emergency-stopped backend accepted another action")
	}
}

func waitX11Event(t *testing.T, conn *xgb.Conn, match func(xgb.Event) bool) xgb.Event {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		event, err := conn.PollForEvent()
		if err != nil {
			t.Fatalf("poll X11 fixture event: %v", err)
		}
		if event != nil && match(event) {
			return event
		}
		time.Sleep(10 * time.Millisecond)
	}
	return nil
}
