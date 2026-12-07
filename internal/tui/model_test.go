package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/tui/layout"
)

func TestChatScrollTracksViewportAndReturnsToFollow(t *testing.T) {
	model := New(nil)
	model.width, model.height = 80, 24
	model.panes.Resize(80, 17)
	model.appendChat(strings.Repeat("line\n\n", 60))

	model.Update(tea.KeyMsg{Type: tea.KeyPgUp})
	pane := model.panes.Panes[ChatPaneID]
	if pane.Scroll < 0 || pane.Scroll >= model.chatMaxScroll() {
		t.Fatalf("page up scroll = %d, max = %d", pane.Scroll, model.chatMaxScroll())
	}
	model.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	if !model.chatFollow || pane.Scroll != -1 {
		t.Fatalf("page down state = follow %v, offset %d", model.chatFollow, pane.Scroll)
	}
	model.Update(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonWheelUp, X: 1, Y: 1})
	if model.chatFollow || pane.Scroll < 0 {
		t.Fatalf("mouse wheel did not scroll chat: follow=%v offset=%d", model.chatFollow, pane.Scroll)
	}
}

func TestModelRendersStatusAndStreamsChatText(t *testing.T) {
	model := New(nil)
	model.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	model.handleEvent(agent.Event{Type: agent.EventTextDelta, Text: "**hello**"})
	view := model.View()
	for _, text := range []string{"hello", "mock", "context", "cost unknown", "ready", "panes 1/8 (0 tools)"} {
		if !strings.Contains(view, text) {
			t.Fatalf("view missing %q: %q", text, view)
		}
	}
}

func TestNestedClientSimulationHasIndependentPaneLifecycle(t *testing.T) {
	parent, child := New(nil), New(nil)
	for i := 0; i < DefaultMaxPanes-1; i++ {
		_, queued := child.panes.Add(Pane{ID: layout.ID(fmt.Sprintf("child-tool-%d", i)), Tool: "read_file"})
		if queued {
			t.Fatalf("child pane %d queued below its independent capacity", i)
		}
	}
	if got := len(child.panes.Panes); got != DefaultMaxPanes || child.panes.toolCount() != DefaultMaxPanes-1 || len(parent.panes.Panes) != 1 {
		t.Fatalf("child and parent pane state leaked: child=%d total/%d tools, parent=%d total", got, child.panes.toolCount(), len(parent.panes.Panes))
	}
	if _, queued := child.panes.Add(Pane{ID: "child-overflow", Tool: "read_file"}); !queued || len(child.panes.Queue) != 1 {
		t.Fatal("child eighth tool did not queue at its total-pane limit")
	}
	for i := 0; i < DefaultMaxPanes-1; i++ {
		_, queued := parent.panes.Add(Pane{ID: layout.ID(fmt.Sprintf("parent-tool-%d", i)), Tool: "read_file"})
		if queued {
			t.Fatalf("parent pane %d queued below its independent capacity", i)
		}
	}
	if len(parent.panes.Panes) != DefaultMaxPanes || len(parent.panes.Queue) != 0 {
		t.Fatalf("parent limit depended on child: total=%d queued=%d", len(parent.panes.Panes), len(parent.panes.Queue))
	}
}

func TestInputHistoryCompletionQueueSteeringAndCancellation(t *testing.T) {
	model := New(nil)
	model.input.SetValue("/")
	model.Update(tea.KeyMsg{Type: tea.KeyTab})
	if model.input.Value() != "/btw " {
		t.Fatalf("slash completion = %q", model.input.Value())
	}

	model.input.SetValue("")
	model.input.InsertString("first line\nsecond line")
	if model.input.Value() != "first line\nsecond line" {
		t.Fatalf("multiline input = %q", model.input.Value())
	}
	model.history = []string{"first", "second"}
	model.input.Reset()
	model.Update(tea.KeyMsg{Type: tea.KeyUp})
	if model.input.Value() != "second" {
		t.Fatalf("input history = %q", model.input.Value())
	}

	model.turnActive = true
	model.steering = make(chan string, 1)
	model.handleInput("/steer be concise")
	if got := <-model.steering; got != "be concise" {
		t.Fatalf("steering message = %q", got)
	}
	model.input.SetValue("queued request")
	model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if len(model.queued) != 1 || model.queued[0] != "queued request" {
		t.Fatalf("queued messages = %v", model.queued)
	}

	cancelled := false
	model.turnCancel = func() { cancelled = true }
	model.handleInput("/cancel")
	if !cancelled {
		t.Fatal("/cancel did not cancel the active turn")
	}
	cancelled = false
	model.lastEsc = time.Now()
	model.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if !cancelled {
		t.Fatal("second Esc did not cancel the active turn")
	}
	model.handleInput("/help")
	if model.overlay == "" {
		t.Fatal("/help did not open command overlay")
	}
}

func TestDiffHorizontalScrollingKeepsGuttersFixed(t *testing.T) {
	model := New(nil)
	model.panes.Resize(80, 20)
	if _, queued := model.panes.Add(Pane{ID: "diff-pane", Tool: "edit_file", Kind: "diff", Content: "@@ -12 +12 @@\n-oldvalue\n+newvalue"}); queued {
		t.Fatal("diff pane unexpectedly queued")
	}
	model.focus = "diff-pane"
	model.Update(tea.KeyMsg{Type: tea.KeyRight})
	if got := model.panes.Panes[model.focus].ScrollX; got != 1 {
		t.Fatalf("right arrow horizontal offset = %d, want 1", got)
	}
	model.Update(tea.KeyMsg{Type: tea.KeyLeft})
	if got := model.panes.Panes[model.focus].ScrollX; got != 0 {
		t.Fatalf("left arrow horizontal offset = %d, want 0", got)
	}
}

func TestPaneScrollingIsIndependentAndPageKeysUseViewport(t *testing.T) {
	model := New(nil)
	model.panes.Resize(100, 40)
	if _, queued := model.panes.Add(Pane{ID: "first", Tool: "terminal", Kind: "terminal", Content: strings.Repeat("line\n", 100)}); queued {
		t.Fatal("first pane unexpectedly queued")
	}
	if _, queued := model.panes.Add(Pane{ID: "second", Tool: "terminal", Kind: "terminal", Content: strings.Repeat("other\n", 100)}); queued {
		t.Fatal("second pane unexpectedly queued")
	}
	first, second := model.panes.Panes["first"], model.panes.Panes["second"]
	model.focus = first.ID

	model.Update(tea.KeyMsg{Type: tea.KeyUp})
	if first.Scroll < 0 || second.Scroll != -1 {
		t.Fatalf("up key scrolled panes together: first=%d second=%d", first.Scroll, second.Scroll)
	}
	beforePage := first.Scroll
	model.Update(tea.KeyMsg{Type: tea.KeyPgUp})
	if first.Scroll >= beforePage {
		t.Fatalf("page up moved only %d to %d", beforePage, first.Scroll)
	}
	afterPageUp := first.Scroll
	model.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	if first.Scroll <= afterPageUp || second.Scroll != -1 {
		t.Fatalf("page down did not advance only first pane: %d / %d", first.Scroll, second.Scroll)
	}
	for i := 0; i < 10 && first.Scroll >= 0; i++ {
		model.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	}
	if first.Scroll != -1 {
		t.Fatalf("page down did not clamp to bottom: %d", first.Scroll)
	}
	model.focus = second.ID
	model.Update(tea.KeyMsg{Type: tea.KeyPgUp})
	if second.Scroll < 0 || first.Scroll != -1 {
		t.Fatalf("second pane scroll changed first pane: %d / %d", first.Scroll, second.Scroll)
	}
	secondOffset := second.Scroll
	model.focus = first.ID
	model.Update(tea.KeyMsg{Type: tea.KeyPgUp})
	if first.Scroll < 0 || second.Scroll != secondOffset {
		t.Fatalf("first pane scroll changed second pane: %d / %d", first.Scroll, second.Scroll)
	}
}

func TestPaneFocusCyclingAndMouseSelection(t *testing.T) {
	model := New(nil)
	model.panes.Resize(80, 20)
	_, queued := model.panes.Add(Pane{ID: "tool-pane", Tool: "read_file"})
	if queued {
		t.Fatal("tool pane unexpectedly queued")
	}
	model.focusNext()
	if model.focus != "tool-pane" {
		t.Fatalf("tab focus = %q", model.focus)
	}
	model.focusAt(1, 19)
	if model.focus != ChatPaneID {
		t.Fatalf("mouse focus = %q, want chat", model.focus)
	}
}
