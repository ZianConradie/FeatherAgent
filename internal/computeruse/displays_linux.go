//go:build linux

package computeruse

import (
	"context"
	"fmt"
	"image"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
	"github.com/kbinani/screenshot"
)

// linuxDisplays clips Xinerama monitor rectangles to the X server's actual
// root drawable. Some Xvfb and nested X servers advertise monitor geometry
// larger than the drawable. XTEST and XGetImage both use root coordinates, so
// exposing the larger rectangles would accept unreachable coordinates and
// return misleading screenshot dimensions.
func linuxDisplays(ctx context.Context) ([]Display, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	conn, err := xgb.NewConn()
	if err != nil {
		return nil, fmt.Errorf("connect to X11 display: %w", err)
	}
	defer conn.Close()
	screen := xproto.Setup(conn).DefaultScreen(conn)
	root := image.Rect(0, 0, int(screen.WidthInPixels), int(screen.HeightInPixels))
	if root.Empty() {
		return nil, fmt.Errorf("X11 server reported invalid root geometry %v", root)
	}

	count := screenshot.NumActiveDisplays()
	displays := make([]Display, 0, count)
	for index := 0; index < count; index++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		bounds := screenshot.GetDisplayBounds(index).Intersect(root)
		if bounds.Empty() {
			continue
		}
		displays = append(displays, Display{ID: fmt.Sprintf("display-%d", index), Bounds: bounds, Scale: 1, Primary: index == 0})
	}
	if len(displays) == 0 {
		// Root-only X servers such as minimal Xvfb installations can omit
		// Xinerama. The root remains a valid single-display coordinate space.
		displays = append(displays, Display{ID: "display-0", Bounds: root, Scale: 1, Primary: true})
	}
	return displays, nil
}
