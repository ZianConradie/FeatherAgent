package tui

import (
	"testing"

	"github.com/featheragent/featheragent/internal/tui/layout"
)

func TestResizeNeverHidesRunningOrPersistentPanes(t *testing.T) {
	m := NewPaneManager(160, 40)
	m.Max = 8
	m.AddPersistent(Pane{ID: "todo", Tool: "todo"})
	m.Add(Pane{ID: "run-a", Tool: "terminal"})
	m.Add(Pane{ID: "run-b", Tool: "read_file"})
	m.Resize(30, 8)
	for _, rawID := range []string{"chat", "todo", "run-a", "run-b"} {
		id := layout.ID(rawID)
		if m.Panes[id] == nil {
			t.Fatalf("resize hid protected/running pane %q: panes=%v queue=%v", id, m.Panes, m.Queue)
		}
	}
	if len(m.Queue) != 0 {
		t.Fatalf("resize queued protected/running panes: %v", m.Queue)
	}
	if _, queued := m.Add(Pane{ID: "waiting", Tool: "read_file"}); !queued {
		t.Fatal("new pane was admitted over capacity while existing running panes stayed visible")
	}
	if len(m.Queue) != 1 || m.Panes[layout.ID("waiting")] != nil {
		t.Fatalf("queue=%v waiting=%v", m.Queue, m.Panes[layout.ID("waiting")])
	}
}
