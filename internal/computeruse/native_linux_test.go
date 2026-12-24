//go:build linux

package computeruse

import (
	"bufio"
	"context"
	"fmt"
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
	case <-time.After(5 * time.Second):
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
	shot, err := native.Screenshot(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(shot.Screenshot) == 0 || shot.Width != 800 || shot.Height != 600 {
		t.Fatalf("Xvfb screenshot=%+v bytes=%d", shot, len(shot.Screenshot))
	}
	if err = nativeSessionError(); err != nil {
		t.Fatal(err)
	}
	if _, err = native.Act(ctx, Action{Type: "move", X: 33, Y: 44}); err != nil {
		t.Fatal(err)
	}
	conn, err := xgb.NewConn()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	screen := xproto.Setup(conn).DefaultScreen(conn)
	pointer, err := xproto.QueryPointer(conn, screen.Root).Reply()
	if err != nil {
		t.Fatal(err)
	}
	if int(pointer.RootX) != 33 || int(pointer.RootY) != 44 {
		t.Fatalf("pointer position=(%d,%d), want (33,44)", pointer.RootX, pointer.RootY)
	}
}
