//go:build darwin && !cgo

package computeruse

import "context"

func nativeInputCapabilities(_ context.Context) (bool, bool, string) {
	return false, false, "macOS desktop input requires CGO and Accessibility permission"
}
