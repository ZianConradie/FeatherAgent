package computeruse

import (
	"context"
	"image"
	"testing"
)

func TestMockDisplaySelectionAndCancellation(t *testing.T) {
	m := &Mock{DisplaysList: []Display{{ID: "left", Bounds: image.Rect(-100, 0, 0, 80)}, {ID: "main", Bounds: image.Rect(0, 0, 100, 80), Primary: true}}}
	if _, e := m.Screenshot(context.Background(), "main"); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := m.Screenshot(ctx, "main"); e == nil {
		t.Fatal("canceled screenshot succeeded")
	}
	if _, e := m.Screenshot(context.Background(), "missing"); e == nil {
		t.Fatal("unknown display accepted")
	}
}

func TestNativeEmergencyStopBlocksLaterOperations(t *testing.T) {
	native := Native{lifecycle: newNativeLifecycle()}
	if err := native.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := native.lifecycle.operationContext(context.Background()); err == nil {
		t.Fatal("emergency-stopped native backend accepted a later operation")
	}
	caps, err := native.Capabilities(context.Background())
	if err != nil || caps.Supported || caps.Screenshot || caps.Mouse || caps.Keyboard {
		t.Fatalf("stopped capabilities=%+v err=%v", caps, err)
	}
}
