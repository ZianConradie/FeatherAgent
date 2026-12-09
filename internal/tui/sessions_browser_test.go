package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/featheragent/featheragent/internal/sessions"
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
	model.height = 16 // four visible rows
	model.openSessionsOverlay()
	if len(model.overlayOptions) != 4 {
		t.Fatalf("visible rows = %v, want 4", model.overlayOptions)
	}
	if model.browser.offset != 0 {
		t.Fatalf("initial offset = %d", model.browser.offset)
	}

	for i := 0; i < 6; i++ {
		model.handleSessionsKey(tea.KeyMsg{Type: tea.KeyDown})
	}
	if model.browser.index != 6 || model.browser.offset == 0 {
		t.Fatalf("scrolled selection = index %d offset %d", model.browser.index, model.browser.offset)
	}
	filtered := model.browser.filtered()
	selected := filtered[model.browser.index]
	if len(model.overlayOptions) != 4 || model.overlayOptions[0] != filtered[model.browser.offset].ID {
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
	expected := min(len(filtered)-1, 6+model.sessionVisibleRows())
	if model.browser.index != expected {
		t.Fatalf("PgDn index = %d, want %d", model.browser.index, expected)
	}
	model.handleSessionsKey(tea.KeyMsg{Type: tea.KeyPgUp})
	if model.browser.index != 6 {
		t.Fatalf("PgUp index = %d, want 6", model.browser.index)
	}
	model.handleSessionsKey(tea.KeyMsg{Type: tea.KeyEsc})
	if model.browser != nil || model.overlay != "" {
		t.Fatal("Escape did not close the browser")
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
