package tui

import (
	"fmt"
	"github.com/featheragent/featheragent/internal/tui/layout"
	"testing"
	"time"
)

func TestCapacityIncludesChatAndPersistentTodo(t *testing.T) {
	m := NewPaneManager(160, 40)
	m.AddPersistent(Pane{ID: "todo", Tool: "todo"})
	for i := 0; i < 6; i++ {
		id := layout.ID(fmt.Sprintf("p%d", i))
		if got, q := m.Add(Pane{ID: id, Tool: "read_file"}); q || got != id {
			t.Fatalf("add: %q queued=%v", got, q)
		}
	}
	if len(m.Panes) != 8 {
		t.Fatalf("visible=%d want 8", len(m.Panes))
	}
	if _, q := m.Add(Pane{ID: "ninth", Tool: "read_file"}); !q {
		t.Fatal("ninth pane not queued")
	}
	if m.Panes["ninth"] != nil || len(m.Panes) != 8 {
		t.Fatal("queued ninth became visible")
	}
}
func TestQueuedRequestsImmediatelyEvictedByComplete(t *testing.T) {
	m := NewPaneManager(160, 40)
	m.Max = 4
	m.Add(Pane{ID: "run1", Tool: "terminal"})
	m.Add(Pane{ID: "run2", Tool: "terminal"})
	m.Add(Pane{ID: "run3", Tool: "terminal"})
	if _, q := m.Add(Pane{ID: "wait", Tool: "read_file"}); !q {
		t.Fatal("expected wait")
	}
	m.Complete("run2", "failed output", true, nil)
	if m.Panes["run2"] != nil || m.Panes["wait"] == nil || len(m.Queue) != 0 {
		t.Fatal("Complete did not immediately evict failed pane and display queued request")
	}
}
func TestEvictionSelectsOldestAmongEligible(t *testing.T) {
	m := NewPaneManager(160, 40)
	m.Max = 4
	now := time.Unix(1, 0)
	m.Now = func() time.Time { return now }
	m.Add(Pane{ID: "one", Tool: "read_file"})
	now = now.Add(time.Second)
	m.Add(Pane{ID: "two", Tool: "read_file"})
	now = now.Add(time.Second)
	m.Add(Pane{ID: "three", Tool: "read_file"})
	m.Complete("one", "", false, nil)
	m.Complete("two", "", true, nil)
	m.Complete("three", "", false, nil)
	m.Add(Pane{ID: "replacement", Tool: "read_file"})
	if m.Panes["one"] != nil || m.Panes["two"] == nil || m.Panes["three"] == nil {
		t.Fatal("did not evict oldest eligible pane")
	}
}
func TestEvictionProtectsRunningPersistentAndUsesOldestEligible(t *testing.T) {
	m := NewPaneManager(160, 40)
	m.Max = 4
	now := time.Unix(1, 0)
	m.Now = func() time.Time { return now }
	m.AddPersistent(Pane{ID: "todo", Tool: "todo"})
	m.Add(Pane{ID: "running", Tool: "terminal"})
	now = now.Add(time.Second)
	m.Add(Pane{ID: "failed", Tool: "read_file"})
	m.Complete("failed", "", true, nil)
	now = now.Add(time.Second)
	m.Add(Pane{ID: "completed", Tool: "read_file"})
	m.Complete("completed", "", false, nil)
	if _, q := m.Add(Pane{ID: "next", Tool: "read_file"}); q {
		t.Fatal("eligible completed pane should be evicted")
	}
	if m.Panes["failed"] != nil || m.Panes["running"] == nil || m.Panes["todo"] == nil {
		t.Fatal("wrong eviction/protection")
	}
}
func TestManagerChatPositionAndLargestAcrossCountsAndSizes(t *testing.T) {
	sizes := [][2]int{{160, 40}, {101, 41}, {80, 24}, {61, 23}, {200, 50}}
	for _, s := range sizes {
		m := NewPaneManager(s[0], s[1])
		for i := 0; i < 7; i++ {
			m.Add(Pane{ID: layout.ID(fmt.Sprintf("p%d", i)), Tool: "read_file"})
			chat, _ := m.Tree.Find(ChatPaneID, s[0], s[1])
			if chat.X != 0 || chat.Y+chat.Height != s[1] {
				t.Fatalf("%dx%d count=%d chat not bottom-left: %+v", s[0], s[1], i+1, chat)
			}
			for _, leaf := range m.Tree.Leaves(s[0], s[1]) {
				if chat.Area() < leaf.Rect.Area() {
					t.Fatalf("chat smaller at %dx%d count=%d", s[0], s[1], i+1)
				}
			}
		}
	}
}

func TestAddPersistentCannotExceedHardMaximum(t *testing.T) {
	m := NewPaneManager(160, 40)
	for i := 0; i < DefaultMaxPanes-1; i++ {
		if got := m.AddPersistent(Pane{ID: layout.ID(fmt.Sprintf("persistent-%d", i)), Tool: "todo"}); got == "" {
			t.Fatalf("insert persistent %d failed before limit", i)
		}
	}
	if got := m.AddPersistent(Pane{ID: "overflow", Tool: "todo"}); got != "overflow" {
		t.Fatalf("pending persistent pane id = %q", got)
	}
	if len(m.Panes) != DefaultMaxPanes {
		t.Fatalf("visible panes=%d", len(m.Panes))
	}
}
func TestResizeReflowsPopulatedLayout(t *testing.T) {
	m := NewPaneManager(160, 40)
	for i := 0; i < 5; i++ {
		m.Add(Pane{ID: layout.ID(fmt.Sprintf("resize-%d", i)), Tool: "read_file"})
	}
	before := m.Tree.Leaves(m.Width, m.Height)
	m.Resize(91, 31)
	after := m.Tree.Leaves(m.Width, m.Height)
	if len(before) != len(after) {
		t.Fatalf("resize changed leaf count: %d -> %d", len(before), len(after))
	}
	changed := false
	for _, b := range before {
		a, ok := m.Tree.Find(b.ID, m.Width, m.Height)
		if !ok {
			t.Fatalf("lost %q", b.ID)
		}
		if a != b.Rect {
			changed = true
		}
	}
	if !changed {
		t.Fatal("populated layout did not reflow after resize")
	}
	chat, _ := m.Tree.Find(ChatPaneID, m.Width, m.Height)
	if chat.X != 0 || chat.Y+chat.Height != m.Height {
		t.Fatalf("chat after resize=%+v", chat)
	}
	for _, leaf := range after {
		if chat.Area() < leaf.Rect.Area() {
			t.Fatalf("chat area %d below pane %s area %d after resize", chat.Area(), leaf.ID, leaf.Rect.Area())
		}
	}
}

func TestPersistentPaneWaitsForCapacityAndKeepsLatestContent(t *testing.T) {
	m := NewPaneManager(160, 40)
	m.Max = 3
	m.Add(Pane{ID: "run1", Tool: "terminal"})
	m.Add(Pane{ID: "run2", Tool: "terminal"})
	if id := m.AddPersistent(Pane{ID: "todo", Tool: "todo", Content: "initial"}); id != "todo" {
		t.Fatalf("pending id=%q", id)
	}
	if m.Panes["todo"] != nil || len(m.Panes) > 3 {
		t.Fatal("pending pane visible over cap")
	}
	if id := m.AddPersistent(Pane{ID: "todo", Tool: "todo", Content: "latest"}); id != "todo" {
		t.Fatalf("update id=%q", id)
	}
	m.Complete("run1", "done", false, nil)
	if p := m.Panes["todo"]; p == nil || p.Content != "latest" {
		t.Fatalf("persistent pane after capacity available: %+v", p)
	}
	if len(m.Panes) > 3 {
		t.Fatalf("visible pane count %d", len(m.Panes))
	}
}

func TestPersistentPaneUsesCapacityWithoutEvictingRunningTools(t *testing.T) {
	m := NewPaneManager(160, 40)
	m.Max = 4 // chat, persistent todo, and two running tools
	now := time.Unix(10, 0)
	m.Now = func() time.Time { return now }
	m.AddPersistent(Pane{ID: "todo", Tool: "todo"})
	m.Add(Pane{ID: "run-a", Tool: "terminal"})
	m.Add(Pane{ID: "run-b", Tool: "terminal"})
	if _, queued := m.Add(Pane{ID: "wait", Tool: "read_file"}); !queued {
		t.Fatal("tool request was not queued")
	}
	if len(m.Panes) != 4 || !m.Panes["todo"].Persistent || m.Panes["run-a"].Status != PaneRunning || m.Panes["run-b"].Status != PaneRunning {
		t.Fatalf("capacity/protection violated: panes=%v", m.Panes)
	}
	m.Complete("run-a", "done", false, nil)
	if len(m.Panes) != 4 || m.Panes["wait"] == nil || m.Panes["run-a"] != nil || m.Panes["todo"] == nil {
		t.Fatalf("queue did not resume by evicting completed pane only: panes=%v queue=%v", m.Panes, m.Queue)
	}
	if !m.Panes["wait"].VisibleAt.Equal(now) {
		t.Fatal("queued pane retention clock did not start on display")
	}
}

func TestConcurrentToolsNeverExceedPaneLimit(t *testing.T) {
	m := NewPaneManager(160, 40)
	m.Max = 8
	m.AddPersistent(Pane{ID: "todo", Tool: "todo"})
	for i := 0; i < 12; i++ {
		m.Add(Pane{ID: layout.ID(fmt.Sprintf("concurrent-%d", i)), Tool: "terminal", Status: PaneRunning})
		if len(m.Panes) > m.capacityLimit() {
			t.Fatalf("visible pane count %d exceeded %d", len(m.Panes), m.capacityLimit())
		}
	}
	if len(m.Panes) != 8 || len(m.Queue) != 6 {
		t.Fatalf("visible=%d queued=%d, want 8 and 6", len(m.Panes), len(m.Queue))
	}
	for i := 0; i < 7; i++ {
		m.Complete(layout.ID(fmt.Sprintf("concurrent-%d", i)), "finished", false, nil)
	}
	if len(m.Panes) != 8 || len(m.Queue) != 0 || len(m.Tree.Leaves(m.Width, m.Height)) != 8 {
		t.Fatalf("queue/layout failed to converge: visible=%d queued=%d leaves=%d", len(m.Panes), len(m.Queue), len(m.Tree.Leaves(m.Width, m.Height)))
	}
}
