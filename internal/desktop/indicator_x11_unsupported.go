//go:build !linux || !cgo

package desktop

import (
	"errors"
	"unsafe"
)

func setX11WindowInputTransparent(unsafe.Pointer) error {
	return errors.New("X11 click-through overlay is unavailable")
}

func setX11WindowNonActivating(unsafe.Pointer) error {
	return errors.New("non-activating overlay is unavailable")
}
