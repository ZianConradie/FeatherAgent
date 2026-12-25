//go:build linux && cgo

package desktop

import (
	"errors"
	"unsafe"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/shape"
	"github.com/jezek/xgb/xproto"
)

func setX11WindowInputTransparent(native unsafe.Pointer) error {
	if isWaylandSession() {
		return errors.New("X11 input shaping is unavailable on Wayland")
	}
	id := nativeX11WindowID(native)
	if id == 0 {
		return errors.New("Wails window is not backed by an X11 display")
	}
	conn, err := xgb.NewConn()
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := shape.Init(conn); err != nil {
		return err
	}
	return shape.RectanglesChecked(conn, shape.SoSet, shape.SkInput, 0, xproto.Window(id), 0, 0, nil).Check()
}

func setX11WindowNonActivating(native unsafe.Pointer) error {
	if isWaylandSession() {
		return errors.New("X11 non-activation is unavailable on Wayland")
	}
	return nativeX11SetWindowNonActivating(native)
}
