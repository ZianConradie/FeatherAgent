// Package gateway owns session runtimes and their independent turn lifetimes.
package gateway

import (
	"context"
	"errors"
	"sync"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/runtimebuild"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/tokens"
	"github.com/featheragent/featheragent/internal/tools"
	"github.com/featheragent/featheragent/internal/usage"
)

var (
	ErrClosed   = errors.New("gateway is closed")
	ErrBusy     = errors.New("session already has an active turn")
	ErrNotFound = errors.New("session not found")
)

type Options struct {
	Store       *sessions.Store
	UsageStore  *usage.Store
	Live        bool
	Interactive bool
}
type Gateway struct {
	mu                sync.Mutex
	closed            bool
	sessions          map[string]*entry
	store             *sessions.Store
	usageStore        *usage.Store
	live, interactive bool
}
type entry struct {
	mu        sync.Mutex
	session   *sessions.Runtime
	active    *turn
	steering  chan string
	closing   bool
	closed    bool
	closeErr  error
	closeDone chan struct{}
}
type turn struct {
	cancel context.CancelFunc
	done   chan struct{}
}
type Handle struct {
	Events <-chan agent.Event
	Result <-chan agent.Result
}

func New(opts Options) (*Gateway, error) {
	store := opts.Store
	if store == nil {
		var err error
		store, err = sessions.DefaultStore()
		if err != nil {
			return nil, err
		}
	}
	us := opts.UsageStore
	if us == nil {
		var err error
		us, err = usage.DefaultStore()
		if err != nil {
			return nil, err
		}
	}
	return &Gateway{sessions: map[string]*entry{}, store: store, usageStore: us, live: opts.Live, interactive: opts.Interactive}, nil
}
func (g *Gateway) Create(ctx context.Context, dir string) (*sessions.Runtime, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return nil, ErrClosed
	}
	meta, err := g.store.Create(dir)
	if err != nil {
		return nil, err
	}
	return g.construct(meta)
}
func (g *Gateway) Resume(ctx context.Context, id string) (*sessions.Runtime, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return nil, ErrClosed
	}
	if e := g.sessions[id]; e != nil {
		return e.session, nil
	}
	loaded, err := g.store.Load(id)
	if err != nil {
		return nil, err
	}
	return g.construct(loaded.Metadata)
}
func (g *Gateway) construct(meta sessions.Metadata) (*sessions.Runtime, error) {
	tracker, err := usage.NewTracker(g.usageStore)
	if err != nil {
		return nil, err
	}
	tracker.SetSession(meta.ID)
	counter := tokens.New()
	runtime, skills, clarifications, subs, err := runtimebuild.Build(meta.WorkingDir, meta.ID, g.live, g.interactive, g.store, tracker, counter)
	if err != nil {
		return nil, err
	}
	wrapped, err := sessions.Resume(g.store, meta.ID, runtime)
	if err != nil {
		if runtime.Close != nil {
			_ = runtime.Close()
		}
		return nil, err
	}
	wrapped.Usage = tracker
	wrapped.SideProvider = runtime.SideProvider
	wrapped.Skills = skills
	wrapped.Clarifications = clarifications
	wrapped.Subagents = subs
	runtimebuild.BindSubagentPersistence(subs, g.store, meta.ID)
	if runtime.Registry != nil {
		if err := runtime.Registry.Register(&tools.SessionSearchTool{Store: g.store, CurrentSession: meta.ID, ProjectDir: meta.WorkingDir}); err != nil {
			if runtime.Close != nil {
				_ = runtime.Close()
			}
			return nil, err
		}
	}
	g.sessions[meta.ID] = &entry{session: wrapped, steering: make(chan string, 32)}
	return wrapped, nil
}
func (g *Gateway) Get(id string) (*sessions.Runtime, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return nil, ErrClosed
	}
	if e := g.sessions[id]; e != nil {
		return e.session, nil
	}
	return nil, ErrNotFound
}

// Start uses a gateway-owned context; ctx only controls request acceptance. Cancel is explicit.
func (g *Gateway) Start(ctx context.Context, id, input string, steering <-chan string) (Handle, error) {
	if err := ctx.Err(); err != nil {
		return Handle{}, err
	}
	g.mu.Lock()
	e := g.sessions[id]
	closed := g.closed
	g.mu.Unlock()
	if closed {
		return Handle{}, ErrClosed
	}
	if e == nil {
		return Handle{}, ErrNotFound
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return Handle{}, ErrClosed
	}
	if e.active != nil {
		return Handle{}, ErrBusy
	}
	runCtx, cancel := context.WithCancel(context.Background())
	t := &turn{cancel: cancel, done: make(chan struct{})}
	e.active = t
	var queue <-chan string = e.steering
	if steering != nil {
		queue = steering
	}
	ev, res := e.session.RunWithSteering(runCtx, input, queue)
	out := make(chan agent.Event, 1)
	result := make(chan agent.Result, 1)
	go func() {
		defer close(out)
		defer close(result)
		defer close(t.done)
		for item := range ev {
			select {
			case out <- item:
			case <-runCtx.Done():
			}
		}
		got := <-res
		select {
		case result <- got:
		default:
		}
		e.mu.Lock()
		if e.active == t {
			e.active = nil
		}
		e.mu.Unlock()
	}()
	return Handle{Events: out, Result: result}, nil
}
func (g *Gateway) Cancel(id string) error {
	g.mu.Lock()
	e := g.sessions[id]
	g.mu.Unlock()
	if e == nil {
		return ErrNotFound
	}
	e.mu.Lock()
	t := e.active
	e.mu.Unlock()
	if t != nil {
		t.cancel()
	}
	return nil
}
func (g *Gateway) CloseSession(id string) error {
	g.mu.Lock()
	e := g.sessions[id]
	if e != nil {
		delete(g.sessions, id)
	}
	g.mu.Unlock()
	if e == nil {
		return ErrNotFound
	}
	return closeEntry(e)
}
func closeEntry(e *entry) error {
	e.mu.Lock()
	if e.closing {
		done := e.closeDone
		e.mu.Unlock()
		if done != nil {
			<-done
		}
		e.mu.Lock()
		err := e.closeErr
		e.mu.Unlock()
		return err
	}
	e.closing = true
	e.closeDone = make(chan struct{})
	done := e.closeDone
	t := e.active
	e.mu.Unlock()
	if t != nil {
		t.cancel()
		<-t.done
	}
	var err error
	if e.session.Agent.Close != nil {
		err = e.session.Agent.Close()
	}
	e.mu.Lock()
	e.closeErr = err
	close(done)
	e.mu.Unlock()
	return err
}
func (g *Gateway) Shutdown() error {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return nil
	}
	g.closed = true
	list := make([]*entry, 0, len(g.sessions))
	for _, e := range g.sessions {
		list = append(list, e)
	}
	g.sessions = map[string]*entry{}
	g.mu.Unlock()
	var errs []error
	for _, e := range list {
		if err := closeEntry(e); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// LoadConfig validates global and project configuration for a session directory.
func LoadConfig(workDir string) (config.Config, error) { return config.Load(workDir) }

// Queue submits steering for the next provider round of the active session turn.
func (g *Gateway) Queue(id, input string) error {
	g.mu.Lock()
	e := g.sessions[id]
	closed := g.closed
	g.mu.Unlock()
	if closed {
		return ErrClosed
	}
	if e == nil {
		return ErrNotFound
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.active == nil {
		return ErrBusy
	}
	select {
	case e.steering <- input:
		return nil
	default:
		return errors.New("session steering queue is full")
	}
}
