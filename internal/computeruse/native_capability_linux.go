//go:build linux

package computeruse

import (
	"context"
	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xtest"
	"os"
)

func nativeInputCapabilities(ctx context.Context) (bool, bool, string) {
	if err := ctx.Err(); err != nil {
		return false, false, err.Error()
	}
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		return false, false, "compositor RemoteDesktop portal input is not implemented"
	}
	if os.Getenv("DISPLAY") == "" {
		return false, false, "no X11 display"
	}
	c, e := xgb.NewConn()
	if e != nil {
		return false, false, "cannot connect to the authorized X11 display: " + e.Error()
	}
	defer c.Close()
	if e = xtest.Init(c); e != nil {
		return false, false, "X11 XTEST extension is unavailable: " + e.Error()
	}
	return true, true, ""
}
