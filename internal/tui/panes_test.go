package tui

import (
	"fmt"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/tui/layout"
)

func TestPaneCapacityQueueEvictionAndVisibleTimeout(t *testing.T) {
	now := time.Unix(1, 0)
	manager := NewPaneManager(120, 40)
	manager.Max = 3
	manager.Timeout = time.Second
	manager.Now = func() time.Time { return now }
	for i := 1; i <= 2; i++ {
		id := layout.ID(fmt.Sprintf("p%d", i))
		if _, queued := manager.Add(Pane{ID: id, Tool: "read_file", Title: string(id)}); queued {
			t.Fatal("pane queued below capacity")
		}
		manager.Complete(id, "done", false, nil)
		now = now.Add(time.Second)
	}
	if _, queued := manager.Add(Pane{ID: "p3", Tool: "terminal"}); queued {
		t.Fatal("completed oldest pane was not FIFO-evicted")
	}
	if _, ok := manager.Panes["p1"]; ok {
		t.Fatal("oldest pane was retained")
	}
	if manager.Panes[ChatPaneID] == nil || !manager.Tree.Contains(ChatPaneID, manager.Width, manager.Height) {
		t.Fatal("chat pane did not survive FIFO eviction")
	}
	manager.Panes["p2"].Status = PaneRunning
	manager.Panes["p3"].Status = PaneRunning
	if _, queued := manager.Add(Pane{ID: "p4", Tool: "read_file"}); !queued || len(manager.Queue) != 1 {
		t.Fatal("request was not queued when all slots were running")
	}
	manager.Complete("p2", "done", false, nil)
	if len(manager.Queue) != 0 {
		t.Fatal("queue did not drain after a slot became evictable")
	}
	if manager.Panes["p4"] == nil || manager.Panes["p4"].VisibleAt != now {
		t.Fatal("queued pane did not start its visibility timer when shown")
	}
	if len(manager.Expire(now.Add(DefaultTimeout))) != 0 {
		t.Fatal("running panes expired")
	}
	manager.Complete("p3", "done", false, nil)
	manager.Complete("p4", "done", false, nil)
	manager.Panes[ChatPaneID].VisibleAt = now.Add(-2 * time.Second)
	if expired := manager.Expire(now.Add(DefaultTimeout)); len(expired) != 2 {
		t.Fatalf("visible completed panes expired = %v, want p3 and p4", expired)
	} else if expired[0] == ChatPaneID || expired[1] == ChatPaneID || manager.Panes[ChatPaneID] == nil {
		t.Fatal("chat pane did not survive timeout")
	}
}

func TestDefaultEightPaneCapacity(t *testing.T) {
	manager := NewPaneManager(120, 40)
	if manager.Max != 8 {
		t.Fatalf("default pane capacity = %d", manager.Max)
	}
	for i := 0; i < DefaultMaxPanes-1; i++ {
		if _, queued := manager.Add(Pane{ID: layout.ID(fmt.Sprintf("running-%d", i)), Tool: "terminal"}); queued {
			t.Fatalf("pane %d queued below default capacity", i)
		}
	}
	if got := len(manager.Panes); got != DefaultMaxPanes || manager.toolCount() != DefaultMaxPanes-1 {
		t.Fatalf("visible panes = %d total, %d tools; want %d total, %d tools", got, manager.toolCount(), DefaultMaxPanes, DefaultMaxPanes-1)
	}
	if _, queued := manager.Add(Pane{ID: "eighth-tool", Tool: "terminal"}); !queued || len(manager.Queue) != 1 {
		t.Fatal("eighth running tool did not wait for a free slot")
	}
}

func TestClearCompletedKeepsChatPersistentRunningAndSubagent(t *testing.T) {
	manager := NewPaneManager(120, 40)
	manager.Add(Pane{ID: "done", Tool: "read_file", Kind: "code"})
	manager.Complete("done", "output", false, nil)
	manager.Add(Pane{ID: "bg", Tool: "terminal", Kind: "terminal"})
	manager.Add(Pane{ID: "sub", Tool: "subagent", Kind: "subagent"})
	manager.Complete("sub", "done", false, nil)
	manager.AddPersistent(Pane{ID: "todo", Tool: "todo", Kind: "todo", Content: "tasks"})
	manager.Queue = append(manager.Queue,
		PaneRequest{Pane: Pane{ID: "queued", Tool: "read_file", Kind: "code", Status: PaneCompleted}},
		PaneRequest{Pane: Pane{ID: "queued-running", Tool: "terminal", Kind: "terminal", Status: PaneRunning}},
	)

	removed := manager.ClearCompleted()
	if len(removed) != 1 || removed[0] != "done" {
		t.Fatalf("removed panes = %v, want only done", removed)
	}
	for _, id := range []layout.ID{ChatPaneID, "bg", "sub", "todo", "queued-running"} {
		if manager.Panes[id] == nil {
			t.Fatalf("pane %q was removed", id)
		}
	}
	if manager.Panes["done"] != nil {
		t.Fatal("completed pane survived the new turn")
	}
	for _, request := range manager.Queue {
		if request.Pane.ID == "queued" {
			t.Fatal("queued completed pane survived the new turn")
		}
	}
	if !manager.Tree.Contains(ChatPaneID, manager.Width, manager.Height) {
		t.Fatal("chat pane left the layout tree")
	}
}

func TestProcessDoesNotCreatePaneAndANSIOutputRemainsStyled(t *testing.T) {
	manager := NewPaneManager(100, 30)
	if _, queued := manager.Add(Pane{ID: "process", Tool: "process"}); queued || manager.toolCount() != 0 {
		t.Fatal("process tool created a pane")
	}
	output := "\x1b[31mred output\x1b[0m"
	if rendered := paneBody(&Pane{Kind: "terminal", Content: output}, 60, 10, 0); rendered != output {
		t.Fatalf("terminal ANSI output changed: %q", rendered)
	}
}
