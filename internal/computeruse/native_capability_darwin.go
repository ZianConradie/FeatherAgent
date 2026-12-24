//go:build darwin && cgo

package computeruse

/*
#cgo LDFLAGS: -framework ApplicationServices
#include <ApplicationServices/ApplicationServices.h>
static int featherAccessibilityTrustedForCapability(void) { return AXIsProcessTrusted() ? 1 : 0; }
*/
import "C"
import "context"

func nativeInputCapabilities(_ context.Context) (bool, bool, string) {
	if C.featherAccessibilityTrustedForCapability() == 0 {
		return false, false, "macOS Accessibility permission is not granted"
	}
	return true, true, ""
}
