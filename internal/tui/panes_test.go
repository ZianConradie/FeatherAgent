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

func TestRunningPaneRetentionStartsAfterCompletion(t *testing.T) {
	now := time.Unix(100, 0)
	manager := NewPaneManager(120, 40)
	manager.Max = 8 // leave room for an extra queued-work slot; verify no premature expiry.
	manager.Timeout = time.Second
	manager.Now = func() time.Time { return now }
	if _, queued := manager.Add(Pane{ID: "long-tool", Tool: "terminal"}); queued {
		t.Fatal("tool pane unexpectedly queued")
	}
	// Simulate a tool running much longer than retention. It remains active,
	// has no retention timestamp, and cannot be evicted to admit other work.
	now = now.Add(10 * time.Second)
	if expired := manager.Expire(now); len(expired) != 0 {
		t.Fatalf("running pane expired: %v", expired)
	}
	if manager.Panes["long-tool"] == nil || !manager.Panes["long-tool"].VisibleAt.IsZero() {
		t.Fatal("running pane was removed or retention clock started prematurely")
	}
	if _, queued := manager.Add(Pane{ID: "other-tool", Tool: "read_file"}); queued {
		t.Fatal("second pane unexpectedly queued")
	}
	if manager.Panes["long-tool"] == nil {
		t.Fatal("running pane was evicted")
	}
	manager.Complete("long-tool", "finished", false, nil)
	completedAt := now
	if pane := manager.Panes["long-tool"]; pane == nil || pane.VisibleAt != completedAt {
		t.Fatal("retention timer did not start at completion")
	}
	if expired := manager.Expire(completedAt.Add(manager.Timeout - time.Nanosecond)); len(expired) != 0 {
		t.Fatalf("pane expired before retention elapsed: %v", expired)
	}
	if expired := manager.Expire(completedAt.Add(manager.Timeout)); len(expired) != 1 || expired[0] != "long-tool" {
		t.Fatalf("expired panes = %v, want long-tool at retention deadline", expired)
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

func TestConfiguredCapacityIncreaseResumesQueue(t *testing.T) {
	m := NewPaneManager(400, 100)
	m.SetMax(2)
	m.Add(Pane{ID: "running", Tool: "terminal"})
	m.Add(Pane{ID: "queued", Tool: "read_file"})
	if len(m.Queue) != 1 {
		t.Fatalf("queue=%d", len(m.Queue))
	}
	m.SetMax(3)
	if len(m.Queue) != 0 || m.Panes["queued"] == nil || m.capacityLimit() != 3 {
		t.Fatalf("increase failed: queue=%d visible=%d limit=%d", len(m.Queue), len(m.Panes), m.capacityLimit())
	}
}

func TestConfiguredCapacityDecreaseEvictsOldestOnly(t *testing.T) {
	m := NewPaneManager(400, 100)
	m.SetMax(6)
	m.Add(Pane{ID: "old", Tool: "read_file", Status: PaneCompleted, CreatedAt: time.Unix(1, 0)})
	m.Add(Pane{ID: "new", Tool: "read_file", Status: PaneCompleted, CreatedAt: time.Unix(2, 0)})
	m.Add(Pane{ID: "running", Tool: "terminal"})
	m.AddPersistent(Pane{ID: "protected", Tool: "todo"})
	m.SetMax(4)
	if m.Panes["old"] != nil || m.Panes["new"] == nil || m.Panes["running"] == nil || m.Panes["protected"] == nil {
		t.Fatalf("wrong eviction: %+v", m.Panes)
	}
}

func TestConfiguredPaneLimitsOneAndThirtyTwo(t *testing.T) {
	m := NewPaneManager(1000, 200)
	m.SetMax(1)
	if got := m.capacityLimit(); got != 1 {
		t.Fatalf("minimum limit=%d", got)
	}
	if _, queued := m.Add(Pane{ID: "blocked", Tool: "terminal"}); !queued {
		t.Fatal("limit 1 admitted tool alongside chat")
	}
	m.SetMax(32)
	if got := m.capacityLimit(); got != 32 {
		t.Fatalf("maximum limit=%d", got)
	}
	if got := m.Max; got != 32 {
		t.Fatalf("configured maximum=%d", got)
	}
	// The manager accepts the documented maximum; the existing layout tree
	// may still refuse a split when its integer rectangles cannot be divided.
	if _, queued := m.Add(Pane{ID: "max-admission", Tool: "terminal"}); queued {
		t.Fatal("configured maximum setting was not applied")
	}
}

func TestCapacityReductionLeavesProtectedPanesAndBlocksInsertions(t *testing.T) {
	m := NewPaneManager(400, 100)
	m.SetMax(4)
	m.Add(Pane{ID: "active", Tool: "terminal"})
	m.AddPersistent(Pane{ID: "persistent", Tool: "todo"})
	m.SetMax(1)
	if m.Panes["active"] == nil || m.Panes["persistent"] == nil || len(m.Panes) <= m.capacityLimit() {
		t.Fatalf("protected panes not retained: %+v", m.Panes)
	}
	if _, queued := m.Add(Pane{ID: "blocked", Tool: "read_file"}); !queued {
		t.Fatal("insertion admitted while protected panes exceed capacity")
	}
}
