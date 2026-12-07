package layout

import "testing"

func TestPhysicalAspectControlsSplitOrientation(t *testing.T) {
	tests := []struct {
		name   string
		rect   Rect
		parent Orientation
		want   Orientation
	}{
		{"significantly wide", Rect{Width: 300, Height: 100}, Vertical, Horizontal},
		{"significantly tall", Rect{Width: 100, Height: 100}, Horizontal, Vertical},
		{"near square alternates horizontal parent", Rect{Width: 200, Height: 100}, Horizontal, Vertical},
		{"near square alternates vertical parent", Rect{Width: 200, Height: 100}, Vertical, Horizontal},
		{"root near square defaults vertical", Rect{Width: 200, Height: 100}, 0, Vertical},
		{"root very wide splits left right", Rect{Width: 300, Height: 100}, 0, Horizontal},
		{"root very tall splits top bottom", Rect{Width: 100, Height: 100}, 0, Vertical},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := splitOrientation(test.rect, test.parent); got != test.want {
				t.Fatalf("splitOrientation(%+v, %v) = %v, want %v (physical aspect %.2f)", test.rect, test.parent, got, test.want, physicalAspect(test.rect))
			}
		})
	}
}

func TestWidescreenEqualSquarePanesAlternateOrientation(t *testing.T) {
	tree := New("chat")
	if err := tree.Add("one", "chat", 160, 40); err != nil {
		t.Fatal(err)
	}
	if tree.Root.Orientation != Horizontal {
		t.Fatalf("first split = %v, want left/right", tree.Root.Orientation)
	}
	left, ok := tree.Find("chat", 160, 40)
	if !ok || left != (Rect{X: 0, Y: 0, Width: 80, Height: 40}) {
		t.Fatalf("chat rect = %+v, want left 80x40", left)
	}
	right, ok := tree.Find("one", 160, 40)
	if !ok || right != (Rect{X: 80, Y: 0, Width: 80, Height: 40}) {
		t.Fatalf("first tool rect = %+v, want right 80x40", right)
	}
	if physicalAspect(left) != 1 || physicalAspect(right) != 1 {
		t.Fatalf("physical aspects = chat %.2f, tool %.2f; want square", physicalAspect(left), physicalAspect(right))
	}
	if err := tree.Add("two", "chat", 160, 40); err != nil {
		t.Fatal(err)
	}
	if tree.Root.Second.Orientation != Vertical {
		t.Fatalf("right pane split = %v, want top/bottom", tree.Root.Second.Orientation)
	}
	wantRects := map[ID]Rect{
		"chat": {X: 0, Y: 0, Width: 80, Height: 40},
		"one":  {X: 80, Y: 0, Width: 80, Height: 20},
		"two":  {X: 80, Y: 20, Width: 80, Height: 20},
	}
	for id, want := range wantRects {
		got, ok := tree.Find(id, 160, 40)
		if !ok || got != want {
			t.Errorf("pane %q rect = %+v, want %+v", id, got, want)
		}
	}
}

func TestPhysicalAspectThresholdBoundaries(t *testing.T) {
	for _, test := range []struct {
		aspect float64
		want   Orientation
	}{
		{0.79, Vertical},
		{0.8, Horizontal},
		{1.25, Horizontal},
		{1.26, Horizontal},
	} {
		if got := splitOrientation(Rect{Width: int(test.aspect * 200), Height: 100}, Vertical); got != test.want {
			t.Errorf("aspect %.2f split = %v, want %v", test.aspect, got, test.want)
		}
	}
}

func TestSplitResizeAndRemovePreserveChat(t *testing.T) {
	tree := New("chat")
	if err := tree.Add("one", "chat", 120, 40); err != nil {
		t.Fatal(err)
	}
	if err := tree.Add("two", "chat", 120, 40); err != nil {
		t.Fatal(err)
	}
	leaves := tree.Leaves(120, 40)
	if len(leaves) != 3 {
		t.Fatalf("leaves = %+v", leaves)
	}
	chat, ok := tree.Find("chat", 120, 40)
	if !ok || chat.X != 0 || chat.Y+chat.Height != 40 {
		t.Fatalf("chat rect = %+v", chat)
	}
	largest := chat.Area()
	for _, leaf := range leaves {
		if leaf.ID != "chat" && leaf.Rect.Area() > largest {
			largest = leaf.Rect.Area()
		}
	}
	if chat.Area() < largest {
		t.Fatalf("chat area %d is smaller than largest pane %d", chat.Area(), largest)
	}
	beforeResize := chat
	resized, ok := tree.Find("chat", 80, 30)
	if !ok || resized == beforeResize {
		t.Fatalf("resize did not reflow chat: before=%+v after=%+v", beforeResize, resized)
	}
	if !tree.Remove("one", "chat") {
		t.Fatal("remove did not find pane")
	}
	if tree.Contains("one", 120, 40) || !tree.Contains("two", 80, 25) || !tree.Contains("chat", 80, 25) {
		t.Fatalf("tree after removal = %+v", tree.Leaves(80, 25))
	}
}
