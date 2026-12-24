//go:build !linux

package computeruse

import (
	"context"
	"errors"
	"image"
)

func portalScreenshot(context.Context) (image.Image, error) {
	return nil, errors.New("desktop screenshot portal is only available on Linux")
}
func portalScreenshotAvailable(context.Context) (bool, error) {
	return false, errors.New("desktop portal is only available on Linux")
}
