package layout

import (
	"fmt"
	"testing"
)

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

func TestEqualAreaSplitPriorityPrefersToolThenSubagentThenChat(t *testing.T) {
	// Four equal leaves: tool1/tool2 are ordinary, sub is a subagent client
	// and chat is the permanent chat pane.
	tree := &Tree{
		Root: &Node{Orientation: Horizontal,
			First:  &Node{Orientation: Vertical, First: &Node{Pane: "tool1"}, Second: &Node{Pane: "sub"}},
			Second: &Node{Orientation: Vertical, First: &Node{Pane: "tool2"}, Second: &Node{Pane: "chat"}},
		},
		priorities: map[ID]int{"tool1": PriorityTool, "tool2": PriorityTool, "sub": PrioritySubagent, "chat": PriorityChat},
	}
	beforeTool, _ := tree.Find("tool1", 80, 40)
	beforeSub, _ := tree.Find("sub", 80, 40)
	if err := tree.AddWithPriority("new", "chat", 80, 40, PriorityTool); err != nil {
		t.Fatal(err)
	}
	afterTool, _ := tree.Find("tool1", 80, 40)
	afterSub, _ := tree.Find("sub", 80, 40)
	if afterTool == beforeTool || afterSub != beforeSub {
		t.Fatalf("equal-area split did not choose an ordinary tool pane: tool %+v->%+v sub %+v->%+v", beforeTool, afterTool, beforeSub, afterSub)
	}
	if chat, ok := tree.Find("chat", 80, 40); !ok || chat != (Rect{X: 40, Y: 20, Width: 40, Height: 20}) {
		t.Fatalf("chat moved during equal-area split: %+v", chat)
	}

	// With no ordinary candidates, the subagent client is split before chat.
	tree = &Tree{
		Root:       &Node{Orientation: Horizontal, First: &Node{Pane: "sub"}, Second: &Node{Pane: "chat"}},
		priorities: map[ID]int{"sub": PrioritySubagent, "chat": PriorityChat},
	}
	beforeChat, _ := tree.Find("chat", 80, 40)
	beforeSub2, _ := tree.Find("sub", 80, 40)
	if err := tree.AddWithPriority("new", "chat", 80, 40, PriorityTool); err != nil {
		t.Fatal(err)
	}
	afterChat, _ := tree.Find("chat", 80, 40)
	afterSub2, _ := tree.Find("sub", 80, 40)
	if beforeChat != afterChat {
		t.Fatalf("chat was split before subagent: before=%+v after=%+v", beforeChat, afterChat)
	}
	if beforeSub2 == afterSub2 {
		t.Fatal("equal-area split did not choose the subagent pane")
	}
}

func TestChatStaysBottomLeftAndTiedLargestAcrossAdditions(t *testing.T) {
	sizes := []struct{ width, height int }{
		{160, 40}, {101, 41}, {99, 37}, {200, 50}, {80, 24}, {61, 23},
	}
	priorities := []int{PriorityTool, PrioritySubagent, PriorityTool, PriorityChat}
	for _, size := range sizes {
		t.Run(fmt.Sprintf("%dx%d", size.width, size.height), func(t *testing.T) {
			tree := New("chat")
			for i := 0; i < 16; i++ {
				id := ID(fmt.Sprintf("p%d", i))
				if err := tree.AddWithPriority(id, "chat", size.width, size.height, priorities[i%len(priorities)]); err != nil {
					t.Fatalf("add %s: %v", id, err)
				}
				chat, ok := tree.Find("chat", size.width, size.height)
				if !ok {
					t.Fatal("chat disappeared from layout")
				}
				if chat.X != 0 || chat.Y+chat.Height != size.height {
					t.Fatalf("chat no longer anchored bottom-left at add %d: %+v", i, chat)
				}
				largest := chat.Area()
				for _, leaf := range tree.Leaves(size.width, size.height) {
					if leaf.ID != "chat" && leaf.Rect.Area() > largest {
						largest = leaf.Rect.Area()
					}
				}
				if chat.Area() < largest {
					t.Fatalf("add %d: chat area %d smaller than largest pane %d (%+v)", i, chat.Area(), largest, tree.Leaves(size.width, size.height))
				}
			}
		})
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
