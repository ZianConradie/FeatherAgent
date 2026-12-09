package tui

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/sessions"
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

func TestNewRestoresStructuredChatHistory(t *testing.T) {
	runtime := &sessions.Runtime{Agent: agent.Runtime{History: []agent.Message{
		{Role: "user", Content: "restored question\nsecond line"},
		{Role: "assistant", Content: "restored answer"},
	}}}
	model := New(runtime)
	pane := model.panes.Panes[ChatPaneID]
	if len(pane.Messages) != 2 || pane.Messages[0] != (ChatMessage{Role: "user", Content: "restored question\nsecond line"}) || pane.Messages[1] != (ChatMessage{Role: "assistant", Content: "restored answer"}) {
		t.Fatalf("restored structured messages = %+v", pane.Messages)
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
	if !strings.Contains(pane.Content, "earlier question") || !strings.Contains(pane.Content, "earlier answer") {
		t.Fatalf("resumed chat pane content = %q", pane.Content)
	}
	if pane.Scroll != -1 {
		t.Fatalf("resumed chat pane did not follow the tail: scroll=%d", pane.Scroll)
	}
	if len(model.snapshot) != 2 {
		t.Fatalf("resumed context snapshot has %d messages, want 2", len(model.snapshot))
	}
}

func TestContextUsageLabelReportsTokensAndPercent(t *testing.T) {
	model := New(&sessions.Runtime{Agent: agent.Runtime{ContextWindow: 128000, Tokens: staticTokenCounter(32000)}})
	label := model.contextUsageLabel()
	if !strings.Contains(label, "32.0k") || !strings.Contains(label, "128.0k") || !strings.Contains(label, "25.0%") {
		t.Fatalf("context usage label = %q", label)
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
	model.openSessionsOverlay()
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
	model.openSessionsOverlay()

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
	for _, text := range []string{"hello", "mock", "context", "cost unknown", "● READY", "panes 1/8 (0 tools)"} {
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

func TestChatAssistantStandaloneYouLineIsNotStyledAsUser(t *testing.T) {
	model := New(nil)
	model.width, model.height = 80, 24
	text := "Here is the transcript:\nYou\nsaid hello"
	model.handleEvent(agent.Event{Type: agent.EventTextDelta, Text: text})
	pane := model.panes.Panes[ChatPaneID]
	if len(pane.Messages) != 1 || pane.Messages[0].Role != "assistant" || pane.Messages[0].Content != text {
		t.Fatalf("assistant message structure changed: %+v", pane.Messages)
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
	if !strings.Contains(pane.Content, "\nYou\n") || !strings.Contains(pane.Content, "**hello**") || !strings.Contains(pane.Content, "Assistant reply") {
		t.Fatalf("chat content lost role/markdown: %q", pane.Content)
	}
	rendered := paneBody(pane, 70, 20, -1)
	if !strings.Contains(rendered, "hello") || !strings.Contains(rendered, "Assistant") {
		t.Fatalf("chat markdown missing: %q", rendered)
	}
	if !strings.Contains(rendered, "You") || strings.Contains(rendered, "[USER]") {
		t.Fatalf("user label rendering incorrect: %q", rendered)
	}
	if len(pane.Messages) != 2 ||
		pane.Messages[0].Role != "user" ||
		pane.Messages[0].Content != "**hello**\n\nSecond paragraph" ||
		pane.Messages[1].Role != "assistant" {
		t.Fatalf("incorrect structured messages: %+v", pane.Messages)
	}
	if !strings.Contains(ansi.Strip(rendered), "Second paragraph") {
		t.Fatal("multiline user message lost content")
	}
	plain := ansi.Strip(rendered)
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
