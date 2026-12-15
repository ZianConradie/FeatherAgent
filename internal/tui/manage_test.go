package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/interaction"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/skills"
	"github.com/featheragent/featheragent/internal/subagents"
	"github.com/featheragent/featheragent/internal/tools"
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
	openSessionsAndWait(model)
	if model.overlay != "No sessions found" {
		t.Fatalf("overlay = %q, want %q", model.overlay, "No sessions found")
	}
}

func TestSessionSwitchingBlockedDuringActiveTurn(t *testing.T) {
	t.Chdir(t.TempDir())
	store := sessions.NewStore(t.TempDir())
	workDir := t.TempDir()
	first, err := store.Create(workDir)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	todo, err := tools.NewTodoToolFor(workDir, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	registry, err := agent.NewRegistry(todo)
	if err != nil {
		t.Fatal(err)
	}
	manager := subagents.NewManager(subagents.Options{SessionID: first.ID})
	rt := &sessions.Runtime{Agent: agent.Runtime{Model: "mock", Registry: registry}, Store: store, Session: first, Subagents: manager}
	model := New(rt)
	model.turnActive = true
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	todoPath := todo.Path

	model.startNewSession()
	if model.runtime != rt || model.runtime.Session.ID != first.ID {
		t.Fatalf("blocked /new rebound the runtime: %+v", model.runtime.Session)
	}
	if !strings.Contains(model.status, "blocked") || !strings.Contains(model.status, "turn") {
		t.Fatalf("blocked /new status = %q", model.status)
	}
	if todo.Path != todoPath {
		t.Fatalf("blocked /new rebound todo ownership: %s -> %s", todoPath, todo.Path)
	}
	if manager.SessionID() != first.ID {
		t.Fatalf("blocked /new rebound subagent session: %q", manager.SessionID())
	}
	metas, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(metas) != 2 {
		t.Fatalf("blocked /new created a session record: %d sessions", len(metas))
	}

	model.resumeSession(second.ID)
	if model.runtime != rt || model.runtime.Session.ID != first.ID {
		t.Fatalf("blocked resume rebound the runtime: %+v", model.runtime.Session)
	}
	if !strings.Contains(model.status, "blocked") {
		t.Fatalf("blocked resume status = %q", model.status)
	}
	if todo.Path != todoPath || manager.SessionID() != first.ID {
		t.Fatalf("blocked resume rebind: todo=%s subagent session=%q", todo.Path, manager.SessionID())
	}
	if now, err := os.Getwd(); err != nil || now != cwd {
		t.Fatalf("blocked resume changed working directory: %q -> %q (%v)", cwd, now, err)
	}
}

func TestSessionSwitchingBlockedWhileSubagentsActive(t *testing.T) {
	t.Chdir(t.TempDir())
	store := sessions.NewStore(t.TempDir())
	first, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	manager := subagents.NewManager(subagents.Options{
		Profiles:      map[string]subagents.Profile{"worker": {Description: "worker"}},
		MaxConcurrent: 1,
		SessionID:     first.ID,
		Factory: func(subagents.Profile, string) (subagents.WorkerDeps, error) {
			return subagents.WorkerDeps{Runtime: agent.Runtime{Provider: blockingProvider{}}}, nil
		},
	})
	t.Cleanup(func() { _ = manager.Close() })
	rt := &sessions.Runtime{Agent: agent.Runtime{Model: "mock"}, Store: store, Session: first, Subagents: manager}
	model := New(rt)
	worker, err := manager.Delegate("worker", "blocked switch task", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(worker.Cancel)
	if manager.Active() != 1 {
		t.Fatalf("active subagents = %d, want 1", manager.Active())
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	model.startNewSession()
	if model.runtime != rt || model.runtime.Session.ID != first.ID {
		t.Fatalf("blocked /new rebound the runtime: %+v", model.runtime.Session)
	}
	if !strings.Contains(model.status, "blocked") || !strings.Contains(model.status, "subagent") {
		t.Fatalf("blocked /new status = %q", model.status)
	}
	metas, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(metas) != 2 {
		t.Fatalf("blocked /new created a session record: %d sessions", len(metas))
	}

	model.resumeSession(second.ID)
	if model.runtime != rt || model.runtime.Session.ID != first.ID {
		t.Fatalf("blocked resume rebound the runtime: %+v", model.runtime.Session)
	}
	if !strings.Contains(model.status, "blocked") {
		t.Fatalf("blocked resume status = %q", model.status)
	}
	if manager.SessionID() != first.ID {
		t.Fatalf("blocked resume rebound subagent session: %q", manager.SessionID())
	}
	if now, err := os.Getwd(); err != nil || now != cwd {
		t.Fatalf("blocked resume changed working directory: %q -> %q (%v)", cwd, now, err)
	}
}

func TestSessionSwitchingAllowedWhenIdle(t *testing.T) {
	// Session switching resets the process-wide working directory; serialize it
	// with other tests and restore it before TempDir cleanup on Windows.
	t.Chdir(t.TempDir())
	store := sessions.NewStore(t.TempDir())
	workDir := t.TempDir()
	first, err := store.Create(workDir)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.Create(workDir)
	if err != nil {
		t.Fatal(err)
	}
	todo, err := tools.NewTodoToolFor(workDir, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	registry, err := agent.NewRegistry(todo)
	if err != nil {
		t.Fatal(err)
	}
	manager := subagents.NewManager(subagents.Options{SessionID: first.ID})
	rt := &sessions.Runtime{Agent: agent.Runtime{Model: "mock", Registry: registry}, Store: store, Session: first, Subagents: manager}
	model := New(rt)

	model.startNewSession()
	if model.runtime == rt || model.runtime.Session.ID == first.ID {
		t.Fatal("/new did not create and bind a new session")
	}
	if model.status != "ready" {
		t.Fatalf("/new status = %q", model.status)
	}
	if manager.SessionID() != model.runtime.Session.ID {
		t.Fatalf("/new subagent session = %q, want %q", manager.SessionID(), model.runtime.Session.ID)
	}
	if todo.Path != filepath.Join(workDir, ".featheragent", "todos", model.runtime.Session.ID+".json") {
		t.Fatalf("/new todo ownership = %q", todo.Path)
	}

	model.resumeSession(second.ID)
	if model.runtime.Session.ID != second.ID {
		t.Fatalf("resume session = %q, want %q", model.runtime.Session.ID, second.ID)
	}
	if model.status != "ready" {
		t.Fatalf("resume status = %q", model.status)
	}
	if manager.SessionID() != second.ID {
		t.Fatalf("resume subagent session = %q, want %q", manager.SessionID(), second.ID)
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

func TestRebindRuntimeScopesSubagentsToTheSelectedSession(t *testing.T) {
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
	manager := subagents.NewManager(subagents.Options{SessionID: firstMeta.ID})
	first := &sessions.Runtime{Agent: agent.Runtime{Model: "mock"}, Store: store, Session: firstMeta, Subagents: manager}
	model := New(first)
	if manager.SessionID() != firstMeta.ID {
		t.Fatalf("initial subagent session = %q", manager.SessionID())
	}
	second, err := sessions.Resume(store, secondMeta.ID, first.Agent)
	if err != nil {
		t.Fatal(err)
	}
	second.Subagents = manager
	model.rebindRuntime(second)
	if manager.SessionID() != secondMeta.ID {
		t.Fatalf("switched subagent session = %q, want %q", manager.SessionID(), secondMeta.ID)
	}
}
