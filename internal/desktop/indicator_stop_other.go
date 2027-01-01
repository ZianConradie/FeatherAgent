//go:build !windows

package desktop

import "github.com/wailsapp/wails/v3/pkg/application"

func newNativeIndicatorStop(application.Rect, func()) (indicatorOverlay, bool) { return nil, false }
