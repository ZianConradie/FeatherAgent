//go:build windows

package desktop

import (
	"github.com/wailsapp/wails/v3/pkg/application"
	"os"
	"testing"
)

func TestWindowsStopDoesNotActivate(t *testing.T) {
	if os.Getenv("FEATHER_INTERACTIVE_TEST") != "1" {
		t.Skip("requires interactive desktop")
	}
	before, _, _ := overlayUser.NewProc("GetForegroundWindow").Call()
	stop, ok := newNativeIndicatorStop(application.Rect{X: 0, Y: 0, Width: 800, Height: 600}, func() {})
	if !ok {
		t.Fatal("could not create native stop")
	}
	defer stop.close()
	stop.show()
	after, _, _ := overlayUser.NewProc("GetForegroundWindow").Call()
	if before != after {
		t.Fatalf("stop activated: before=%d after=%d", before, after)
	}
	stop.hide()
}
