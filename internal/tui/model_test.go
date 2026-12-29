package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/tools"
	"github.com/featheragent/featheragent/internal/tui/layout"
)

func assertSessionOverlayHighlightedOption(t *testing.T, model *Model, expectedID string) {
	if model.overlayOptions == nil {
		t.Fatalf("overlay options missing; overlay = %q", model.overlay)
	}
	expectedLine := -1
	for i, option := range model.overlayOptions {
		if option == expectedID {
			expectedLine = i
			break
		}
	}
	if expectedLine < 0 {
		t.Fatalf("expected session id %q missing from overlay options", expectedID)
	}
}

func assertSessionOverlayHighlightedIndex(t *testing.T, model *Model, expectedIndex int) {
	if model.overlayIndex != expectedIndex {
		t.Fatalf("highlighted index = %d, want %d", model.overlayIndex, expectedIndex)
	}
}

func indexOf(slice []string, value string) int {
	for i, item := range slice {
		if item == value {
			return i
		}
	}
	return -1
}
func onBoundsIndex(lenOptions int, expectedOffset int) int {
	if expectedOffset < 0 {
		return 0
	}
	if expectedOffset >= lenOptions {
		return lenOptions - 1
	}
	return expectedOffset
}

type staticTokenCounter int

func (c staticTokenCounter) CountRequest(string, []agent.Message, []agent.ToolSpec) int {
	return int(c)
}

type countingTokenCounter struct {
	calls int
	value int
}

func (c *countingTokenCounter) CountRequest(string, []agent.Message, []agent.ToolSpec) int {
	c.calls++
	return c.value
}

func TestNewRestoresStructuredChatHistory(t *testing.T) {
	runtime := &sessions.Runtime{Agent: agent.Runtime{History: []agent.Message{
		{Role: "user", Content: "restored question\nsecond line"},
		{Role: "assistant", Content: "restored answer"},
	}}}
	model := New(runtime)
	pane := model.panes.Panes[ChatPaneID]
	if len(pane.Blocks) != 2 || pane.Blocks[0].Role != "user" || pane.Blocks[0].Content != "restored question\nsecond line" || pane.Blocks[1].Role != "assistant" || pane.Blocks[1].Content != "restored answer" {
		t.Fatalf("restored structured messages = %+v", pane.Blocks)
	}
	rendered := paneBody(pane, 70, 20, -1)
	plain := ansi.Strip(rendered)
	if !strings.Contains(plain, "You") || !strings.Contains(plain, "restored question") || !strings.Contains(plain, "restored answer") {
		t.Fatalf("restored chat rendering lost role/content: %q", rendered)
	}
}

func TestNewRestoresHistoryIntoChatPane(t *testing.T) {
	runtime := &sessions.Runtime{Agent: agent.Runtime{History: []agent.Message{
		{Role: "user", Content: "earlier question"},
		{Role: "assistant", Content: "earlier answer"},
	}}}
	model := New(runtime)
	pane := model.panes.Panes[ChatPaneID]
	if pane == nil {
		t.Fatal("chat pane missing")
	}
	if !strings.Contains(ansi.Strip(renderChatPane(pane, 70)), "earlier question") || !strings.Contains(ansi.Strip(renderChatPane(pane, 70)), "earlier answer") {
		t.Fatalf("resumed chat pane content = %q", pane.Content)
	}
	if pane.Scroll != -1 {
		t.Fatalf("resumed chat pane did not follow the tail: scroll=%d", pane.Scroll)
	}
	if len(model.snapshot) != 2 {
		t.Fatalf("resumed context snapshot has %d messages, want 2", len(model.snapshot))
	}
}

func TestMockRuntimeStatusShowsMockMode(t *testing.T) {
	model := New(&sessions.Runtime{Agent: agent.Runtime{Provider: completedWorkerProvider{}, Model: "mock"}})
	model.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	view := ansi.Strip(model.View())
	if !strings.Contains(view, "mock · mode mock") {
		t.Fatalf("mock runtime status did not report mock mode: %q", view)
	}
}

func TestContextUsageLabelReportsTokensAndPercent(t *testing.T) {
	model := New(&sessions.Runtime{Agent: agent.Runtime{ContextWindow: 128000, Tokens: staticTokenCounter(32000)}})
	label := model.contextUsageLabel()
	if label != "context 32k/128k tokens (25%)" {
		t.Fatalf("context usage label = %q", label)
	}
	model.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	if view := model.View(); !strings.Contains(view, label) || strings.Contains(view, " chars") {
		t.Fatalf("status bar did not use context token usage %q: %q", label, view)
	}
}

func TestContextUsageCacheAndCompactionInvalidation(t *testing.T) {
	counter := &countingTokenCounter{value: 32000}
	model := New(&sessions.Runtime{Agent: agent.Runtime{ContextWindow: 200000, Tokens: counter}})
	if label := model.contextUsageLabel(); label != "context 32k/200k tokens (16%)" {
		t.Fatalf("initial label = %q", label)
	}
	if counter.calls != 1 {
		t.Fatalf("initial token counts = %d, want 1", counter.calls)
	}
	model.contextUsageLabel()
	model.contextUsageLabel()
	if counter.calls != 1 {
		t.Fatalf("cached label re-tokenized context %d times", counter.calls)
	}
	if model.contextUsageLevel() != contextUsageNormal {
		t.Fatalf("32k/200k level = %v, want normal", model.contextUsageLevel())
	}

	counter.value = 160000
	model.handleEvent(agent.Event{Type: agent.EventContextCompacted, Messages: []agent.Message{{Role: "system", Content: "automatic summary"}}})
	if label := model.contextUsageLabel(); label != "context 160k/200k tokens (80%)" {
		t.Fatalf("automatic compaction label = %q", label)
	}
	if counter.calls != 2 {
		t.Fatalf("automatic compaction token counts = %d, want 2", counter.calls)
	}
	if model.contextUsageLevel() != contextUsageWarning {
		t.Fatalf("160k/200k level = %v, want warning", model.contextUsageLevel())
	}

	counter.value = 185000
	model.handleEvent(agent.Event{Type: agent.EventContextSnapshot, Messages: []agent.Message{{Role: "system", Content: "updated snapshot"}}})
	if label := model.contextUsageLabel(); label != "context 185k/200k tokens (93%)" {
		t.Fatalf("updated snapshot label = %q", label)
	}
	if counter.calls != 3 {
		t.Fatalf("snapshot token counts = %d, want 3", counter.calls)
	}
	if model.contextUsageLevel() != contextUsageCritical {
		t.Fatalf("185k/200k level = %v, want critical", model.contextUsageLevel())
	}

	counter.value = 40000
	updated, _ := model.Update(compactMsg{result: agent.CompactionResult{
		Summary: "manual summary",
		Context: []agent.Message{{Role: "system", Content: "manual summary"}},
		Removed: 1,
	}})
	model = updated.(*Model)
	if label := model.contextUsageLabel(); label != "context 40k/200k tokens (20%)" {
		t.Fatalf("manual compaction label = %q", label)
	}
	if counter.calls != 4 {
		t.Fatalf("manual compaction token counts = %d, want 4", counter.calls)
	}
	if model.contextUsageLevel() != contextUsageNormal {
		t.Fatalf("40k/200k level = %v, want normal", model.contextUsageLevel())
	}
}

func TestModelSessionsOverlayTitlesTimestampsAndCurrentSelection(t *testing.T) {
	store := sessions.NewStore(t.TempDir())
	old, _ := os.Getwd()
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(old)

	first, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append(first.ID, sessions.Record{Type: "user_message", Content: "first user message"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(first.ID, sessions.Record{Type: "assistant_delta", Content: "answer"}); err != nil {
		t.Fatal(err)
	}

	second, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append(second.ID, sessions.Record{Type: "user_message", Content: "second user message"}); err != nil {
		t.Fatal(err)
	}

	empty, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append(empty.ID, sessions.Record{Type: "assistant_delta", Content: "only answer"}); err != nil {
		t.Fatal(err)
	}

	model := New(nil)
	model.runtime = &sessions.Runtime{
		Session: sessions.Metadata{ID: first.ID},
		Store:   store,
	}
	openSessionsAndWait(model)
	loadAllTestPreviews(model)
	if !strings.Contains(model.overlay, "first user message") {
		t.Fatalf("overlay missing first session title: %q", model.overlay)
	}
	if !strings.Contains(model.overlay, "second user message") {
		t.Fatalf("overlay missing second session title: %q", model.overlay)
	}
	if strings.Contains(model.overlay, "empty") {
		t.Fatalf("overlay should not include empty session: %q", model.overlay)
	}
	if !strings.Contains(model.overlay, first.ID) {
		t.Fatalf("overlay missing first session id: %q", model.overlay)
	}
	if !strings.Contains(model.overlay, second.ID) {
		t.Fatalf("overlay missing second session id: %q", model.overlay)
	}

	if !strings.Contains(model.overlay, first.CreatedAt.In(timeZone()).Format("2006-01-02 15:04:05")) {
		t.Fatalf("overlay missing first session local timestamp: %q", model.overlay)
	}

	assertSessionOverlayHighlightedOption(t, model, first.ID)
	if idx := indexOf(model.overlayOptions, first.ID); idx < 0 {
		t.Fatalf("current session id %q missing from overlay options", first.ID)
	} else if model.overlayIndex != idx {
		t.Fatalf("selected index = %d, want %d for current session %q", model.overlayIndex, idx, first.ID)
	}

	lines := strings.Split(model.overlay, "\n")
	if len(lines) < 2 {
		t.Fatalf("overlay lines = %d, want at least 2", len(lines))
	}
	selectedLine := -1
	for i, line := range lines {
		if strings.Contains(line, first.ID) {
			selectedLine = i
			break
		}
	}
	if selectedLine < 0 {
		t.Fatalf("overlay missing first session id: %q", model.overlay)
	}
	if !strings.Contains(lines[selectedLine], selectedStyle.Render(first.ID)) {
		t.Fatalf("selected session line not highlighted: %q", lines[selectedLine])
	}
}

func TestModelSessionsOverlayEmptyWhenNoSessions(t *testing.T) {
	store := sessions.NewStore(t.TempDir())
	old, _ := os.Getwd()
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(old)

	model := New(nil)
	model.runtime = &sessions.Runtime{
		Session: sessions.Metadata{ID: ""},
		Store:   store,
	}
	openSessionsAndWait(model)

	if model.overlay == "" {
		t.Fatal("overlay should still have some content when there are no sessions")
	}
	if strings.Contains(model.overlay, "first user message") {
		t.Fatalf("overlay should be empty when there are no user sessions: %q", model.overlay)
	}
}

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
	for _, text := range []string{"hello", "unknown · mode unknown · permissions unknown", "context 0 tokens", "cost unknown", "● READY", fmt.Sprintf("panes 1/%d (0 tools)", model.panes.capacityLimit())} {
		if !strings.Contains(view, text) {
			t.Fatalf("view missing %q: %q", text, view)
		}
	}
	if strings.Contains(view, " chars") {
		t.Fatalf("view still shows character count: %q", view)
	}
}

func TestStartTurnClearsCompletedPanesAndQueuedOrdinaryPanes(t *testing.T) {
	model := New(&sessions.Runtime{})
	model.panes.Add(Pane{ID: "done", Tool: "read_file", Kind: "code"})
	model.panes.Complete("done", "completed output", false, nil)
	model.panes.Add(Pane{ID: "failed", Tool: "terminal", Kind: "terminal"})
	model.panes.Complete("failed", "failed output", true, nil)
	model.panes.Add(Pane{ID: "running", Tool: "terminal", Kind: "terminal"})
	model.panes.Add(Pane{ID: "subagent", Tool: "subagent", Kind: "subagent"})
	model.panes.Complete("subagent", "finished subagent", false, nil)
	model.panes.AddPersistent(Pane{ID: "todo", Tool: "todo", Kind: "todo", Content: "tasks"})
	model.panes.Queue = append(model.panes.Queue,
		PaneRequest{Pane: Pane{ID: "queued-done", Tool: "read_file", Kind: "code", Status: PaneCompleted}},
		PaneRequest{Pane: Pane{ID: "queued-failed", Tool: "terminal", Kind: "terminal", Status: PaneFailed}},
		PaneRequest{Pane: Pane{ID: "queued-running", Tool: "terminal", Kind: "terminal", Status: PaneRunning}},
		PaneRequest{Pane: Pane{ID: "queued-subagent", Tool: "subagent", Kind: "subagent", Status: PaneRunning}},
	)
	model.callPanes["call-done"] = "done"

	if cmd := model.startTurn("next turn"); cmd == nil {
		t.Fatal("startTurn did not begin a turn")
	}
	for _, id := range []layout.ID{"done", "failed"} {
		if model.panes.Panes[id] != nil {
			t.Fatalf("completed pane %q survived the new turn", id)
		}
	}
	if _, ok := model.callPanes["call-done"]; ok {
		t.Fatal("call pane mapping survived pane cleanup")
	}
	for _, id := range []layout.ID{ChatPaneID, "running", "subagent", "todo", "queued-running"} {
		if model.panes.Panes[id] == nil {
			t.Fatalf("pane %q was removed", id)
		}
	}
	for _, request := range model.panes.Queue {
		switch request.Pane.ID {
		case "queued-done", "queued-failed":
			t.Fatalf("queued completed or failed pane %q survived the new turn", request.Pane.ID)
		case "queued-subagent", "queued-running":
			// Running work and subagent clients remain valid.
		}
	}
	if !model.panes.Tree.Contains(ChatPaneID, model.panes.Width, model.panes.Height) {
		t.Fatal("chat pane left the layout after cleanup")
	}
	model.turnCancel()
	for range model.turnEvents {
	}
	<-model.turnResult
}

func TestQueuedUserMessageDefersPaneCleanupUntilTurnBegins(t *testing.T) {
	model := New(&sessions.Runtime{})
	model.panes.Add(Pane{ID: "done", Tool: "read_file", Kind: "code"})
	model.panes.Complete("done", "completed output", false, nil)
	model.turnActive = true

	model.handleInput("queued next turn")
	if model.panes.Panes["done"] == nil {
		t.Fatal("queued message cleaned panes before its turn began")
	}
	if len(model.queued) != 1 {
		t.Fatalf("queued messages = %v", model.queued)
	}

	updated, _ := model.Update(resultMsg{result: agent.Result{Text: "done"}})
	model = updated.(*Model)
	if model.panes.Panes["done"] != nil {
		t.Fatal("completed pane survived the queued turn beginning")
	}
	if len(model.queued) != 0 || !model.turnActive {
		t.Fatalf("queued turn state = queued %v active %v", model.queued, model.turnActive)
	}
	if model.turnCancel == nil || model.turnEvents == nil || model.turnResult == nil {
		t.Fatal("queued turn did not start its runtime")
	}
	model.turnCancel()
	for range model.turnEvents {
	}
	<-model.turnResult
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

	model.handleInput("/help")
	if model.overlay == "" {
		t.Fatal("/help did not open command overlay")
	}
	model.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if model.overlay != "" {
		t.Fatalf("Esc did not close the command overlay: %q", model.overlay)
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
		t.Fatalf("second pane scroll changed first pane: %d / %d", second.Scroll, first.Scroll)
	}
	secondOffset := second.Scroll
	model.focus = first.ID
	model.Update(tea.KeyMsg{Type: tea.KeyPgUp})
	if first.Scroll < 0 || second.Scroll != secondOffset {
		t.Fatalf("first pane scroll changed second pane: %d / %d", first.Scroll, second.Scroll)
	}
}

func TestSessionsOverlayNavigatesWithKeyEvents(t *testing.T) {
	store := sessions.NewStore(t.TempDir())
	old, _ := os.Getwd()
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(old)

	first, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append(first.ID, sessions.Record{Type: "user_message", Content: "first user message"}); err != nil {
		t.Fatal(err)
	}

	second, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append(second.ID, sessions.Record{Type: "user_message", Content: "second user message"}); err != nil {
		t.Fatal(err)
	}

	model := New(nil)
	model.runtime = &sessions.Runtime{
		Session: sessions.Metadata{ID: first.ID},
		Store:   store,
	}
	model.handleInput("/sessions")

	assertSessionOverlayHighlightedOption(t, model, first.ID)
	assertSessionOverlayHighlightedIndex(t, model, indexOf(model.overlayOptions, first.ID))

	if model.overlayOptions[0] != second.ID {
		t.Fatal("newest session must appear first")
	}

	model.Update(tea.KeyMsg{Type: tea.KeyDown})
	assertSessionOverlayHighlightedIndex(t, model, 1)

	model.Update(tea.KeyMsg{Type: tea.KeyUp})
	assertSessionOverlayHighlightedIndex(t, model, 0)

	model.Update(tea.KeyMsg{Type: tea.KeyDown})
	assertSessionOverlayHighlightedIndex(t, model, 1)

	model.Update(tea.KeyMsg{Type: tea.KeyUp})
	assertSessionOverlayHighlightedIndex(t, model, 0)

	// Enter resumes the selected session and closes the overlay.
	model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if model.overlay != "" {
		t.Fatalf("overlay did not close after Enter: %q", model.overlay)
	}
	if model.runtime.Session.ID != second.ID {
		t.Fatalf("resume target = %q, want %q", model.runtime.Session.ID, second.ID)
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

func TestClientWorkerInteractionsQueueAndFocusIsolation(t *testing.T) {
	m := New(nil)
	m.width, m.height = 80, 24
	m.executionSession = "session-a"
	m.clientPendingByAgent = map[string][]client.Interaction{}
	a, b := layout.ID("subagent-a"), layout.ID("subagent-b")
	m.nestedIDs = map[layout.ID]string{a: "worker-a", b: "worker-b"}
	m.panes.Add(Pane{ID: a, Kind: "subagent"})
	m.panes.Add(Pane{ID: b, Kind: "subagent"})
	approval := client.Interaction{ID: "session-a/turn/1", SessionID: "session-a", TurnID: "turn", AgentID: "worker-a", Kind: "approval", ToolName: "shell"}
	clarification := client.Interaction{ID: "session-a/subagent-worker-b/2", SessionID: "session-a", TurnID: "subagent-worker-b", AgentID: "worker-b", Kind: "clarification", Questions: []client.Question{{Question: "choose", Options: []string{"yes", "no"}}}}
	m.showClientInteraction(approval)
	m.showClientInteraction(clarification)
	if m.pendingClientInteraction != nil {
		t.Fatal("worker prompt displayed while chat focused")
	}
	if len(m.clientPendingByAgent["worker-a"]) != 1 || len(m.clientPendingByAgent["worker-b"]) != 1 {
		t.Fatal("simultaneous prompts not independently queued")
	}
	m.focus = a
	m.activateFocusedClientInteraction()
	if m.pendingClientInteraction == nil || m.pendingClientInteraction.ID != approval.ID || m.approval == nil {
		t.Fatal("focused worker approval not presented")
	}
	m.focus = b
	m.activateFocusedClientInteraction()
	if m.pendingClientInteraction == nil || m.pendingClientInteraction.ID != clarification.ID || m.clarification == nil {
		t.Fatal("focused worker clarification not presented")
	}
	m.focus = a
	m.activateFocusedClientInteraction()
	if m.pendingClientInteraction == nil || m.pendingClientInteraction.ID != approval.ID {
		t.Fatal("switching focus did not restore worker A prompt")
	}
	foreign := approval
	foreign.ID = "foreign"
	foreign.SessionID = "session-b"
	before := len(m.clientPendingByAgent["worker-a"])
	m.showClientInteraction(foreign)
	if len(m.clientPendingByAgent["worker-a"]) != before {
		t.Fatal("foreign session interaction accepted")
	}
	m.focus = ChatPaneID
	if handled, _ := m.handleClientInteractionKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}}); !handled || m.pendingClientInteraction == nil {
		t.Fatal("non-focused worker response not blocked")
	}
	// Snapshot/reattachment invokes the same presentation queue.
	m.pendingClientInteraction = nil
	m.clientPendingByAgent = map[string][]client.Interaction{}
	m.applyClientSnapshot(client.Snapshot{Interactions: []client.Interaction{approval, clarification}})
	if len(m.clientPendingByAgent["worker-a"]) != 1 || len(m.clientPendingByAgent["worker-b"]) != 1 {
		t.Fatal("snapshot did not restore pending workers")
	}
}

func TestClientPermissionInteractionDecodesGatewayJSONFields(t *testing.T) {
	model := New(nil)
	model.width, model.height = 100, 30
	model.executionSession = "session-permission"
	payload, err := json.Marshal(gateway.Interaction{
		ID:        "session-permission/turn-1/1",
		SessionID: "session-permission",
		TurnID:    "turn-1",
		Kind:      gateway.InteractionApproval,
		ToolName:  "write_file",
		Reason:    "manual mode requires approval for every tool call",
		Arguments: `{"path":"calc.go","content":"package calc"}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	model.consumeClientEvent(client.Event{
		SessionID: "session-permission",
		Sequence:  1,
		Event:     agent.Event{Type: agent.EventInteractionRequested, Data: payload},
	})
	if model.approval == nil || model.approval.Info.ToolName != "write_file" {
		t.Fatalf("approval details were lost during gateway event decoding: %+v", model.approval)
	}
	for _, want := range []string{"write_file", "manual mode requires approval", `"path":"calc.go"`, `"content":"package calc"`} {
		if !strings.Contains(model.overlay, want) {
			t.Errorf("permission overlay missing %q: %s", want, model.overlay)
		}
	}
}

func TestChatAssistantStandaloneYouLineIsNotStyledAsUser(t *testing.T) {
	model := New(nil)
	model.width, model.height = 80, 24
	text := "Here is the transcript:\nYou\nsaid hello"
	model.handleEvent(agent.Event{Type: agent.EventTextDelta, Text: text})
	pane := model.panes.Panes[ChatPaneID]
	if len(pane.Blocks) != 1 || pane.Blocks[0].Role != "assistant" || pane.Blocks[0].Content != text {
		t.Fatalf("assistant message structure changed: %+v", pane.Blocks)
	}
	rendered := paneBody(pane, 70, 20, -1)
	if strings.Count(rendered, "You") != 1 {
		t.Fatalf("standalone assistant You line was treated as a user label: %q", rendered)
	}
}

func TestChatDistinguishesUserAndAssistantMarkdownAndRestoresHistory(t *testing.T) {
	model := New(nil)
	model.width, model.height = 100, 40
	model.addChatMessage("user", "**hello**\n\nSecond paragraph")
	model.handleEvent(agent.Event{Type: agent.EventTextDelta, Text: "Assistant reply"})
	pane := model.panes.Panes[ChatPaneID]
	plain := ansi.Strip(renderChatPane(pane, 70))
	if !strings.Contains(plain, "You") || !strings.Contains(plain, "hello") || !strings.Contains(plain, "Assistant reply") {
		t.Fatalf("chat content lost role/markdown: %q", plain)
	}
	rendered := paneBody(pane, 70, 20, -1)
	if !strings.Contains(rendered, "hello") || !strings.Contains(rendered, "Assistant") {
		t.Fatalf("chat markdown missing: %q", rendered)
	}
	if !strings.Contains(rendered, "You") || strings.Contains(rendered, "[USER]") {
		t.Fatalf("user label rendering incorrect: %q", rendered)
	}
	if len(pane.Blocks) != 2 ||
		pane.Blocks[0].Role != "user" ||
		pane.Blocks[0].Content != "**hello**\n\nSecond paragraph" ||
		pane.Blocks[1].Role != "assistant" {
		t.Fatalf("incorrect structured messages: %+v", pane.Blocks)
	}
	if !strings.Contains(ansi.Strip(rendered), "Second paragraph") {
		t.Fatal("multiline user message lost content")
	}
	plain = ansi.Strip(rendered)
	lines := strings.Split(plain, "\n")
	for i, line := range lines {
		if strings.Contains(line, "Second paragraph") && !strings.Contains(rendered, "Second paragraph") {
			t.Fatal("multiline background styling lost second paragraph")
		}
		if strings.Contains(line, "Second paragraph") && i == 0 {
			t.Fatal("multiline message unexpectedly collapsed onto one line")
		}
	}
	if !strings.Contains(rendered, "\x1b[") {
		t.Fatal("multiline user message has no styled background")
	}
	if pane.Scroll != -1 {
		t.Fatalf("chat stopped following output: %d", pane.Scroll)
	}
}

func TestAgentStatusTracksRuntimeEventsAndSpinner(t *testing.T) {
	m := New(nil)
	m.width, m.height = 100, 30
	for _, tc := range []struct {
		event agent.EventType
		want  string
	}{{agent.EventStarted, "THINKING"}, {agent.EventToolStarted, "WORKING"}, {agent.EventPermissionAsked, "WAITING"}, {agent.EventCompleted, "COMPLETED"}, {agent.EventFailed, "FAILED"}, {agent.EventCancelled, "CANCELLED"}} {
		m.handleEvent(agent.Event{Type: tc.event})
		if m.agentState != tc.want {
			t.Fatalf("event %s state=%s want %s", tc.event, m.agentState, tc.want)
		}
	}
	m.agentState = "THINKING"
	before := m.spinnerFrame
	_, _ = m.Update(tickMsg(time.Now()))
	if m.spinnerFrame == before {
		t.Fatal("spinner did not animate")
	}
	m.agentState = "READY"
	m.status = "ready"
	view := ansi.Strip(m.View())
	if strings.Count(view, "● READY") != 1 || strings.Contains(view, " · ready") {
		t.Fatalf("incorrect activity indicator: %q", view)
	}
	m.status = "selection copied"
	if !strings.Contains(m.View(), "selection copied") {
		t.Fatal("useful notification absent from view")
	}
}

func TestReasoningBlocksStreamAndToggleIndependently(t *testing.T) {
	m := New(nil)
	m.handleEvent(agent.Event{Type: agent.EventReasoningDelta, Text: "first"})
	p := m.panes.Panes[ChatPaneID]
	if len(p.Blocks) != 1 || !p.Blocks[0].Expanded {
		t.Fatalf("stream block %+v", p.Blocks)
	}
	m.handleEvent(agent.Event{Type: agent.EventReasoningDone})
	if p.Blocks[0].Expanded {
		t.Fatal("did not collapse")
	}
	p.Blocks[0].Expanded = true
	p.Blocks[0].Manual = true
	m.handleEvent(agent.Event{Type: agent.EventReasoningDelta, Text: "second"})
	if len(p.Blocks) != 2 || !p.Blocks[1].Expanded {
		t.Fatalf("chronology %+v", p.Blocks)
	}
	m.handleEvent(agent.Event{Type: agent.EventCancelled})
	if !p.Blocks[1].Finished || !p.Blocks[0].Expanded {
		t.Fatalf("cancel/manual persistence %+v", p.Blocks)
	}
	if !strings.Contains(renderChatPane(p, 70), "Thought for") {
		t.Fatal("duration heading missing")
	}
}

func TestReasoningDoesNotBreakNormalProviderText(t *testing.T) {
	m := New(nil)
	m.handleEvent(agent.Event{Type: agent.EventTextDelta, Text: "ordinary answer"})
	p := m.panes.Panes[ChatPaneID]
	if strings.Contains(renderChatPane(p, 70), "Thought for") || len(p.Blocks) != 1 || p.Blocks[0].Kind != "message" {
		t.Fatal("fabricated reasoning for normal text provider")
	}
}

func TestReasoningHeadingClickToggleUsesRenderedRows(t *testing.T) {
	m := New(nil)
	m.width, m.height = 100, 40
	m.panes.Resize(100, 33)
	m.handleEvent(agent.Event{Type: agent.EventReasoningDelta, Text: "trace"})
	m.handleEvent(agent.Event{Type: agent.EventReasoningDone})
	p := m.panes.Panes[ChatPaneID]
	rows := paneBodySource(p, 70)
	idx := -1
	for i, r := range rows {
		if r.thoughtIndex == 0 {
			idx = i
			break
		}
	}
	if idx < 0 {
		t.Fatal("reasoning heading metadata missing")
	}
	drag, ok := m.captureBodyDrag(3, 3+idx)
	if !ok {
		t.Fatal("heading is not in chat body")
	}
	if !m.toggleThoughtAt(3, drag.y0+idx) {
		t.Fatal("heading click was not handled")
	}
	if !p.Blocks[0].Expanded {
		t.Fatal("successful click did not expand block")
	}
}

func TestAssistantTextDeltasRenderAsCompleteAuthoritativeBlock(t *testing.T) {
	m := New(nil)
	m.width, m.height = 90, 30
	for _, part := range []string{"response ", "with ", "multiple deltas"} {
		m.handleEvent(agent.Event{Type: agent.EventTextDelta, Text: part})
	}
	p := m.panes.Panes[ChatPaneID]
	rendered := ansi.Strip(paneBody(p, 70, 20, -1))
	if !strings.Contains(rendered, "response with multiple deltas") {
		t.Fatalf("streamed content missing from actual rendered chat: %q", rendered)
	}
	if len(p.Blocks) != 1 || p.Blocks[0].Content != "response with multiple deltas" {
		t.Fatalf("authoritative block=%+v", p.Blocks)
	}
}

func TestCollapsingReasoningPreservesVisibleContentAtActualWidth(t *testing.T) {
	m := New(nil)
	m.width, m.height = 52, 24
	m.panes.Resize(52, 17)
	m.chatFollow = false
	p := m.panes.Panes[ChatPaneID]
	thought := strings.Repeat(strings.Repeat("detail ", 10)+"\n", 6)
	p.Blocks = []ChatBlock{
		{Kind: "reasoning", Content: thought, Expanded: true, StartedAt: time.Now()},
		{Kind: "message", Role: "assistant", Content: strings.Repeat("visible content line\n", 40)},
	}
	width, height, _ := m.chatMetrics()
	bodyRows := reasoningBodyRowCount(p.Blocks[0], width)
	p.Scroll = bodyRows + 1
	before := ansi.Strip(paneBody(p, width, height, p.Scroll))
	if !strings.Contains(before, "visible content") {
		t.Fatalf("test viewport did not start in the message body: %q", before)
	}
	m.changeBlockExpansion(p, 0, false)
	if p.Blocks[0].Expanded {
		t.Fatal("reasoning block did not collapse")
	}
	after := ansi.Strip(paneBody(p, width, height, p.Scroll))
	if before != after {
		t.Fatalf("collapse changed the visible content\nbefore=%q\nafter=%q\nscroll=%d", before, after, p.Scroll)
	}
}

func TestStreamingFinalizesReasoningBeforeTextAndToolEvents(t *testing.T) {
	m := New(nil)
	m.width, m.height = 100, 30
	m.handleEvent(agent.Event{Type: agent.EventReasoningDelta, Text: "first"})
	m.handleEvent(agent.Event{Type: agent.EventTextDelta, Text: "answer one"})
	m.handleEvent(agent.Event{Type: agent.EventReasoningDelta, Text: "second"})
	m.handleEvent(agent.Event{Type: agent.EventToolStarted})
	p := m.panes.Panes[ChatPaneID]
	if len(p.Blocks) != 3 {
		t.Fatalf("block chronology = %+v", p.Blocks)
	}
	if p.Blocks[0].Kind != "reasoning" || !p.Blocks[0].Finished || p.Blocks[0].Expanded {
		t.Fatalf("first reasoning block not finalized: %+v", p.Blocks[0])
	}
	if p.Blocks[1].Kind != "message" || p.Blocks[1].Content != "answer one" {
		t.Fatalf("assistant text block = %+v", p.Blocks[1])
	}
	if p.Blocks[2].Kind != "reasoning" || !p.Blocks[2].Finished {
		t.Fatalf("reasoning was not finalized before tool start: %+v", p.Blocks[2])
	}
}

func TestStreamingDoesNotRenderFullChatAtFixedWidth(t *testing.T) {
	m := New(nil)
	m.width, m.height = 100, 30
	m.panes.Resize(100, 20)
	p := m.panes.Panes[ChatPaneID]
	m.handleEvent(agent.Event{Type: agent.EventTextDelta, Text: strings.Repeat("x", 90)})
	if p.Content != "" {
		t.Fatalf("streamed delta eagerly rendered the full chat: %q", p.Content)
	}
	countRows := func(width int) int {
		count := 0
		for _, row := range paneBodySource(p, width) {
			if strings.Contains(ansi.Strip(row.full()), "x") {
				count++
			}
		}
		return count
	}
	if rows := countRows(100); rows != 1 {
		t.Fatalf("content did not wrap at the actual viewport width: %d rows", rows)
	}
	if rows := countRows(80); rows != 2 {
		t.Fatalf("width-80 control did not wrap as expected: %d rows", rows)
	}
}

func TestNewRestoresReasoningBlocksFromPersistedSessionWithoutDuplicates(t *testing.T) {
	store := sessions.NewStore(t.TempDir())
	meta, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range []sessions.Record{
		{Type: "user_message", Content: "question"},
		{Type: "reasoning_block", Content: "first thought", Duration: 2 * time.Second},
		{Type: "assistant_delta", Content: "answer one"},
		{Type: "reasoning_block", Content: "second thought", Duration: 1500 * time.Millisecond},
		{Type: "assistant_delta", Content: "answer two"},
	} {
		if err := store.Append(meta.ID, record); err != nil {
			t.Fatal(err)
		}
	}
	rt, err := sessions.Resume(store, meta.ID, agent.Runtime{})
	if err != nil {
		t.Fatal(err)
	}
	m := New(rt)
	p := m.panes.Panes[ChatPaneID]
	if len(p.Blocks) != 5 {
		t.Fatalf("restored blocks = %+v", p.Blocks)
	}
	if p.Blocks[0].Kind != "message" || p.Blocks[0].Role != "user" || p.Blocks[0].Content != "question" {
		t.Fatalf("restored user block = %+v", p.Blocks[0])
	}
	if p.Blocks[1].Kind != "reasoning" || p.Blocks[1].Content != "first thought" || p.Blocks[1].Duration != 2*time.Second || !p.Blocks[1].Finished {
		t.Fatalf("first reasoning block = %+v", p.Blocks[1])
	}
	if p.Blocks[2].Role != "assistant" || p.Blocks[2].Content != "answer one" {
		t.Fatalf("first assistant block = %+v", p.Blocks[2])
	}
	if p.Blocks[3].Kind != "reasoning" || p.Blocks[3].Content != "second thought" || p.Blocks[3].Duration != 1500*time.Millisecond || !p.Blocks[3].Finished {
		t.Fatalf("second reasoning block = %+v", p.Blocks[3])
	}
	if p.Blocks[4].Role != "assistant" || p.Blocks[4].Content != "answer two" {
		t.Fatalf("second assistant block = %+v", p.Blocks[4])
	}
	plain := ansi.Strip(renderChatPane(p, 70))
	if strings.Count(plain, "question") != 1 || strings.Count(plain, "answer one") != 1 || strings.Count(plain, "answer two") != 1 {
		t.Fatalf("restored history was duplicated: %q", plain)
	}
	if !strings.Contains(plain, "Thought for 2.0s") || !strings.Contains(plain, "Thought for 1.5s") {
		t.Fatalf("restored reasoning durations missing: %q", plain)
	}
	if strings.Contains(plain, "first thought") || strings.Contains(plain, "second thought") {
		t.Fatalf("restored reasoning should start collapsed: %q", plain)
	}
}

func TestRebindRuntimeReplacesChatWithoutDuplicatingHistory(t *testing.T) {
	firstStore := sessions.NewStore(t.TempDir())
	firstMeta, err := firstStore.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := firstStore.Append(firstMeta.ID, sessions.Record{Type: "user_message", Content: "only first"}); err != nil {
		t.Fatal(err)
	}
	secondStore := sessions.NewStore(t.TempDir())
	secondMeta, err := secondStore.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range []sessions.Record{
		{Type: "user_message", Content: "only second"},
		{Type: "reasoning_block", Content: "second thought", Duration: time.Second},
		{Type: "assistant_delta", Content: "second answer"},
	} {
		if err := secondStore.Append(secondMeta.ID, record); err != nil {
			t.Fatal(err)
		}
	}
	first, err := sessions.Resume(firstStore, firstMeta.ID, agent.Runtime{})
	if err != nil {
		t.Fatal(err)
	}
	second, err := sessions.Resume(secondStore, secondMeta.ID, agent.Runtime{})
	if err != nil {
		t.Fatal(err)
	}
	m := New(first)
	m.width, m.height = 100, 30
	m.rebindRuntime(second)
	p := m.panes.Panes[ChatPaneID]
	if len(p.Blocks) != 3 {
		t.Fatalf("switched chat blocks = %+v", p.Blocks)
	}
	plain := ansi.Strip(renderChatPane(p, 70))
	if strings.Contains(plain, "only first") {
		t.Fatalf("previous session history leaked into switched chat: %q", plain)
	}
	if strings.Count(plain, "only second") != 1 || strings.Count(plain, "second answer") != 1 || !strings.Contains(plain, "Thought for 1.0s") {
		t.Fatalf("switched chat history incorrect: %q", plain)
	}
	if p.Content != "" {
		t.Fatalf("restored chat rendered eagerly: %q", p.Content)
	}
}

func TestTodoIsolationAcrossSessionsSwitchingRestorationAndNewSessions(t *testing.T) {
	workDir := t.TempDir()
	store := sessions.NewStore(t.TempDir())
	firstMeta, err := store.Create(workDir)
	if err != nil {
		t.Fatal(err)
	}
	secondMeta, err := store.Create(workDir)
	if err != nil {
		t.Fatal(err)
	}
	todo, err := tools.NewTodoToolFor(workDir, firstMeta.ID)
	if err != nil {
		t.Fatal(err)
	}
	registry, err := agent.NewRegistry(todo)
	if err != nil {
		t.Fatal(err)
	}
	first := &sessions.Runtime{Agent: agent.Runtime{Registry: registry}, Store: store, Session: firstMeta}
	writeTodo := func(raw string) {
		t.Helper()
		if _, err := todo.Execute(context.Background(), json.RawMessage(raw)); err != nil {
			t.Fatal(err)
		}
	}
	writeTodo(`{"todos":[{"id":"a","content":"alpha task","status":"in_progress"}]}`)

	model := New(first)
	model.width, model.height = 100, 30
	pane := model.panes.Panes[todoPaneID]
	if pane == nil || !strings.Contains(pane.Content, "alpha task") {
		t.Fatalf("first session todo pane = %+v", pane)
	}

	second, err := sessions.Resume(store, secondMeta.ID, first.Agent)
	if err != nil {
		t.Fatal(err)
	}
	model.rebindRuntime(second)
	if model.panes.Panes[todoPaneID] != nil {
		t.Fatal("new session inherited the previous session's todo pane")
	}
	writeTodo(`{"todos":[{"id":"b","content":"beta task","status":"pending"}]}`)
	model.restoreTodo()
	pane = model.panes.Panes[todoPaneID]
	if pane == nil || !strings.Contains(pane.Content, "beta task") || strings.Contains(pane.Content, "alpha task") {
		t.Fatalf("second session todo pane = %+v", pane)
	}

	firstAgain, err := sessions.Resume(store, firstMeta.ID, first.Agent)
	if err != nil {
		t.Fatal(err)
	}
	model.rebindRuntime(firstAgain)
	pane = model.panes.Panes[todoPaneID]
	if pane == nil || !strings.Contains(pane.Content, "alpha task") || strings.Contains(pane.Content, "beta task") {
		t.Fatalf("restored first session todo pane = %+v", pane)
	}

	previousID := model.runtime.Session.ID
	model.startNewSession()
	if model.runtime.Session.ID == previousID {
		t.Fatal("startNewSession kept the previous session ID")
	}
	if model.panes.Panes[todoPaneID] != nil {
		t.Fatal("newly created session inherited a todo pane")
	}

	legacyMeta, err := store.Create(workDir)
	if err != nil {
		t.Fatal(err)
	}
	persisted := `{"revision":3,"items":[{"id":"r","content":"record task","status":"pending"}]}`
	if err := store.Append(legacyMeta.ID, sessions.Record{Type: "todo_updated", Content: persisted}); err != nil {
		t.Fatal(err)
	}
	legacy, err := sessions.Resume(store, legacyMeta.ID, model.runtime.Agent)
	if err != nil {
		t.Fatal(err)
	}
	model.rebindRuntime(legacy)
	pane = model.panes.Panes[todoPaneID]
	if pane == nil || !strings.Contains(pane.Content, "record task") {
		t.Fatalf("session record todo was not restored: %+v", pane)
	}
}

func TestClearCommandPreservesProtectedPanesAndDropsStaleQueueEntries(t *testing.T) {
	model := New(nil)
	model.panes = NewPaneManager(120, 40)
	model.panes.Add(Pane{ID: "completed-a", Tool: "read_file", Kind: "code", Status: PaneCompleted})
	model.panes.Add(Pane{ID: "completed-b", Tool: "edit_file", Kind: "diff", Status: PaneFailed})
	model.panes.Add(Pane{ID: "active", Tool: "terminal", Kind: "terminal", Status: PaneRunning})
	model.panes.Add(Pane{ID: "subagent", Tool: "subagent", Kind: "subagent", Status: PaneRunning})
	model.panes.AddPersistent(Pane{ID: "todo", Tool: "todo", Kind: "todo"})
	model.panes.Queue = append(model.panes.Queue, PaneRequest{Pane: Pane{ID: "queued-done", Tool: "read_file", Status: PaneCompleted}}, PaneRequest{Pane: Pane{ID: "queued-running", Tool: "terminal", Status: PaneRunning}})
	model.callPanes = map[string]layout.ID{"old-call": "completed-a", "active-call": "active"}
	model.focus = "completed-a"
	model.handleInput("/clear")
	if model.panes.Panes["completed-a"] != nil || model.panes.Panes["completed-b"] != nil {
		t.Fatal("completed pane remains")
	}
	for _, id := range []layout.ID{ChatPaneID, "active", "subagent", "todo"} {
		if model.panes.Panes[id] == nil {
			t.Fatalf("protected pane %s missing", id)
		}
	}
	for _, r := range model.panes.Queue {
		if r.Pane.ID == "queued-done" {
			t.Fatal("cleared queued completion survived")
		}
	}
	if len(model.panes.Queue) != 0 || model.panes.Panes["queued-running"] == nil {
		t.Fatalf("queued running request not admitted: queue=%v", model.panes.Queue)
	}
	if model.focus != ChatPaneID || model.callPanes["old-call"] != "" || model.callPanes["active-call"] != "active" {
		t.Fatalf("focus/call panes stale: %q %+v", model.focus, model.callPanes)
	}
	if !model.panes.Tree.Contains(ChatPaneID, model.panes.Width, model.panes.Height) {
		t.Fatal("chat missing from layout")
	}
	model.handleInput("/clear")
	if !strings.Contains(model.status, "cleared 0") {
		t.Fatalf("repeat clear status=%q", model.status)
	}
}

func TestClearCommandRegisteredAndHelpDiscoverable(t *testing.T) {
	if got := commandMatches("/cl"); len(got) != 1 || got[0] != "/clear" {
		t.Fatalf("autocomplete=%v", got)
	}
	m := New(nil)
	m.handleInput("/help")
	if !strings.Contains(m.overlay, "/clear") {
		t.Fatal("help omits /clear")
	}
}

func TestInstructionsCommandShowsActiveProjectFiles(t *testing.T) {
	model := New(&sessions.Runtime{Agent: agent.Runtime{RefreshInstructions: func(...string) (string, []string, bool, error) {
		return "# Active repository instructions\nproject rules", []string{"AGENTS.md", "src/FEATHER.md"}, false, nil
	}}})
	model.handleInput("/instructions")
	if !strings.Contains(model.overlay, "AGENTS.md") || !strings.Contains(model.overlay, "src/FEATHER.md") || !strings.Contains(model.overlay, "project rules") {
		t.Fatalf("instructions overlay = %q", model.overlay)
	}
}
