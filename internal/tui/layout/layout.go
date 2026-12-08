package layout

import (
	"errors"
	"sort"
)

type ID string

type Rect struct{ X, Y, Width, Height int }

type Orientation uint8

const (
	Horizontal Orientation = iota + 1 // left / right
	Vertical                          // top / bottom
)

type Node struct {
	Pane        ID
	Orientation Orientation
	First       *Node
	Second      *Node
}

type Tree struct {
	Root       *Node
	priorities map[ID]int
}

func New(chat ID) *Tree {
	return &Tree{Root: &Node{Pane: chat}, priorities: map[ID]int{chat: PriorityChat}}
}

const (
	PriorityTool     = 1
	PrioritySubagent = 2
	PriorityChat     = 3
)

func (t *Tree) Add(id ID, chat ID, width, height int) error {
	return t.AddWithPriority(id, chat, width, height, 0)
}

// AddWithPriority splits the largest eligible pane. Equal physical areas are
// resolved in favor of tool panes, then subagent panes, then chat.
func (t *Tree) AddWithPriority(id ID, chat ID, width, height, priority int) error {
	if id == "" || t.Root == nil {
		return errors.New("pane id and layout root are required")
	}
	if priority <= 0 {
		priority = PriorityTool
		if id == chat {
			priority = PriorityChat
		}
	}
	if _, ok := t.Find(id, width, height); ok {
		return errors.New("pane already exists in layout")
	}
	if t.priorities == nil {
		t.priorities = map[ID]int{}
	}
	t.priorities[id] = priority
	leaves := t.Leaves(width, height)
	if len(leaves) == 0 {
		return errors.New("layout has no leaves")
	}
	// Chat must stay at least as large as every other pane. Splitting it is
	// only safe when the remaining half is still at least as large as the
	// biggest other leaf; otherwise it is not an eligible candidate.
	maxOtherArea := 0
	for _, leaf := range leaves {
		if leaf.ID != chat && leaf.Rect.Area() > maxOtherArea {
			maxOtherArea = leaf.Rect.Area()
		}
	}
	candidates := make([]Leaf, 0, len(leaves))
	for _, leaf := range leaves {
		if leaf.ID == chat && len(leaves) > 1 && leaf.Rect.Area()/2 < maxOtherArea {
			continue
		}
		candidates = append(candidates, leaf)
	}
	if len(candidates) == 0 {
		candidates = append([]Leaf(nil), leaves...)
	}
	// Compare physical proportions: terminal cells are about twice as tall as wide.
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.Rect.Area() != b.Rect.Area() {
			return a.Rect.Area() > b.Rect.Area()
		}
		aPriority := t.priorityOf(a.ID, chat)
		bPriority := t.priorityOf(b.ID, chat)
		if aPriority != bPriority {
			return aPriority < bPriority
		}
		if a.Rect.Y != b.Rect.Y {
			return a.Rect.Y < b.Rect.Y
		}
		return a.Rect.X < b.Rect.X
	})
	leaf := candidates[0]
	node := t.node(leaf.ID)
	if node == nil {
		return errors.New("layout leaf disappeared")
	}
	orientation := splitOrientation(leaf.Rect, t.parentOrientation(leaf.ID))
	if orientation == 0 {
		return errors.New("layout split orientation is unavailable")
	}
	first, second := &Node{}, &Node{}
	if leaf.ID == chat {
		node.Orientation, node.First, node.Second = orientation, first, second
		if orientation == Horizontal {
			first.Pane = chat
			second.Pane = id
		} else {
			first.Pane = id
			second.Pane = chat
		}
		return nil
	}
	node.Orientation, node.First, node.Second = orientation, &Node{Pane: leaf.ID}, &Node{Pane: id}
	node.Pane = ""
	return nil
}

type Leaf struct {
	ID   ID
	Rect Rect
}

func (r Rect) Area() int { return r.Width * r.Height }

func physicalAspect(rect Rect) float64 {
	const cellHeightToWidth = 2.0
	return float64(rect.Width) / (float64(rect.Height) * cellHeightToWidth)
}

func splitOrientation(rect Rect, parent Orientation) Orientation {
	aspect := physicalAspect(rect)
	if aspect < 0.8 {
		return Vertical
	}
	if aspect > 1.25 {
		return Horizontal
	}
	if parent == Horizontal {
		return Vertical
	}
	if parent == Vertical {
		return Horizontal
	}
	return Vertical
}

func (t *Tree) parentOrientation(id ID) Orientation {
	var find func(*Node) (Orientation, bool)
	find = func(node *Node) (Orientation, bool) {
		if node == nil || node.First == nil || node.Second == nil {
			return 0, false
		}
		for _, child := range []*Node{node.First, node.Second} {
			if child.First == nil && child.Second == nil && child.Pane == id {
				return node.Orientation, true
			}
			if orientation, ok := find(child); ok {
				return orientation, true
			}
		}
		return 0, false
	}
	orientation, _ := find(t.Root)
	return orientation
}

func (t *Tree) priorityOf(id, chat ID) int {
	if priority := t.priorities[id]; priority > 0 {
		return priority
	}
	if id == chat {
		return PriorityChat
	}
	return PriorityTool
}

// Leaves computes each pane rectangle by recursively splitting the available area.
func (t *Tree) Leaves(width, height int) []Leaf {
	if t.Root == nil || width < 1 || height < 1 {
		return nil
	}
	var out []Leaf
	var walk func(*Node, Rect)
	walk = func(node *Node, rect Rect) {
		if node == nil {
			return
		}
		if node.First == nil && node.Second == nil {
			out = append(out, Leaf{ID: node.Pane, Rect: rect})
			return
		}
		if node.Orientation == Horizontal {
			// The first child gets the larger half on odd widths. Chat is
			// always the first (left) child when it is split, so this keeps
			// chat from ending up one column smaller than the new pane.
			left := (rect.Width + 1) / 2
			walk(node.First, Rect{rect.X, rect.Y, left, rect.Height})
			walk(node.Second, Rect{rect.X + left, rect.Y, rect.Width - left, rect.Height})
		} else {
			top := rect.Height / 2
			walk(node.First, Rect{rect.X, rect.Y, rect.Width, top})
			walk(node.Second, Rect{rect.X, rect.Y + top, rect.Width, rect.Height - top})
		}
	}
	walk(t.Root, Rect{Width: width, Height: height})
	return out
}

func (t *Tree) Find(id ID, width, height int) (Rect, bool) {
	for _, leaf := range t.Leaves(width, height) {
		if leaf.ID == id {
			return leaf.Rect, true
		}
	}
	return Rect{}, false
}

func (t *Tree) Remove(id, chat ID) bool {
	if id == "" || id == chat || t.Root == nil {
		return false
	}
	var remove func(**Node) bool
	remove = func(slot **Node) bool {
		n := *slot
		if n == nil {
			return false
		}
		if n.First == nil && n.Second == nil {
			if n.Pane != id {
				return false
			}
			*slot = nil
			return true
		}
		if remove(&n.First) {
			if n.First == nil {
				*slot = n.Second
			}
			return true
		}
		if remove(&n.Second) {
			if n.Second == nil {
				*slot = n.First
			}
			return true
		}
		return false
	}
	removed := remove(&t.Root)
	if removed {
		delete(t.priorities, id)
	}
	return removed
}

func (t *Tree) Contains(id ID, width, height int) bool {
	_, ok := t.Find(id, width, height)
	return ok
}

func (t *Tree) node(id ID) *Node {
	var find func(*Node) *Node
	find = func(n *Node) *Node {
		if n == nil {
			return nil
		}
		if n.First == nil && n.Second == nil && n.Pane == id {
			return n
		}
		if got := find(n.First); got != nil {
			return got
		}
		return find(n.Second)
	}
	return find(t.Root)
}
