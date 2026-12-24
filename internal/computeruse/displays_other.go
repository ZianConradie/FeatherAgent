//go:build !linux

package computeruse

import (
	"context"
	"errors"
)

// linuxDisplays is referenced behind a runtime platform check in native.go.
// Keep the common source file compilable on platforms that use their native
// display enumeration path instead.
func linuxDisplays(context.Context) ([]Display, error) {
	return nil, errors.New("Linux display enumeration is unavailable on this platform")
}
