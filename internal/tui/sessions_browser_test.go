package tui

import (
	"fmt"
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/usage"
)

func newSessionBrowserModel(t *testing.T) (*Model, *sessions.Store) {
	t.Helper()
	store := sessions.NewStore(t.TempDir())
	model := New(nil)
	model.runtime = &sessions.Runtime{Store: store, Session: sessions.Metadata{}}
	return model, store
}

func createSessionWithHistory(t *testing.T, store *sessions.Store, workDir, user, assistant string) sessions.Metadata {
	t.Helper()
	meta, err := store.Create(workDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append(meta.ID, sessions.Record{Type: "user_message", Content: user}); err != nil {
		t.Fatal(err)
	}
	if assistant != "" {
		if err := store.Append(meta.ID, sessions.Record{Type: "assistant_delta", Content: assistant}); err != nil {
			t.Fatal(err)
		}
	}
	return meta
}

func browserType(m *Model, text string) {
	m.handleSessionsKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)})
}

func browserBackspace(m *Model, count int) {
	for i := 0; i < count; i++ {
		m.handleSessionsKey(tea.KeyMsg{Type: tea.KeyBackspace})
	}
}

func TestSessionsBrowserShowsMetadataPreviewsAndSearch(t *testing.T) {
	model, store := newSessionBrowserModel(t)
	parserDir := t.TempDir()
	billingDir := t.TempDir()
	crashDir := t.TempDir()
	parser, err := store.Create(parserDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append(parser.ID, sessions.Record{Type: "user_message", Content: "Fix parser bug"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(parser.ID, sessions.Record{Type: "assistant_delta", Content: "parser preview alpha"}); err != nil {
		t.Fatal(err)
	}
	billing := createSessionWithHistory(t, store, billingDir, "Write billing docs", "billing preview beta")
	crash := createSessionWithHistory(t, store, crashDir, "Investigate parser crash", "crash preview gamma")

	model.openSessionsOverlay()
	if model.browser == nil {
		t.Fatal("session browser did not open")
	}
	overlay := model.overlay
	for _, expected := range []string{parser.ID, billing.ID, crash.ID, billingDir, "Write billing docs", "parser preview alpha"} {
		if !strings.Contains(overlay, expected) {
			t.Fatalf("browser missing %q: %q", expected, overlay)
		}
	}
	if !strings.Contains(overlay, firstSessionTimestamp(t, store, billing.ID)) {
		t.Fatalf("browser missing billing timestamp: %q", overlay)
	}

	browserType(model, "billing")
	if !strings.Contains(model.overlay, billing.ID) || strings.Contains(model.overlay, crash.ID) {
		t.Fatalf("title search did not filter: %q", model.overlay)
	}
	if len(model.overlayOptions) != 1 || model.overlayOptions[0] != billing.ID {
		t.Fatalf("filtered options = %v", model.overlayOptions)
	}
	browserBackspace(model, len("billing"))
	if len(model.overlayOptions) != 3 {
		t.Fatalf("clearing the query did not restore sessions: %v", model.overlayOptions)
	}

	// Conversation previews are searchable too.
	browserType(model, "preview gamma")
	if !strings.Contains(model.overlay, crash.ID) || strings.Contains(model.overlay, parser.ID) {
		t.Fatalf("preview search did not filter: %q", model.overlay)
	}
	browserBackspace(model, len("preview gamma"))
	browserType(model, "no such session")
	if !strings.Contains(model.overlay, "No sessions match") {
		t.Fatalf("empty search result was not reported: %q", model.overlay)
	}
}

func firstSessionTimestamp(t *testing.T, store *sessions.Store, id string) string {
	t.Helper()
	session, err := store.Load(id)
	if err != nil {
		t.Fatal(err)
	}
	return session.Metadata.CreatedAt.In(timeZone()).Format("2006-01-02 15:04:05")
}

func TestSessionsBrowserScrollsAndHighlightsSelection(t *testing.T) {
	model, store := newSessionBrowserModel(t)
	workDir := t.TempDir()
	var created []sessions.Metadata
	for i := 0; i < 12; i++ {
		created = append(created, createSessionWithHistory(
			t, store, workDir, fmt.Sprintf("session title %02d", i), fmt.Sprintf("preview %02d", i),
		))
	}
	model.height = 16
	model.openSessionsOverlay()
	if want := model.sessionVisibleRows(); len(model.overlayOptions) != want {
		t.Fatalf("visible rows = %v, want %d", model.overlayOptions, want)
	}
	if model.browser.offset != 0 {
		t.Fatalf("initial offset = %d", model.browser.offset)
	}

	scrollBy := model.sessionVisibleRows() + 1
	for i := 0; i < scrollBy; i++ {
		model.handleSessionsKey(tea.KeyMsg{Type: tea.KeyDown})
	}
	if model.browser.index != scrollBy || model.browser.offset == 0 {
		t.Fatalf("scrolled selection = index %d offset %d", model.browser.index, model.browser.offset)
	}
	filtered := model.browser.filtered()
	selected := filtered[model.browser.index]
	if len(model.overlayOptions) != model.sessionVisibleRows() || model.overlayOptions[0] != filtered[model.browser.offset].ID {
		t.Fatalf("visible window = %v", model.overlayOptions)
	}
	selectedLine := ""
	for _, line := range strings.Split(model.overlay, "\n") {
		if strings.Contains(line, selected.ID) {
			selectedLine = line
			break
		}
	}
	if selectedLine == "" || !strings.Contains(selectedLine, selectedStyle.Render(selected.ID)) {
		t.Fatalf("selected session is not highlighted: %q", selectedLine)
	}
	for _, id := range model.overlayOptions {
		if id == created[0].ID {
			t.Fatal("scrolling did not move the visible window away from the oldest session")
		}
	}

	model.handleSessionsKey(tea.KeyMsg{Type: tea.KeyPgDown})
	expected := min(len(filtered)-1, scrollBy+model.sessionVisibleRows())
	if model.browser.index != expected {
		t.Fatalf("PgDn index = %d, want %d", model.browser.index, expected)
	}
	model.handleSessionsKey(tea.KeyMsg{Type: tea.KeyPgUp})
	wantAfterPgUp := max(0, expected-model.sessionVisibleRows())
	if model.browser.index != wantAfterPgUp {
		t.Fatalf("PgUp index = %d, want %d", model.browser.index, wantAfterPgUp)
	}
	model.handleSessionsKey(tea.KeyMsg{Type: tea.KeyEsc})
	if model.browser != nil || model.overlay != "" {
		t.Fatal("Escape did not close the browser")
	}
}

func TestSessionsBrowserSearchesFullTranscript(t *testing.T) {
	model, store := newSessionBrowserModel(t)
	meta, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range []sessions.Record{
		{Type: "user_message", Content: "Short title"},
		{Type: "assistant_delta", Content: "first answer"},
		{Type: "user_message", Content: "An early question mentioning hidden-unicorn-42"},
		{Type: "assistant_delta", Content: "the visible preview"},
	} {
		if err := store.Append(meta.ID, record); err != nil {
			t.Fatal(err)
		}
	}

	model.openSessionsOverlay()
	if !strings.Contains(model.browser.entries[0].Transcript, "hidden-unicorn-42") {
		t.Fatal("browser did not capture the full transcript")
	}
	if strings.Contains(model.browser.entries[0].Preview, "hidden-unicorn-42") {
		t.Fatal("preview should stay concise instead of carrying the whole transcript")
	}
	browserType(model, "hidden-unicorn-42")
	if len(model.overlayOptions) != 1 || model.overlayOptions[0] != meta.ID {
		t.Fatalf("transcript search did not match the session: %v", model.overlayOptions)
	}
}

func TestSessionsBrowserFitsLongListsAtSmallTerminalSizes(t *testing.T) {
	model, store := newSessionBrowserModel(t)
	workDir := t.TempDir()
	longPath := workDir + "/" + strings.Repeat("deeply-nested-directory/", 6)
	if err := os.MkdirAll(longPath, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 40; i++ {
		createSessionWithHistory(t, store, longPath, fmt.Sprintf("session title %02d with a deliberately long description", i), strings.Repeat("preview text ", 20))
	}
	for _, size := range []struct{ width, height int }{{60, 12}, {80, 18}, {40, 10}} {
		model.width, model.height = size.width, size.height
		model.openSessionsOverlay()
		lines := strings.Split(model.overlay, "\n")
		// The overlay plus the two close lines added by View and the two border
		// rows must fit the terminal height.
		if got := len(lines) + 4; got > size.height {
			t.Fatalf("%dx%d: overlay is %d rows, terminal is %d", size.width, size.height, got, size.height)
		}
		if !strings.Contains(model.overlay, "Sessions · search:") {
			t.Fatalf("%dx%d: header/search field not visible", size.width, size.height)
		}
		if !strings.Contains(model.overlay, "Enter resume") {
			t.Fatalf("%dx%d: navigation controls not visible", size.width, size.height)
		}
		if len(model.overlayOptions) == 0 {
			t.Fatalf("%dx%d: no session rows visible", size.width, size.height)
		}
		if model.browser.index < model.browser.offset || model.browser.index >= model.browser.offset+len(model.overlayOptions) {
			t.Fatalf("%dx%d: selected session is outside the visible window", size.width, size.height)
		}
		for _, line := range lines {
			if size.width > 0 && ansi.StringWidth(line) > size.width-8 {
				t.Fatalf("%dx%d: row wraps past the overlay width: %q", size.width, size.height, line)
			}
		}
	}
}

func TestSessionsBrowserBlocksResumeDuringActiveWork(t *testing.T) {
	model, store := newSessionBrowserModel(t)
	first := createSessionWithHistory(t, store, t.TempDir(), "first session", "first answer")
	second := createSessionWithHistory(t, store, t.TempDir(), "second session", "second answer")
	model.runtime.Session = first
	model.turnActive = true

	model.openSessionsOverlay()
	if model.browser == nil {
		t.Fatal("browsing /sessions should stay available during active work")
	}
	for tries := 0; model.browser.filtered()[model.browser.index].ID != second.ID && tries < 10; tries++ {
		model.handleSessionsKey(tea.KeyMsg{Type: tea.KeyUp})
	}
	model.handleSessionsKey(tea.KeyMsg{Type: tea.KeyEnter})
	if model.browser == nil {
		t.Fatal("blocked resume closed the browser")
	}
	if model.runtime.Session.ID != first.ID {
		t.Fatalf("blocked resume switched to %q", model.runtime.Session.ID)
	}
	if !strings.Contains(model.status, "blocked") || !strings.Contains(model.overlay, "blocked") {
		t.Fatalf("blocked resume was not reported: status %q overlay %q", model.status, model.overlay)
	}
	if model.turnActive != true {
		t.Fatal("blocked resume cancelled the active turn")
	}
}

func TestClientBackedSessionsBrowserPreservesHistoryMetadataAndIsolation(t *testing.T) {
	root := t.TempDir()
	store := sessions.NewStore(root + "/sessions")
	usageStore := usage.NewStore(root + "/usage.jsonl")
	g, err := gateway.New(gateway.Options{Store: store, UsageStore: usageStore})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Shutdown()
	api := client.NewGatewayAdapter(g, store)
	dirA, dirB := t.TempDir(), t.TempDir()
	metaA, err := store.Create(dirA)
	if err != nil {
		t.Fatal(err)
	}
	metaB, err := store.Create(dirB)
	if err != nil {
		t.Fatal(err)
	}
	recordsA := []sessions.Record{
		{Type: "user_message", Content: "investigate red fox"},
		{Type: "reasoning_block", Content: "reasoning clue orchid"},
		{Type: "tool_calls", Calls: []agent.ToolCall{{ID: "call-a", Name: "read_file", Arguments: []byte(`{"path":"needle-file"}`)}}},
		{Type: "tool_result", ToolCallID: "call-a", ToolName: "read_file", Output: "tool output cobalt"},
		{Type: "assistant_delta", Content: "assistant answer amber"},
	}
	recordsB := []sessions.Record{{Type: "user_message", Content: "unrelated blue whale"}, {Type: "assistant_delta", Content: "other answer"}}
	for _, r := range recordsA {
		if err := store.Append(metaA.ID, r); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range recordsB {
		if err := store.Append(metaB.ID, r); err != nil {
			t.Fatal(err)
		}
	}
	model := NewWithClientBrowsing(nil, api)
	model.openSessionsOverlay()
	if model.browser == nil {
		t.Fatal("client-backed browser did not open")
	}
	var entryA *sessionEntry
	for i := range model.browser.entries {
		if model.browser.entries[i].ID == metaA.ID {
			entryA = &model.browser.entries[i]
		}
	}
	if entryA == nil {
		t.Fatalf("session %s missing from browser", metaA.ID)
	}
	if entryA.WorkDir != dirA || entryA.ID != metaA.ID {
		t.Fatalf("session identity/working dir=%+v", entryA)
	}
	if !strings.Contains(entryA.Title, "investigate red fox") || !strings.Contains(entryA.Preview, "assistant answer amber") {
		t.Fatalf("title or preview missing: %+v", entryA)
	}
	for _, needle := range []string{"reasoning clue orchid", "read_file", `"path":"needle-file"`, "tool output cobalt", "assistant answer amber"} {
		if !strings.Contains(entryA.Transcript, needle) {
			t.Errorf("history search transcript missing %q: %q", needle, entryA.Transcript)
		}
	}
	browserType(model, "needle-file")
	if len(model.overlayOptions) != 1 || model.overlayOptions[0] != metaA.ID {
		t.Fatalf("tool argument search crossed sessions: %v", model.overlayOptions)
	}
	browserBackspace(model, len("needle-file"))
	browserType(model, "blue whale")
	if len(model.overlayOptions) != 1 || model.overlayOptions[0] != metaB.ID {
		t.Fatalf("second session search=%v", model.overlayOptions)
	}
}
