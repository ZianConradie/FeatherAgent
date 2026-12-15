package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

func openSessionsAndWait(m *Model) {
	cmd := m.openSessionsOverlay()
	if cmd != nil {
		m.Update(cmd())
	}
}

type slowHistoryAPI struct {
	client.API
	entered chan struct{}
	release chan struct{}
	calls   int
}

func (s *slowHistoryAPI) History(ctx context.Context, id string) ([]client.HistoryRecord, error) {
	s.calls++
	if s.calls == 1 {
		close(s.entered)
		<-s.release
	}
	return s.API.History(ctx, id)
}

func TestOpeningSessionsDoesNotWaitForHistory(t *testing.T) {
	root := t.TempDir()
	store := sessions.NewStore(root)
	meta := createSessionWithHistory(t, store, t.TempDir(), "async title", "async answer")
	g, err := gateway.New(gateway.Options{Store: store, UsageStore: usage.NewStore(root + "/usage")})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Shutdown()
	api := &slowHistoryAPI{API: client.NewGatewayAdapter(g, store), entered: make(chan struct{}), release: make(chan struct{})}
	m := NewWithClientBrowsing(nil, api)
	started := time.Now()
	cmd := m.openSessionsOverlay()
	if time.Since(started) > time.Second {
		t.Fatal("opening browser blocked on metadata/history")
	}
	if m.browser == nil || m.browser.entries[0].ID != meta.ID {
		t.Fatal("metadata list not immediately available")
	}
	if cmd != nil {
		m.Update(cmd())
	}
	if api.calls != 0 {
		t.Fatalf("opening sessions downloaded full history %d times", api.calls)
	}
}

func loadAllTestPreviews(m *Model) {
	if m.browser == nil {
		return
	}
	for i := range m.browser.entries {
		cmd := m.loadSelectedPreview(m.browser.entries[i].ID)
		if cmd != nil {
			m.Update(cmd())
		}
	}
	m.renderSessionsBrowser()
}

func browserType(m *Model, text string) {
	cmd := m.handleSessionsKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)})
	if cmd != nil {
		m.Update(cmd())
	}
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

	openSessionsAndWait(model)
	loadAllTestPreviews(model)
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
	openSessionsAndWait(model)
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

func TestSessionsOpeningDoesNotReadFullHistoryAndPreviewIsBounded(t *testing.T) {
	root := t.TempDir()
	store := sessions.NewStore(root)
	meta, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 1200; i++ {
		if err := store.Append(meta.ID, sessions.Record{Type: "user_message", Content: fmt.Sprintf("record-%04d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	api := &historyCountingAPI{API: client.NewGatewayAdapter(nil, store)}
	m := NewWithClientBrowsing(nil, api)
	cmd := m.openSessionsOverlay()
	if api.historyCalls != 0 {
		t.Fatalf("opening browser requested %d full histories", api.historyCalls)
	}
	if len(m.browser.entries) != 1 {
		t.Fatalf("metadata rows=%d", len(m.browser.entries))
	}
	cmd = m.loadSelectedPreview(meta.ID)
	if cmd == nil {
		t.Fatal("preview command missing")
	}
	m.Update(cmd())
	if api.historyCalls != 0 {
		t.Fatalf("preview loaded full history %d times", api.historyCalls)
	}
	if !strings.Contains(m.browser.entries[0].Preview, "record-1199") {
		t.Fatalf("bounded tail preview missing latest record: %q", m.browser.entries[0].Preview)
	}
}

func TestSessionsBrowserWithFiftyThousandRecordsDoesNotLoadFullHistory(t *testing.T) {
	root := t.TempDir()
	store := sessions.NewStore(root)
	meta, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const total = 50050
	f, err := os.Create(filepath.Join(store.Root, meta.ID, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < total; i++ {
		fmt.Fprintf(f, `{"id":"r-%d","type":"user_message","content":"needle-%d"}`+"\n", i, i)
	}
	f.Close()
	api := &historyCountingAPI{API: client.NewGatewayAdapter(nil, store)}
	m := NewWithClientBrowsing(nil, api)
	cmd := m.openSessionsOverlay()
	if cmd != nil {
		m.Update(cmd())
	}
	if api.historyCalls != 0 {
		t.Fatalf("opening browser requested %d full histories", api.historyCalls)
	}
	if len(m.browser.entries) != 1 {
		t.Fatalf("metadata rows=%d", len(m.browser.entries))
	}
	// Preview must stay bounded even with 50k records.
	cmd = m.loadSelectedPreview(meta.ID)
	if cmd == nil {
		t.Fatal("preview command missing")
	}
	m.Update(cmd())
	if api.historyCalls != 0 {
		t.Fatalf("preview loaded full history %d times", api.historyCalls)
	}
	if !strings.Contains(m.browser.entries[0].Preview, "needle-50049") {
		t.Fatalf("bounded tail preview missing latest record: %q", m.browser.entries[0].Preview)
	}
	// Transcript search must be bounded and cancel-safe.
	browserType(m, "needle-49999")
	if len(m.browser.matches) != 1 || m.browser.matches[0].SessionID != meta.ID {
		t.Fatalf("transcript search result=%+v", m.browser.matches)
	}
	if m.browser.matches[0].RecordID == "" {
		t.Fatal("search match lacks record ID for navigation")
	}
	if m.browser.matches[0].Index == 0 {
		t.Fatal("search match index should reflect position in large file")
	}
}

type historyCountingAPI struct {
	client.API
	historyCalls int
}

func (a *historyCountingAPI) History(ctx context.Context, id string) ([]client.HistoryRecord, error) {
	a.historyCalls++
	return a.API.History(ctx, id)
}
func (a *historyCountingAPI) TranscriptPreview(ctx context.Context, id string, limit int) ([]client.HistoryRecord, error) {
	return a.API.(client.TranscriptPreviewAPI).TranscriptPreview(ctx, id, limit)
}
func (a *historyCountingAPI) SearchTranscript(ctx context.Context, o client.SearchOptions) ([]client.SearchMatch, error) {
	return a.API.(client.TranscriptSearchAPI).SearchTranscript(ctx, o)
}

type delayedSearchAPI struct {
	client.API
	started    chan struct{}
	release    chan struct{}
	cancelSeen chan struct{}
}

func (a *delayedSearchAPI) SearchTranscript(ctx context.Context, o client.SearchOptions) ([]client.SearchMatch, error) {
	select {
	case <-a.started:
	default:
		close(a.started)
	}
	select {
	case <-ctx.Done():
		select {
		case <-a.cancelSeen:
		default:
			close(a.cancelSeen)
		}
		return nil, ctx.Err()
	case <-a.release:
		return a.API.(client.TranscriptSearchAPI).SearchTranscript(ctx, o)
	}
}
func TestSessionBrowserCancelsOutdatedTranscriptSearchAndRejectsStaleResults(t *testing.T) {
	root := t.TempDir()
	store := sessions.NewStore(root)
	meta := createSessionWithHistory(t, store, t.TempDir(), "title", "reply")
	g, err := gateway.New(gateway.Options{Store: store, UsageStore: usage.NewStore(root + "/usage")})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Shutdown()
	api := &delayedSearchAPI{API: client.NewGatewayAdapter(g, store), started: make(chan struct{}), release: make(chan struct{}), cancelSeen: make(chan struct{})}
	m := NewWithClientBrowsing(nil, api)
	openSessionsAndWait(m)
	cmd1 := m.handleSessionsKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("first")})
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd1() }()
	<-api.started
	cmd2 := m.handleSessionsKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(" second")})
	select {
	case <-api.cancelSeen:
	case <-time.After(time.Second):
		t.Fatal("outdated search context was not canceled")
	}
	close(api.release)
	msg := <-done
	m.Update(msg)
	if len(m.browser.matches) != 0 || m.browser.query != "first second" {
		t.Fatalf("stale result applied to new query: query=%q matches=%+v", m.browser.query, m.browser.matches)
	}
	if cmd2 == nil {
		t.Fatal("latest search command missing")
	}
	latest := cmd2()
	m.Update(latest)
	if len(m.browser.matches) != 0 && m.browser.matches[0].SessionID != meta.ID {
		t.Fatalf("unexpected session result: %+v", m.browser.matches)
	}
}

func TestSessionSearchResultNavigationLoadsBoundedContext(t *testing.T) {
	oldwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Chdir(oldwd); err != nil {
			t.Errorf("restore working directory: %v", err)
		}
	}()
	m, store := newSessionBrowserModel(t)
	meta := createSessionWithHistory(t, store, t.TempDir(), "title", "latest reply")
	var target sessions.Record
	for i := 0; i < 9; i++ {
		r := sessions.Record{Type: "user_message", Content: fmt.Sprintf("message-%d", i)}
		if i == 5 {
			r.Content = "find-this-needle"
			target = r
		}
		if err := store.Append(meta.ID, r); err != nil {
			t.Fatal(err)
		}
	}
	openSessionsAndWait(m)
	browserType(m, "find-this-needle")
	if len(m.browser.matches) != 1 {
		t.Fatalf("matches=%+v", m.browser.matches)
	}
	match := m.browser.matches[0]
	if match.Index == 0 || match.RecordID == "" {
		t.Fatalf("match location missing: %+v", match)
	}
	cmd := m.handleSessionsKey(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("navigation command missing")
	}
	m.Update(cmd())
	if m.pendingSearchMatch != nil {
		t.Fatalf("pending match was not resolved: %+v", m.pendingSearchMatch)
	}
	found := false
	for _, block := range m.panes.Panes[ChatPaneID].Blocks {
		if strings.Contains(block.Content, "find-this-needle") {
			found = true
		}
	}
	if !found && m.status != "matching message: find-this-needle" {
		t.Fatalf("match navigation failed: status=%q blocks=%+v", m.status, m.panes.Panes[ChatPaneID].Blocks)
	}
	_ = target
}

func TestSessionsBrowserSearchesFullTranscript(t *testing.T) {
	model, store := newSessionBrowserModel(t)
	meta := createSessionWithHistory(t, store, t.TempDir(), "Short title", "the visible preview")
	if err := store.Append(meta.ID, sessions.Record{Type: "user_message", Content: "early hidden-unicorn-42"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(meta.ID, sessions.Record{Type: "assistant_delta", Content: "newer reply"}); err != nil {
		t.Fatal(err)
	}
	openSessionsAndWait(model)
	browserType(model, "hidden-unicorn-42")
	if len(model.browser.matches) != 1 || model.browser.matches[0].SessionID != meta.ID {
		t.Fatalf("bounded transcript search result=%+v", model.browser.matches)
	}
	if len(model.overlayOptions) != 1 || model.overlayOptions[0] != meta.ID {
		t.Fatalf("transcript search did not match session: %v", model.overlayOptions)
	}
	selected := model.browser.filtered()[0]
	if selected.Match == nil || selected.Match.RecordID == "" {
		t.Fatalf("matching row lacks message navigation token: %+v", selected)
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
		openSessionsAndWait(model)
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

	openSessionsAndWait(model)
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
	openSessionsAndWait(model)
	loadAllTestPreviews(model)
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
	browserType(model, "needle-file")
	if len(model.browser.matches) != 1 || model.browser.matches[0].SessionID != metaA.ID {
		t.Fatalf("tool argument transcript search not isolated: %+v", model.browser.matches)
	}
	if len(model.overlayOptions) != 1 || model.overlayOptions[0] != metaA.ID {
		t.Fatalf("tool argument search crossed sessions: %v", model.overlayOptions)
	}
	browserBackspace(model, len("needle-file"))
	browserType(model, "blue whale")
	if len(model.overlayOptions) != 1 || model.overlayOptions[0] != metaB.ID {
		t.Fatalf("second session search=%v", model.overlayOptions)
	}
}
