package desktop

import (
	"context"
	"errors"
	"fmt"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/deployment"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/transport"
	"github.com/featheragent/featheragent/internal/tui"
	"github.com/wailsapp/wails/v3/pkg/application"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Backend struct {
	store                *sessions.Store
	mu                   sync.Mutex
	app                  *application.App
	api                  client.API
	connectionInfo       func() (deployment.Info, error)
	active               string
	openSeq              uint64
	sub                  *client.Subscription
	cancel               context.CancelFunc
	terminals            map[string]*personalTerminal
	computerUseIndicator *computerUseIndicator
}
type ViewState struct {
	Connected    bool                   `json:"connected"`
	Session      client.Session         `json:"session"`
	Sessions     []client.Session       `json:"sessions"`
	Snapshot     client.Snapshot        `json:"snapshot"`
	History      []client.HistoryRecord `json:"history,omitempty"`
	HistoryPage  client.HistoryPage     `json:"history_page"`
	Interactions []client.Interaction   `json:"interactions"`
	Error        string                 `json:"error,omitempty"`
}

type personalTerminal struct {
	proc terminalProcess
	done chan struct{}
}

func (b *Backend) StartPersonalTerminal(cols, rows int) (string, error) {
	b.mu.Lock()
	dir := "."
	if b.active != "" {
		if s, e := b.api.Resume(context.Background(), b.active); e == nil && s.WorkingDir != "" {
			dir = s.WorkingDir
		}
	}
	b.mu.Unlock()
	if e := b.ValidateDirectory(dir); e != nil {
		dir = "."
	}
	proc, e := startPersonalTerminalProcess(personalTerminalShell(), dir, clampTerminal(cols), clampTerminal(rows))
	if e != nil {
		return "", e
	}
	id := fmt.Sprintf("personal-%d", time.Now().UnixNano())
	term := &personalTerminal{proc: proc, done: make(chan struct{})}
	b.mu.Lock()
	if b.terminals == nil {
		b.terminals = map[string]*personalTerminal{}
	}
	b.terminals[id] = term
	b.mu.Unlock()
	go func() {
		buf := make([]byte, 4096)
		for {
			n, er := proc.Read(buf)
			if n > 0 {
				b.emit("desktop:terminal:data", map[string]string{"id": id, "data": string(buf[:n])})
			}
			if er != nil {
				break
			}
		}
		_ = proc.Close()
		b.mu.Lock()
		delete(b.terminals, id)
		b.mu.Unlock()
		close(term.done)
		b.emit("desktop:terminal:exit", map[string]string{"id": id})
	}()
	return id, nil
}
func clampTerminal(n int) int {
	if n < 1 {
		return 24
	}
	if n > 65535 {
		return 65535
	}
	return n
}
func (b *Backend) WritePersonalTerminal(id, data string) error {
	b.mu.Lock()
	t := b.terminals[id]
	b.mu.Unlock()
	if t == nil {
		return errors.New("terminal is closed")
	}
	_, e := t.proc.Write([]byte(data))
	return e
}
func (b *Backend) ResizePersonalTerminal(id string, cols, rows int) error {
	b.mu.Lock()
	t := b.terminals[id]
	b.mu.Unlock()
	if t == nil {
		return errors.New("terminal is closed")
	}
	return t.proc.Resize(clampTerminal(cols), clampTerminal(rows))
}
func (b *Backend) StopPersonalTerminal(id string) error {
	b.mu.Lock()
	t := b.terminals[id]
	if t != nil {
		delete(b.terminals, id)
	}
	b.mu.Unlock()
	if t == nil {
		return nil
	}
	closeErr := t.proc.Close()
	select {
	case <-t.done:
		return closeErr
	case <-time.After(2 * time.Second):
		if closeErr != nil {
			return fmt.Errorf("terminal did not stop: %w", closeErr)
		}
		return errors.New("terminal did not stop")
	}
}

func NewBackend() (*Backend, error) {
	m, e := deployment.New()
	if e != nil {
		return nil, e
	}
	info, e := m.Connection()
	if e != nil {
		if !errors.Is(e, deployment.ErrGatewayNotRunning) {
			return nil, fmt.Errorf("connect to local gateway: %w", e)
		}
		info, e = m.Start(context.Background())
		if e != nil {
			return nil, fmt.Errorf("start local gateway: %w", e)
		}
	}
	store, _ := sessions.DefaultStore()
	return &Backend{api: transport.NewNetworkClient(info.URL, info.Token), connectionInfo: m.Connection, store: store}, nil
}
func NewBackendWithAPI(api client.API) *Backend { return &Backend{api: api} }
func (b *Backend) setApp(app *application.App)  { b.mu.Lock(); b.app = app; b.mu.Unlock() }
func (b *Backend) emit(n string, v any) {
	b.mu.Lock()
	a := b.app
	b.mu.Unlock()
	if a != nil {
		a.Event.Emit(n, v)
	}
}
func (b *Backend) ManagedConfig(scope gateway.ConfigScope) (client.Config, error) {
	if scope == gateway.ConfigGlobal {
		managed, err := config.ReadManaged(".", config.ScopeGlobal)
		if err != nil {
			return client.Config{}, err
		}
		return managedClientConfig(managed), nil
	}

	b.mu.Lock()
	id := b.active
	b.mu.Unlock()
	if id == "" {
		return client.Config{}, errors.New("no session selected")
	}
	return b.api.Config(context.Background(), id, scope)
}
func managedClientConfig(m config.ManagedConfig) client.Config {
	layer := gateway.ConfigLayerView{Providers: m.Providers, Models: m.Models, Subagents: m.Subagents, MCP: m.MCP, Permissions: m.Permissions, RTK: m.RTK, Context: m.Context, Budget: m.Budget, Web: m.Web, Cache: m.Cache, Goal: m.Goal, SubagentConcurrency: m.SubagentConcurrency, MaxPanes: m.MaxPanes, Presence: m.Presence, Explicit: m.Explicit}
	return gateway.ConfigView{Scope: gateway.ConfigGlobal, Layer: layer, Providers: m.Providers, Models: m.Models, Subagents: m.Subagents, MCP: m.MCP, Permissions: m.Permissions, RTK: m.RTK, Context: m.Context, Budget: m.Budget, Web: m.Web, Cache: m.Cache, SubagentConcurrency: m.SubagentConcurrency, MaxPanes: m.MaxPanes}
}
func (b *Backend) UpdateManagedConfig(scope gateway.ConfigScope, patch config.ManagedPatch) error {

	b.mu.Lock()
	id := b.active
	b.mu.Unlock()
	if id == "" {
		return errors.New("no session selected")
	}
	return configError(b.api.UpdateConfig(context.Background(), id, client.ConfigUpdate{Scope: scope, Patch: patch}))
}

// configError makes the "turn active" rejection actionable in the GUI instead
// of surfacing a bare protocol error.
func configError(err error) error {
	if errors.Is(err, gateway.ErrConfigBusy) {
		return fmt.Errorf("%w. Cancel the active turn or wait for it to finish, then try again", err)
	}
	return err
}
func (b *Backend) ValidateDirectory(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return errors.New("directory path is required")
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("path is not a directory")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if _, err = os.ReadDir(abs); err != nil {
		return err
	}
	return nil
}
func (b *Backend) PickDirectory() (string, error) {
	b.mu.Lock()
	app := b.app
	b.mu.Unlock()
	if app == nil {
		return "", errors.New("directory picker unavailable")
	}
	return app.Dialog.OpenFile().CanChooseDirectories(true).CanChooseFiles(false).PromptForSingleSelection()
}
func (b *Backend) Config() (client.Config, error) {
	b.mu.Lock()
	id := b.active
	b.mu.Unlock()
	if id == "" {
		return client.Config{}, errors.New("no session selected")
	}
	return b.api.Config(context.Background(), id, gateway.ConfigProject)
}
func (b *Backend) UpdateSessionConfig(model, effort, permission *string) error {
	b.mu.Lock()
	id := b.active
	b.mu.Unlock()
	if id == "" {
		return errors.New("no session selected")
	}
	return configError(b.api.UpdateConfig(context.Background(), id, client.ConfigUpdate{Scope: gateway.ConfigSession, SessionModel: model, SessionEffort: effort, SessionPermission: permission}))
}
func (b *Backend) SlashCommands() []tui.SlashCommand {
	return append([]tui.SlashCommand(nil), tui.DesktopCommands...)
}
func (b *Backend) GoalStatus() (*client.Goal, error) {
	b.mu.Lock()
	id := b.active
	b.mu.Unlock()
	if id == "" {
		return nil, errors.New("no session selected")
	}
	return b.api.GoalStatus(context.Background(), id)
}
func (b *Backend) StartGoal(objective string) error {
	b.mu.Lock()
	id := b.active
	b.mu.Unlock()
	if id == "" {
		return errors.New("no session selected")
	}
	return b.api.StartGoal(context.Background(), id, objective)
}
func (b *Backend) StopGoal() error {
	b.mu.Lock()
	id := b.active
	b.mu.Unlock()
	if id == "" {
		return errors.New("no session selected")
	}
	return b.api.StopGoal(context.Background(), id)
}
func (b *Backend) RunCommand(command string) error {
	text := strings.TrimSpace(command)
	name, arg, _ := strings.Cut(text, " ")
	arg = strings.TrimSpace(arg)
	switch name {
	case "/cancel":
		return b.Cancel()
	case "/goal":
		if arg == "" || arg == "status" {
			b.mu.Lock()
			id := b.active
			b.mu.Unlock()
			if id == "" {
				return errors.New("no session selected")
			}
			g, err := b.api.GoalStatus(context.Background(), id)
			if err != nil {
				return err
			}
			b.emit("desktop:goal", map[string]any{"session": id, "goal": g})
			return nil
		}
		if arg == "stop" {
			return b.StopGoal()
		}
		return b.StartGoal(arg)
	case "/clear":
		b.emit("desktop:command", map[string]string{"command": "clear"})
		return nil
	case "/copy":
		b.emit("desktop:command", map[string]string{"command": "copy"})
		return nil
	case "/new":
		session, err := b.NewSession(".")
		if err != nil {
			return err
		}
		b.emit("desktop:command", map[string]string{"command": "new", "session": session.ID})
		return nil
	case "/permissions":
		if arg == "" {
			return errors.New("usage: /permissions plan|manual|auto|bypass")
		}
		return b.UpdateSessionConfig(nil, nil, &arg)
	case "/model":
		b.emit("desktop:command", map[string]string{"command": "model"})
		return nil
	case "/settings":
		b.emit("desktop:command", map[string]string{"command": "settings"})
		return nil
	case "/usage":
		b.emit("desktop:command", map[string]string{"command": "usage"})
		return nil
	default:
		return fmt.Errorf("%s is not supported in the desktop client; it was not sent to the model", name)
	}
}
func (b *Backend) PendingInteractions() ([]client.Interaction, error) {
	b.mu.Lock()
	id := b.active
	b.mu.Unlock()
	if id == "" {
		return nil, nil
	}
	return b.api.PendingInteractions(context.Background(), id)
}
func (b *Backend) Usage() ([]client.Usage, error) {
	b.mu.Lock()
	id := b.active
	b.mu.Unlock()
	if id == "" {
		return nil, nil
	}
	return b.api.Usage(context.Background(), id)
}
func (b *Backend) History() ([]client.HistoryRecord, error) {
	page, e := b.HistoryPage(0, 500)
	return page.Records, e
}
func (b *Backend) SearchTranscriptAsync(query string, limit int) ([]client.SearchMatch, error) {
	return b.SearchHistory(query, limit)
}
func (b *Backend) SearchHistory(query string, limit int) ([]sessions.SearchMatch, error) {
	b.mu.Lock()
	id := b.active
	b.mu.Unlock()
	return b.SearchTranscript(context.Background(), sessions.SearchOptions{Query: query, Scope: "current", CurrentSession: id, SessionID: id, Limit: limit})
}

// SearchAllScans every stored session transcript with bounded page reads and returns
// at most limit matches sorted by recency. It never loads full histories.
func (b *Backend) SearchAllScopes(query string, limit int) ([]client.SearchMatch, error) {
	if query == "" || limit <= 0 {
		return nil, errors.New("search requires a non-empty query and positive limit")
	}
	if limit > 50 {
		limit = 50
	}
	return b.store.SearchContext(context.Background(), sessions.SearchOptions{Query: query, Scope: "global", Limit: limit})
}
func (b *Backend) SearchTranscript(ctx context.Context, o client.SearchOptions) ([]client.SearchMatch, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if b.store == nil {
		return nil, errors.New("session store unavailable")
	}
	b.mu.Lock()
	active := b.active
	b.mu.Unlock()
	if o.Scope == "current" {
		o.CurrentSession = active
		if o.SessionID == "" {
			o.SessionID = active
		}
	}
	if o.ProjectDir == "" && o.Scope == "project" {
		ss, e := b.api.List(ctx)
		if e != nil {
			return nil, e
		}
		for _, s := range ss {
			if s.ID == active {
				o.ProjectDir = s.WorkingDir
				break
			}
		}
	}
	return b.store.Search(o)
}

// HistoryAroundRecord returns a bounded chronological slice of session history
// centered on recordID. The GUI uses it to jump from a transcript search match
// straight to the matching message without loading the full history.
func (b *Backend) HistoryAroundRecord(sessionID, recordID string, window int) (client.HistoryPage, error) {
	if window < 1 {
		window = 8
	}
	if window > 100 {
		window = 100
	}
	if sessionID == "" || recordID == "" {
		return client.HistoryPage{}, errors.New("session and record identifiers are required")
	}
	if b.store == nil {
		return client.HistoryPage{}, errors.New("session store unavailable")
	}
	matches, err := b.store.SearchContext(context.Background(), sessions.SearchOptions{Scope: "current", CurrentSession: sessionID, SessionID: sessionID, Around: recordID, Window: window})
	if err != nil {
		return client.HistoryPage{}, err
	}
	center := -1
	for i, m := range matches {
		if m.RecordID == recordID {
			center = i
			break
		}
	}
	if center < 0 {
		return client.HistoryPage{}, errors.New("record not found in session history")
	}
	start := max(0, matches[center].Index-center)
	page, err := b.store.LoadPage(sessionID, start, len(matches))
	if err != nil {
		return client.HistoryPage{}, err
	}
	records := make([]client.HistoryRecord, 0, len(page.Records))
	for _, r := range page.Records {
		x := client.HistoryRecord{ID: r.ID, Type: r.Type, At: r.At, Content: r.Content, ToolCallID: r.ToolCallID, ToolName: r.ToolName, Output: r.Output, Error: r.Error, AgentID: r.AgentID, Duration: r.Duration}
		for _, c := range r.Calls {
			x.Calls = append(x.Calls, client.ToolCall{ID: c.ID, Name: c.Name, Arguments: string(c.Arguments)})
		}
		if r.Call != nil {
			x.Calls = append(x.Calls, client.ToolCall{ID: r.Call.ID, Name: r.Call.Name, Arguments: string(r.Call.Arguments)})
		}
		records = append(records, x)
	}
	return client.HistoryPage{Records: records, Offset: start, Total: page.Total, HasMore: page.HasMore}, nil
}
func (b *Backend) LoadHistoryPage(offset, limit int) (client.HistoryPage, error) {
	return b.HistoryPage(offset, limit)
}
func (b *Backend) LoadHistoryPageBefore(end, limit int) (client.HistoryPage, error) {
	b.mu.Lock()
	id := b.active
	b.mu.Unlock()
	if id == "" {
		return client.HistoryPage{}, nil
	}
	paged, ok := b.api.(client.PagedHistoryAPI)
	if !ok {
		return client.HistoryPage{}, errors.New("paged history unavailable")
	}
	return client.HistoryBefore(context.Background(), paged, id, end, limit)
}

func (b *Backend) HistoryPage(offset, limit int) (client.HistoryPage, error) {
	b.mu.Lock()
	id := b.active
	b.mu.Unlock()
	if id == "" {
		return client.HistoryPage{}, nil
	}
	if offset < 0 || limit < 1 || limit > 1000 {
		return client.HistoryPage{}, errors.New("invalid history page bounds")
	}
	if api, ok := b.api.(client.PagedHistoryAPI); ok {
		return api.HistoryPage(context.Background(), id, offset, limit)
	}
	return client.HistoryPage{}, errors.New("paged history unavailable")
}

// newestHistoryPage loads the newest limit records without ever materializing
// older transcript content. The page offset reflects where the returned window
// starts, so callers can page backwards from page.Offset to reach older
// records.
func newestHistoryPage(paged client.PagedHistoryAPI, id string, limit int) (client.HistoryPage, error) {
	first, err := paged.HistoryPage(context.Background(), id, 0, 1)
	if err != nil {
		return client.HistoryPage{}, err
	}
	return client.HistoryBefore(context.Background(), paged, id, first.Total, limit)
}

// NewestHistoryPage returns the newest limit records of the active session as
// one bounded page. The GUI reloads its conversation tail through this binding
// after a turn completes; older records remain reachable by paging backwards
// from the returned offset.
func (b *Backend) NewestHistoryPage(limit int) (client.HistoryPage, error) {
	if limit < 1 || limit > 1000 {
		return client.HistoryPage{}, errors.New("invalid history page bounds")
	}
	b.mu.Lock()
	id := b.active
	b.mu.Unlock()
	if id == "" {
		return client.HistoryPage{}, nil
	}
	paged, ok := b.api.(client.PagedHistoryAPI)
	if !ok {
		return client.HistoryPage{}, errors.New("paged history unavailable")
	}
	return newestHistoryPage(paged, id, limit)
}
func (b *Backend) Sessions() ([]client.Session, error) { return b.api.List(context.Background()) }
func (b *Backend) RenameSession(id, title string) error {
	return b.api.Rename(context.Background(), id, title)
}
func (b *Backend) NewSession(dir string) (client.Session, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		dir = "."
	}
	if !filepath.IsAbs(dir) {
		workingDir, err := os.Getwd()
		if err != nil {
			return client.Session{}, fmt.Errorf("resolve session working directory: %w", err)
		}
		dir = filepath.Join(workingDir, dir)
	}
	s, e := b.api.Create(context.Background(), dir)
	if e == nil {
		_, e = b.OpenSession(s.ID)
	}
	return s, e
}
func (b *Backend) OpenSession(id string) (ViewState, error) {
	b.mu.Lock()
	b.openSeq++
	seq := b.openSeq
	b.mu.Unlock()
	superseded := errors.New("session open superseded")
	current := func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return b.openSeq == seq
	}
	fail := func(err error) (ViewState, error) {
		if current() {
			b.markDisconnected(err)
		}
		return ViewState{}, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	session, e := b.api.Resume(ctx, id)
	if e != nil {
		cancel()
		return fail(e)
	}
	if !current() {
		cancel()
		return ViewState{}, superseded
	}
	sub, e := client.SubscribePresentation(ctx, b.api, id, 0)
	if e != nil {
		cancel()
		return fail(e)
	}
	var history []client.HistoryRecord
	var historyPage client.HistoryPage
	if paged, ok := b.api.(client.PagedHistoryAPI); ok {
		historyPage, e = newestHistoryPage(paged, id, 500)
		history = historyPage.Records
	} else {
		e = errors.New("paged history unavailable")
	}
	if e != nil || !current() {
		sub.Close()
		cancel()
		if e == nil {
			e = superseded
		}
		if !current() {
			return ViewState{}, e
		}
		return fail(e)
	}
	interactions, e := b.api.PendingInteractions(context.Background(), id)
	if e != nil || !current() {
		sub.Close()
		cancel()
		if e == nil {
			e = superseded
		}
		if !current() {
			return ViewState{}, e
		}
		return fail(e)
	}
	b.mu.Lock()
	if b.openSeq != seq {
		b.mu.Unlock()
		sub.Close()
		cancel()
		return ViewState{}, superseded
	}
	old, oldCancel := b.sub, b.cancel
	if oldCancel != nil {
		oldCancel()
	}
	b.active = id
	b.sub = sub
	b.cancel = cancel
	b.mu.Unlock()
	if old != nil {
		old.Close()
	}
	state := ViewState{Connected: true, Session: session, Sessions: mustSessions(b.api), Snapshot: sub.Snapshot, History: history, HistoryPage: historyPage, Interactions: interactions}
	b.emit("desktop:state", state)
	go b.pump(ctx, id, sub)
	return state, nil
}
func (b *Backend) markDisconnected(err error) {
	b.emit("desktop:connection", map[string]any{"connected": false})
	b.emit("desktop:error", connectionMessage(err))
}

func connectionMessage(err error) string {
	if err == nil {
		return "Gateway connection failed."
	}
	if errors.Is(err, transport.ErrProtocolVersion) {
		return "Gateway protocol is incompatible. Update FeatherAgent or reconnect to a v1 gateway."
	}
	return "Could not connect to the gateway: " + err.Error() + ". Check that it is running and that the saved connection settings are current; use featheragent gateway status for details."
}
func mustSessions(a client.API) []client.Session { s, _ := a.List(context.Background()); return s }
func (b *Backend) isCurrentSubscription(id string, sub *client.Subscription) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.active == id && b.sub == sub
}

func (b *Backend) pump(ctx context.Context, id string, s *client.Subscription) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-s.Events:
			if ctx.Err() != nil || !b.isCurrentSubscription(id, s) {
				return
			}
			if !ok {
				b.clearComputerUseIndicator(id)
				b.recover(ctx, id, s)
				return
			}
			b.handleComputerUseEvent(id, ev.Event)

			b.emit("desktop:event", ev)

			if ev.Event.Type == "agent.completed" ||
				ev.Event.Type == "agent.cancelled" ||
				ev.Event.Type == "agent.failed" {
				x, err := b.api.PendingInteractions(ctx, id)
				if err == nil && b.isCurrentSubscription(id, s) {
					b.emit("desktop:interactions", x)
				}
				if ev.Event.Type == "agent.completed" {
					b.finishComputerUseTurn(id)
				} else {
					b.clearComputerUseIndicator(id)
				}
			}
		}
	}
}

func (b *Backend) recover(ctx context.Context, id string, previous *client.Subscription) {
	if ctx.Err() != nil || !b.isCurrentSubscription(id, previous) {
		return
	}

	b.emit("desktop:connection", map[string]any{"connected": false})

	for i := 0; i < 30; i++ {
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}

		if !b.isCurrentSubscription(id, previous) {
			return
		}
		if b.connectionInfo != nil {
			info, err := b.connectionInfo()
			if err != nil {
				continue
			}
			if network, ok := b.api.(*transport.NetworkClient); ok {
				network.SetEndpoint(info.URL, info.Token)
			}
		}

		session, err := b.api.Resume(ctx, id)
		if err != nil {
			continue
		}

		sub, err := client.SubscribePresentation(ctx, b.api, id, 0)
		if err != nil {
			continue
		}

		var history []client.HistoryRecord
		var hp client.HistoryPage
		if paged, ok := b.api.(client.PagedHistoryAPI); ok {
			hp, err = newestHistoryPage(paged, id, 500)
			history = hp.Records
		} else {
			err = errors.New("paged history unavailable")
		}
		if err != nil {
			sub.Close()
			continue
		}

		interactions, err := b.api.PendingInteractions(ctx, id)
		if err != nil {
			sub.Close()
			continue
		}

		sessions, err := b.api.List(ctx)
		if err != nil {
			sub.Close()
			continue
		}

		b.mu.Lock()
		if ctx.Err() != nil || b.active != id || b.sub != previous {
			b.mu.Unlock()
			sub.Close()
			return
		}
		b.sub = sub
		b.mu.Unlock()

		previous.Close()

		state := ViewState{Connected: true, Session: session, Snapshot: sub.Snapshot, History: history, HistoryPage: hp, Interactions: interactions, Sessions: sessions}

		if ctx.Err() != nil || !b.isCurrentSubscription(id, sub) {
			sub.Close()
			return
		}

		b.emit("desktop:state", state)
		b.emit("desktop:connection", map[string]any{"connected": true})

		go b.pump(ctx, id, sub)
		return
	}

	if ctx.Err() == nil && b.isCurrentSubscription(id, previous) {
		b.emit("desktop:error", "Gateway connection lost. Retry or restart the gateway.")
	}
}

func (b *Backend) Send(text string) error {
	b.mu.Lock()
	id := b.active
	b.mu.Unlock()
	if id == "" {
		return errors.New("no session selected")
	}
	turn, e := b.api.Start(context.Background(), id, text)
	if e != nil {
		return e
	}
	go func() {
		for ev := range turn.Events {
			b.mu.Lock()
			current := b.active == id
			b.mu.Unlock()
			if !current {
				return
			}
			b.emit("desktop:turn_event", ev)
		}
		payload := map[string]any{"SessionID": id, "Cancelled": false, "Failed": false, "Outcome": "completed"}
		if turn.Result != nil {
			result := <-turn.Result
			if result.Err != nil {
				if errors.Is(result.Err, context.Canceled) || errors.Is(result.Err, context.DeadlineExceeded) {
					payload["Cancelled"] = true
					payload["Outcome"] = "cancelled"
				} else {
					payload["Failed"] = true
					payload["Outcome"] = "failed"
				}
			}
		}
		b.mu.Lock()
		current := b.active == id
		b.mu.Unlock()
		if current {
			b.emit("desktop:turn_done", payload)
		}
	}()
	return nil
}
func (b *Backend) Cancel() error {
	b.mu.Lock()
	id := b.active
	b.mu.Unlock()
	if id == "" {
		return errors.New("no session selected")
	}
	return b.api.Cancel(context.Background(), id)
}
func (b *Backend) EmergencyStopComputerUse(id string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("session ID is required")
	}
	err := b.api.EmergencyStopComputerUse(context.Background(), id)
	if err == nil {
		b.clearComputerUseIndicator(id)
	}
	return err
}

// EmergencyStopActiveComputerUse is exposed to the small system-wide Stop
// window. It stops only sessions currently represented by this indicator.
func (b *Backend) EmergencyStopActiveComputerUse() error {
	b.mu.Lock()
	indicator := b.computerUseIndicator
	b.mu.Unlock()
	if indicator == nil {
		return errors.New("Computer Use is not active")
	}
	ids := indicator.activeSessions()
	var result error
	for _, id := range ids {
		result = errors.Join(result, b.EmergencyStopComputerUse(id))
	}
	return result
}
func (b *Backend) Respond(id string, answers []string) error {
	b.mu.Lock()
	session := b.active
	b.mu.Unlock()
	if session == "" {
		return errors.New("no session selected")
	}
	xs, e := b.api.PendingInteractions(context.Background(), session)
	if e != nil {
		return e
	}
	for _, x := range xs {
		if x.ID == id {
			return b.api.RespondInteraction(context.Background(), session, x.TurnID, id, answers)
		}
	}
	return errors.New("interaction is no longer pending")
}
func (b *Backend) Close() {
	b.detach()
	b.mu.Lock()
	indicator := b.computerUseIndicator
	b.computerUseIndicator = nil
	b.mu.Unlock()
	if indicator != nil {
		indicator.close()
	}
	b.mu.Lock()
	ids := make([]string, 0, len(b.terminals))
	for id := range b.terminals {
		ids = append(ids, id)
	}
	b.mu.Unlock()
	for _, id := range ids {
		_ = b.StopPersonalTerminal(id)
	}
}
func (b *Backend) detach() {
	b.mu.Lock()
	b.openSeq++
	s, c := b.sub, b.cancel
	b.sub = nil
	b.cancel = nil
	b.active = ""
	b.mu.Unlock()
	if c != nil {
		c()
	}
	if s != nil {
		s.Close()
	}
}
