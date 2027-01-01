//go:build !windows

package desktop

import "github.com/wailsapp/wails/v3/pkg/application"

func newNativeIndicatorOverlay(application.Rect) (indicatorOverlay, bool) { return nil, false }
