package tools

import (
	"context"
	"encoding/json"
	"image"
	"strings"
	"testing"

	"github.com/featheragent/featheragent/internal/computeruse"
)

type scaledComputerFixture struct{ *computeruse.Mock }

func (m scaledComputerFixture) Screenshot(ctx context.Context, display string) (computeruse.Result, error) {
	result, err := m.Mock.Screenshot(ctx, display)
	result.ScreenshotWidth = 1280
	result.ScreenshotHeight = 720
	return result, err
}

func TestComputerUseMapsScreenshotPixelsToNativeDesktop(t *testing.T) {
	bounds := image.Rect(-1920, 120, 0, 1200)
	mock := &computeruse.Mock{DisplaysList: []computeruse.Display{{ID: "main", Bounds: bounds, Primary: true}}, Image: []byte{1}}
	tool := &ComputerUseTool{Backend: scaledComputerFixture{mock}}
	ctx := context.Background()
	if _, err := tool.Execute(ctx, json.RawMessage(`{"action":"click","x":855,"y":99}`)); err == nil || !strings.Contains(err.Error(), "screenshot") {
		t.Fatalf("missing frame: %v", err)
	}
	if _, err := tool.Execute(ctx, json.RawMessage(`{"action":"screenshot"}`)); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		`{"action":"click","x":855,"y":99}`,
		`{"action":"drag","x":0,"y":0,"to_x":1279,"to_y":719}`,
		`{"action":"click","coordinate_space":"desktop","x":-100,"y":200}`,
	} {
		if _, err := tool.Execute(ctx, json.RawMessage(raw)); err != nil {
			t.Fatal(err)
		}
	}
	if len(mock.Actions) != 3 {
		t.Fatalf("actions=%d", len(mock.Actions))
	}
	if a := mock.Actions[0]; a.X != -638 || a.Y != 268 {
		t.Fatalf("mapped click=%+v", a)
	}
	if a := mock.Actions[1]; a.X != -1920 || a.Y != 120 || a.ToX != -2 || a.ToY != 1198 {
		t.Fatalf("mapped drag=%+v", a)
	}
	if a := mock.Actions[2]; a.X != -100 || a.Y != 200 {
		t.Fatalf("desktop click=%+v", a)
	}
	for _, raw := range []string{`{"action":"click","x":1280,"y":0}`, `{"action":"drag","x":1,"y":1,"to_x":0,"to_y":720}`, `{"action":"click","coordinate_space":"unknown","x":1,"y":1}`} {
		if _, err := tool.Execute(ctx, json.RawMessage(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	if len(mock.Actions) != 3 {
		t.Fatal("invalid coordinates reached backend")
	}
}

func TestComputerUseReportedResolutionRegression(t *testing.T) {
	mock := &computeruse.Mock{DisplaysList: []computeruse.Display{{ID: "main", Bounds: image.Rect(0, 0, 1920, 1080), Primary: true}}, Image: []byte{1}}
	tool := &ComputerUseTool{Backend: scaledComputerFixture{mock}}
	if _, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"screenshot"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"click","x":855,"y":99}`)); err != nil {
		t.Fatal(err)
	}
	if a := mock.Actions[0]; a.X != 1282 || a.Y != 148 {
		t.Fatalf("got %+v, want native (1282,148)", a)
	}
}
