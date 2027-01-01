package tools

import (
	"context"
	"errors"
	"image"

	"github.com/featheragent/featheragent/internal/computeruse"
)

type computerFrame struct{ width, height int }

func (t *ComputerUseTool) mapScreenshotAction(ctx context.Context, action *computeruse.Action) error {
	displays, err := t.Backend.Displays(ctx)
	if err != nil {
		return err
	}
	var bounds image.Rectangle
	for _, d := range displays {
		if d.ID == action.Display || (action.Display == "" && d.Primary) {
			bounds = d.Bounds
			break
		}
	}
	value, ok := t.frames.Load(bounds)
	if !ok || bounds.Empty() {
		return errors.New("take a screenshot of the selected display before using screenshot coordinates")
	}
	frame := value.(computerFrame)
	if frame.width <= 0 || frame.height <= 0 {
		return errors.New("screenshot dimensions unavailable; take another screenshot")
	}
	point := func(x, y int) (int, int, error) {
		if x < 0 || y < 0 || x >= frame.width || y >= frame.height {
			return 0, 0, errors.New("coordinates outside the latest screenshot")
		}
		return bounds.Min.X + x*bounds.Dx()/frame.width, bounds.Min.Y + y*bounds.Dy()/frame.height, nil
	}
	x, y, err := point(action.X, action.Y)
	if err != nil {
		return err
	}
	action.X, action.Y = x, y
	if action.Type == "drag" {
		x, y, err = point(action.ToX, action.ToY)
		if err != nil {
			return err
		}
		action.ToX, action.ToY = x, y
	}
	return nil
}
