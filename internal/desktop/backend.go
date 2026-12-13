package desktop

import (
	"context"
	"errors"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/deployment"
	"github.com/featheragent/featheragent/internal/transport"
	"github.com/wailsapp/wails/v3/pkg/application"
	"sync"
	"time"
)

type Backend struct {
	mu     sync.Mutex
	app    *application.App
	api    client.API
	active string
	sub    *client.Subscription
	cancel context.CancelFunc
}
type ViewState struct {
	Connected    bool                   `json:"connected"`
	Session      client.Session         `json:"session"`
	Sessions     []client.Session       `json:"sessions"`
	Snapshot     client.Snapshot        `json:"snapshot"`
	History      []client.HistoryRecord `json:"history"`
	Interactions []client.Interaction   `json:"interactions"`
	Error        string                 `json:"error,omitempty"`
}

func NewBackend() (*Backend, error) {
	m, e := deployment.New()
	if e != nil {
		return nil, e
	}
	info, e := m.Connection()
	if e != nil {
		info, e = m.Start(context.Background())
		if e != nil {
			return nil, e
		}
	}
	return &Backend{api: transport.NewNetworkClient(info.URL, info.Token)}, nil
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
func (b *Backend) PendingInteractions() ([]client.Interaction, error) {
	b.mu.Lock()
	id := b.active
	b.mu.Unlock()
	if id == "" {
		return nil, nil
	}
	return b.api.PendingInteractions(context.Background(), id)
}
func (b *Backend) History() ([]client.HistoryRecord, error) {
	b.mu.Lock()
	id := b.active
	b.mu.Unlock()
	if id == "" {
		return nil, nil
	}
	return b.api.History(context.Background(), id)
}
func (b *Backend) Sessions() ([]client.Session, error) { return b.api.List(context.Background()) }
func (b *Backend) NewSession(dir string) (client.Session, error) {
	if dir == "" {
		dir = "."
	}
	s, e := b.api.Create(context.Background(), dir)
	if e == nil {
		_, e = b.OpenSession(s.ID)
	}
	return s, e
}
func (b *Backend) OpenSession(id string) (ViewState, error) {
	ctx, cancel := context.WithCancel(context.Background())
	sub, e := b.api.Subscribe(ctx, id, 0)
	if e != nil {
		cancel()
		b.markDisconnected(e)
		return ViewState{}, e
	}
	session, e := b.api.Resume(context.Background(), id)
	if e != nil {
		sub.Close()
		cancel()
		b.markDisconnected(e)
		return ViewState{}, e
	}
	history, e := b.api.History(context.Background(), id)
	if e != nil {
		sub.Close()
		cancel()
		b.markDisconnected(e)
		return ViewState{}, e
	}
	interactions, e := b.api.PendingInteractions(context.Background(), id)
	if e != nil {
		sub.Close()
		cancel()
		b.markDisconnected(e)
		return ViewState{}, e
	}
	b.mu.Lock()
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
	state := ViewState{Connected: true, Session: session, Sessions: mustSessions(b.api), Snapshot: sub.Snapshot, History: history, Interactions: interactions}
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
func (b *Backend) pump(ctx context.Context, id string, s *client.Subscription) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-s.Events:
			if !ok {
				if ctx.Err() == nil {
					b.recover(id)
				}
				return
			}
			b.emit("desktop:event", ev)
			if ev.Event.Type == "agent.completed" || ev.Event.Type == "agent.cancelled" || ev.Event.Type == "agent.failed" {
				x, _ := b.api.PendingInteractions(context.Background(), id)
				b.emit("desktop:interactions", x)
			}
		}
	}
}
func (b *Backend) recover(id string) {
	b.emit("desktop:connection", map[string]any{"connected": false})
	for i := 0; i < 30; i++ {
		time.Sleep(500 * time.Millisecond)
		b.mu.Lock()
		active := b.active == id
		b.mu.Unlock()
		if !active {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		sub, e := b.api.Subscribe(ctx, id, 0)
		cancel()
		if e == nil {
			h, historyErr := b.api.History(context.Background(), id)
			if historyErr != nil {
				sub.Close()
				continue
			}
			in, interactionErr := b.api.PendingInteractions(context.Background(), id)
			if interactionErr != nil {
				sub.Close()
				continue
			}
			b.mu.Lock()
			if b.active != id {
				b.mu.Unlock()
				sub.Close()
				return
			}
			old := b.sub
			b.sub = sub
			b.mu.Unlock()
			if old != nil {
				old.Close()
			}
			session, sessionErr := b.api.Resume(context.Background(), id)
			if sessionErr != nil {
				sub.Close()
				continue
			}
			state := ViewState{Connected: true, Session: session, Snapshot: sub.Snapshot, History: h, Interactions: in, Sessions: mustSessions(b.api)}
			b.emit("desktop:state", state)
			b.emit("desktop:connection", map[string]any{"connected": true})
			ctx2, cancel2 := context.WithCancel(context.Background())
			b.mu.Lock()
			b.cancel = cancel2
			b.mu.Unlock()
			go b.pump(ctx2, id, sub)
			return
		}
	}
	b.emit("desktop:error", "Gateway connection lost. Retry or restart the gateway.")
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
			b.emit("desktop:turn_event", ev)
		}
		if turn.Result != nil {
			<-turn.Result
		}
		b.emit("desktop:turn_done", nil)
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
func (b *Backend) Close() { b.detach() }
func (b *Backend) detach() {
	b.mu.Lock()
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
