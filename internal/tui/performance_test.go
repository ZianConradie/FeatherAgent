package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/featheragent/featheragent/internal/tui/layout"
)

func TestAdaptivePaneCapacityTracksAvailableClientSize(t *testing.T) {
	cases := []struct {
		width, height int
		want          int
	}{
		{160, 40, 8},
		{120, 40, 8},
		{80, 24, 8},
		{100, 33, 8},
		{80, 17, 5},
		{60, 20, 5},
		{40, 12, 2},
		{200, 10, 3},
		{30, 8, 1},
	}
	for _, tc := range cases {
		m := NewPaneManager(tc.width, tc.height)
		if got := m.capacityLimit(); got != tc.want {
			t.Errorf("%dx%d capacity = %d, want %d", tc.width, tc.height, got, tc.want)
		}
	}
	small := NewPaneManager(30, 8)
	if _, queued := small.Add(Pane{ID: "tool", Tool: "read_file"}); !queued || len(small.Panes) != 1 {
		t.Fatalf("tiny client admitted a tool pane: visible=%d queued=%d", len(small.Panes), len(small.Queue))
	}
	large := NewPaneManager(400, 100)
	large.Max = 100
	if got := large.capacityLimit(); got != DefaultMaxPanes {
		t.Fatalf("hard maximum = %d, want %d", got, DefaultMaxPanes)
	}
}

func TestAdaptiveResizeQueuesExcessPanesAndRestoresThem(t *testing.T) {
	m := NewPaneManager(120, 40)
	original := make(map[layout.ID]string)
	for i := 0; i < DefaultMaxPanes-1; i++ {
		id := layout.ID(fmt.Sprintf("pane-%d", i))
		content := strings.Repeat(fmt.Sprintf("pane %d output\n", i), 20)
		original[id] = content
		if _, queued := m.Add(Pane{ID: id, Tool: "terminal", Kind: "terminal", Content: content, Status: PaneRunning}); queued {
			t.Fatalf("pane %d queued at full-size capacity", i)
		}
	}

	m.Resize(60, 20)
	limit := m.capacityLimit()
	if len(m.Panes) != limit || len(m.Queue) != DefaultMaxPanes-limit {
		t.Fatalf("after shrink visible=%d queue=%d limit=%d", len(m.Panes), len(m.Queue), limit)
	}
	if m.Panes[ChatPaneID] == nil {
		t.Fatal("shrink removed chat")
	}
	for _, request := range m.Queue {
		if request.Pane.Status != PaneRunning {
			t.Fatalf("queued pane %q cancelled or finalized: %+v", request.Pane.ID, request.Pane.Status)
		}
		if request.Pane.Content != original[request.Pane.ID] {
			t.Fatalf("queued pane %q lost content", request.Pane.ID)
		}
	}
	if !strings.Contains(m.Queue[0].Pane.Content, "output") {
		t.Fatal("queued pane content was not retained")
	}

	m.Resize(120, 40)
	if len(m.Queue) != 0 || len(m.Panes) != DefaultMaxPanes {
		t.Fatalf("after grow visible=%d queue=%d", len(m.Panes), len(m.Queue))
	}
	for id, content := range original {
		if m.Panes[id] == nil || m.Panes[id].Content != content || m.Panes[id].Status != PaneRunning {
			t.Fatalf("pane %q not restored intact: %+v", id, m.Panes[id])
		}
	}
}

func TestAdaptiveResizeAdmitsQueuedPaneWhenSpaceReturns(t *testing.T) {
	m := NewPaneManager(40, 12)
	m.Add(Pane{ID: "visible", Tool: "read_file"})
	m.Add(Pane{ID: "waiting", Tool: "read_file", Content: "waiting output"})
	if len(m.Queue) != 1 || m.Panes["waiting"] != nil {
		t.Fatalf("queue=%d waiting visible=%v", len(m.Queue), m.Panes["waiting"] != nil)
	}
	m.Resize(120, 40)
	if m.Panes["waiting"] == nil || len(m.Queue) != 0 {
		t.Fatalf("queued pane not admitted after grow: queue=%d", len(m.Queue))
	}
	if m.Panes["waiting"].Content != "waiting output" {
		t.Fatal("admitted pane lost its content")
	}
}

func TestAdaptiveCapacityKeepsChatAtLeastAsLargeAsToolPanes(t *testing.T) {
	for _, size := range [][2]int{{80, 17}, {60, 20}, {40, 12}, {100, 24}, {72, 24}} {
		m := NewPaneManager(size[0], size[1])
		for i := 0; i < m.capacityLimit()-1; i++ {
			m.Add(Pane{ID: layout.ID(fmt.Sprintf("tool-%d", i)), Tool: "read_file"})
		}
		chat, ok := m.Tree.Find(ChatPaneID, m.Width, m.Height)
		if !ok {
			t.Fatalf("%dx%d chat missing", size[0], size[1])
		}
		for _, leaf := range m.Tree.Leaves(m.Width, m.Height) {
			if chat.Area() < leaf.Rect.Area() {
				t.Fatalf("%dx%d chat area %d below %s area %d", size[0], size[1], chat.Area(), leaf.ID, leaf.Rect.Area())
			}
		}
	}
}

func TestChatRenderCacheInvalidatesOnContentAndWidth(t *testing.T) {
	pane := &Pane{ID: ChatPaneID, Tool: "chat", Kind: "chat", Blocks: []ChatBlock{
		{Kind: "message", Role: "user", Content: "**first** question"},
		{Kind: "message", Role: "assistant", Content: "first answer"},
	}}
	first := ansi.Strip(paneBodyAt(pane, 50, 20, -1, 0))
	if !strings.Contains(first, "first answer") {
		t.Fatalf("initial render = %q", first)
	}
	pane.Blocks[1].Content = "replacement answer with new content"
	second := ansi.Strip(paneBodyAt(pane, 50, 20, -1, 0))
	if strings.Contains(second, "first answer") || !strings.Contains(second, "replacement answer") {
		t.Fatalf("content change was not invalidated: %q", second)
	}
	narrow := ansi.Strip(paneBodyAt(pane, 20, 20, -1, 0))
	if narrow == second {
		t.Fatal("width change reused an old wrapping")
	}
	if !strings.Contains(narrow, "replacement") {
		t.Fatalf("narrow render = %q", narrow)
	}
}

func TestStressLongChatStreamingResizeAndSelection(t *testing.T) {
	model := New(nil)
	model.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	model.panes.Panes[ChatPaneID] = benchmarkChatPane(1000)
	model.panes.Panes[ChatPaneID].Scroll = -1
	model.chatFollow = true

	for i := 0; i < 40; i++ {
		model.appendChat(fmt.Sprintf("streamed_chunk_%d with **markdown**\n", i))
		if view := model.View(); !strings.Contains(ansi.Strip(view), fmt.Sprintf("streamed_chunk_%d", i)) {
			plain := ansi.Strip(view)
			at := strings.LastIndex(plain, "streamed_chunk")
			if at < 0 {
				at = 0
			}
			tail := plain[at:]
			if len(tail) > 1200 {
				tail = tail[:1200]
			}
			t.Fatalf("streamed chunk %d missing from view; nearest=%q", i, tail)
		}
	}
	for _, size := range [][2]int{{80, 24}, {160, 50}, {60, 20}, {120, 40}} {
		model.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		_ = model.View()
	}
	pane := model.panes.Panes[ChatPaneID]
	if pane.Scroll >= 0 {
		t.Fatal("follow mode stopped at the bottom")
	}
	model.Update(tea.KeyMsg{Type: tea.KeyPgUp})
	if pane.Scroll < 0 {
		t.Fatal("page up did not pause follow mode")
	}
	pane.Sel = &selection{Anchor: cellPos{Row: 2, Col: 0}, Focus: cellPos{Row: 4, Col: 3}}
	_ = model.View()
	pane.Sel = nil

	for i := 0; i < model.panes.capacityLimit()-1; i++ {
		model.panes.Add(Pane{ID: layout.ID(fmt.Sprintf("stress-%d", i)), Tool: "terminal", Kind: "terminal", Content: strings.Repeat("output\n", 500)})
	}
	if _, queued := model.panes.Add(Pane{ID: "stress-queued", Tool: "terminal", Kind: "terminal", Content: "queued"}); !queued {
		t.Fatal("excess pane was not queued")
	}
	if view := model.View(); view == "" {
		t.Fatal("view empty with panes and queue")
	}
	if len(pane.renderCache.chat) > len(pane.Blocks) {
		t.Fatalf("chat cache grew past block count: %d > %d", len(pane.renderCache.chat), len(pane.Blocks))
	}
	for i, entry := range pane.renderCache.chat {
		if len(entry.entries) > maxCachedBlockWidths {
			t.Fatalf("block %d cache has %d width variants", i, len(entry.entries))
		}
	}
}

func TestIdleTickIsSlowerAndActiveWorkKeepsOneSecondCadence(t *testing.T) {
	if got := tickIntervalFor(false); got != 5*time.Second {
		t.Fatalf("idle tick interval = %v", got)
	}
	if got := tickIntervalFor(true); got != time.Second {
		t.Fatalf("active tick interval = %v", got)
	}
	model := New(nil)
	if model.isActive() {
		t.Fatal("fresh idle model reported active work")
	}
	model.panes.Add(Pane{ID: "running", Tool: "terminal", Kind: "terminal", Status: PaneRunning})
	if !model.isActive() {
		t.Fatal("running pane did not keep the active tick cadence")
	}
	model.panes.Complete("running", "done", false, nil)
	if model.isActive() {
		t.Fatal("finished pane kept the active tick cadence")
	}
	t0 := time.Now()
	_, _ = model.Update(tickMsg(t0))
	if d := time.Since(t0); d > 20*time.Millisecond {
		t.Fatalf("active tick message processing took too long: %v", d)
	}
}

func TestChatViewportMatchesFullRenderWindow(t *testing.T) {
	pane := benchmarkChatPane(40)
	for _, width := range []int{30, 80, 120} {
		full := strings.Split(strings.TrimRight(renderChatPane(pane, width), "\n"), "\n")
		for _, offset := range []int{-1, 0, 5, 100, len(full)} {
			got := paneBodyAt(pane, width, 12, offset, 0)
			start := resolveScroll(offset, len(full), 12)
			end := min(len(full), start+12)
			want := ""
			if start < end {
				want = strings.Join(full[start:end], "\n")
			}
			if got != want {
				t.Fatalf("width=%d offset=%d viewport mismatch: got %q want %q", width, offset, got, want)
			}
		}
	}
}
