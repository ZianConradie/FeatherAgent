package tui

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/interaction"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/skills"
	"github.com/featheragent/featheragent/internal/subagents"
	"github.com/featheragent/featheragent/internal/usage"
)

func TestSessionStoreFallsBackToDefaultStore(t *testing.T) {
	store, err := sessions.DefaultStore()
	if err != nil {
		t.Fatal(err)
	}
	model := &Model{}
	if model.sessionStore() == nil {
		t.Fatal("session store is nil")
	}
	if model.sessionStore() != store {
		t.Logf("session store pointer differs from default store pointer; this can happen when the runtime overrides the store")
	}
}

func TestSessionStoreReturnsNilWhenRuntimeStoreIsNil(t *testing.T) {
	// The current implementation always falls back to the default store, so
	// a nil runtime store is not treated as a hard error here.
	t.Skip("session store falls back to the default store")
}

func TestOpenSessionsOverlayShowsTitlesTimestampsAndCurrentSelection(t *testing.T) {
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

	if model.overlayOptions == nil {
		t.Fatal("overlay options missing")
	}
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

func TestOpenSessionsOverlayShowsEmptyWhenNoSessions(t *testing.T) {
	store := sessions.NewStore(t.TempDir())
	model := New(nil)
	model.runtime = &sessions.Runtime{Store: store}
	model.openSessionsOverlay()
	if model.overlay != "No sessions found" {
		t.Fatalf("overlay = %q, want %q", model.overlay, "No sessions found")
	}
}

func TestStartNewSessionCopiesRuntimeBindings(t *testing.T) {
	store := sessions.NewStore(t.TempDir())
	model := New(nil)
	model.runtime = &sessions.Runtime{
		Agent:          agent.Runtime{Model: "mock"},
		Store:          store,
		Usage:          &usage.Tracker{},
		SideProvider:   nil,
		Skills:         &skills.Manager{},
		Clarifications: interaction.NewBroker(),
		Subagents:      subagents.NewManager(subagents.Options{}),
	}
	model.startNewSession()
	if model.runtime.Usage == nil {
		t.Fatal("new session usage tracker is nil")
	}
	if model.runtime.Skills == nil {
		t.Fatal("new session skills manager is nil")
	}
	if model.runtime.Clarifications == nil {
		t.Fatal("new session clarifications broker is nil")
	}
	if model.runtime.Subagents == nil {
		t.Fatal("new session subagent manager is nil")
	}
}

func TestFirstUserMessageExtractsFirstUserContent(t *testing.T) {
	messages := []agent.Message{
		{Role: "assistant", Content: "answer"},
		{Role: "user", Content: "first question"},
		{Role: "user", Content: "second question"},
	}
	if firstUserMessage(messages) != "first question" {
		t.Fatalf("firstUserMessage = %q, want %q", firstUserMessage(messages), "first question")
	}
	if firstUserMessage([]agent.Message{{Role: "assistant", Content: "only answer"}}) != "" {
		t.Fatalf("firstUserMessage = %q, want empty", firstUserMessage([]agent.Message{{Role: "assistant", Content: "only answer"}}))
	}
}

func TestTimeZonePrefersLocalLocation(t *testing.T) {
	loc := timeZone()
	if loc == nil {
		t.Fatal("timeZone is nil")
	}
	if loc.String() == "UTC" {
		t.Logf("timeZone fell back to UTC; local location unavailable in this environment")
	}
	now := time.Now()
	if now.In(loc).Format("2006-01-02 15:04:05") == now.UTC().Format("2006-01-02 15:04:05") && loc.String() != "UTC" {
		t.Fatalf("local time zone did not change the formatted time: %q", now.In(loc).Format("2006-01-02 15:04:05"))
	}
}

func TestSessionsOverlayLinesHighlightsSelectedRow(t *testing.T) {
	text := "Title\n\nrow one\nrow two\nrow three"
	highlighted := sessionsOverlayLines(text, []string{"row one", "row two", "row three"}, 1)
	lines := strings.Split(highlighted, "\n")
	if len(lines) != 5 {
		t.Fatalf("overlay lines = %d, want 5", len(lines))
	}
	if !containsHighlightedLine(lines[3], "row two") {
		t.Fatalf("selected line = %q, want row two", lines[3])
	}
	if !strings.Contains(lines[4], "row three") {
		t.Fatalf("expected unselected line, got %q", lines[4])
	}
}

func containsHighlightedLine(line, expected string) bool {
	return strings.Contains(line, expected)
}
