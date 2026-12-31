// Package gateway owns session runtimes and their independent turn lifetimes.
package gateway

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/goal"
	"github.com/featheragent/featheragent/internal/mcp"
	"github.com/featheragent/featheragent/internal/runtimebuild"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/subagents"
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
	Store            *sessions.Store
	UsageStore       *usage.Store
	Live             bool
	Interactive      bool
	ReplayLimit      int
	SubscriberBuffer int
}
type Gateway struct {
	mu                sync.Mutex
	closed            bool
	sessions          map[string]*entry
	store             *sessions.Store
	usageStore        *usage.Store
	configMu          sync.Mutex
	replayLimit       int
	subscriberBuffer  int
	nextInteraction   atomic.Uint64
	live, interactive bool
}
type entry struct {
	mu                         sync.Mutex
	session                    *sessions.Runtime
	active                     *turn
	sideQuestions              int
	sideDone                   chan struct{}
	sideHistory                []SideQuestion
	nextSideQuestion           atomic.Uint64
	steering                   chan string
	queue                      *pendingMessageQueue
	queuePaused                bool
	goal                       *goalRun
	sequence                   uint64
	replay                     eventRing
	subscribers                map[uint64]*subscriber
	nextSubscriber             uint64
	state                      []agent.Message
	pending                    map[string]*pendingInteraction
	interactionHistory         map[string]Interaction
	configVersion              uint64
	permissionsRestartRequired bool
	compacting                 bool
	compactCancel              context.CancelFunc
	compactDone                chan struct{}
	subagentCancels            map[string]context.CancelFunc
	providerMu                 sync.Mutex
	providerHealth             map[string]ProviderHealth
	redact                     redactor
	closing                    bool
	closed                     bool
	closeErr                   error
	closeDone                  chan struct{}
	sessionMu                  sync.RWMutex
}
type turn struct {
	id         string
	cancel     context.CancelFunc
	cancelling bool
	finishing  bool
	done       chan struct{}
	goal       bool
	streamText strings.Builder
}
type subscriber struct {
	presentation bool
	id           uint64
	ch           chan Event
	done         chan struct{}
	closed       bool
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
	replay := opts.ReplayLimit
	if replay <= 0 {
		replay = 1024
	}
	buffer := opts.SubscriberBuffer
	if buffer <= 0 {
		buffer = 64
	}
	return &Gateway{sessions: map[string]*entry{}, store: store, usageStore: us, live: opts.Live, interactive: opts.Interactive, replayLimit: replay, subscriberBuffer: buffer}, nil
}
func (g *Gateway) Create(ctx context.Context, dir string) (*sessions.Runtime, error) {
	g.configMu.Lock()
	defer g.configMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Validate the live provider/model configuration before persisting a new
	// session record. Otherwise a first-run configuration error leaves a failed
	// entry in the session list even though no usable runtime was created.
	if g.live {
		cfg, err := config.Load(dir)
		if err != nil {
			return nil, err
		}
		if _, err := runtimebuild.ConfiguredRuntime(cfg); err != nil {
			return nil, err
		}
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
	g.configMu.Lock()
	defer g.configMu.Unlock()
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
	runtime, skills, clarifications, subs, err := runtimebuild.Build(meta.WorkingDir, meta.ID, g.live, true, g.store, tracker, counter)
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
	if runtime.SideProvider != nil {
		if _, tracked := runtime.SideProvider.(*usage.Provider); tracked {
			wrapped.SideProvider = runtime.SideProvider
		} else {
			wrapped.SideProvider = &usage.Provider{Inner: runtime.SideProvider, Tracker: tracker, Counter: counter, Category: "btw"}
		}
	} else {
		inner := runtime.Provider
		if tracked, ok := inner.(*usage.Provider); ok {
			inner = tracked.Inner
		}
		wrapped.SideProvider = &usage.Provider{Inner: inner, Tracker: tracker, Counter: counter, Category: "btw"}
	}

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
	e := &entry{session: wrapped, steering: make(chan string, 32), queue: newPendingMessageQueue(), subscribers: make(map[uint64]*subscriber), state: append([]agent.Message(nil), runtime.History...), pending: make(map[string]*pendingInteraction), interactionHistory: make(map[string]Interaction), subagentCancels: make(map[string]context.CancelFunc), providerHealth: make(map[string]ProviderHealth)}
	e.redact = redactorForRuntimeConfig(meta.WorkingDir)
	configureArchiveRedaction(wrapped.Archive, e.redact)
	wrapped.RedactEvent = func(event agent.Event) agent.Event { return redactEvent(event, e.redact) }
	wrapped.RedactRecord = func(record sessions.Record) sessions.Record { return redactSessionRecord(record, e.redact) }
	restored, hasRestoredGoal, loadGoalErr := loadGoalState(g.store, meta.ID)
	if loadGoalErr != nil {
		if runtime.Close != nil {
			_ = runtime.Close()
		}
		return nil, loadGoalErr
	}
	if hasRestoredGoal {
		e.goal = &goalRun{state: restored}
		if restored.Status == goal.StatusActive || restored.Status == goal.StatusJudging {
			now := time.Now().UTC()
			e.goal.state.Status = goal.StatusPaused
			e.goal.state.PausedReason = "gateway restarted during goal execution"
			e.goal.state.Notice = "Goal paused after gateway restart. State and last report were preserved; use /goal stop to leave goal mode or start a new goal to continue."
			e.goal.state.UpdatedAt = now
			e.goal.gen = 1
			if err := g.persistGoalStateLocked(e); err != nil {
				if runtime.Close != nil {
					_ = runtime.Close()
				}
				return nil, err
			}
		}
	}
	g.sessions[meta.ID] = e
	tracker.SetOnRecord(func(record usage.Event) {
		if record.SessionID != meta.ID {
			return
		}
		e.publish("", agent.Event{Type: agent.EventUsage, UsageRecord: &agent.UsageRecord{Category: record.Category, Model: record.Model, InputTokens: record.InputTokens, OutputTokens: record.OutputTokens, CachedTokens: record.CachedTokens, CacheCreationTokens: record.CacheCreationTokens, ReasoningTokens: record.ReasoningTokens, CachedKnown: record.CachedKnown, CacheCreationKnown: record.CacheCreationKnown, CostUSD: record.CostUSD, ProviderCostUSD: record.ProviderCostUSD}}, g.replayLimit)
	})
	if subs != nil {
		g.attachSubagents(e, subs)
	}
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
	g.configMu.Lock()
	defer g.configMu.Unlock()
	if err := ctx.Err(); err != nil {
		return Handle{}, err
	}
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return Handle{}, ErrClosed
	}
	e := g.sessions[id]
	if e == nil {
		g.mu.Unlock()
		return Handle{}, ErrNotFound
	}
	e.mu.Lock()
	g.mu.Unlock()
	defer e.mu.Unlock()
	if e.closing || e.closed {
		return Handle{}, ErrClosed
	}
	if e.compacting {
		return Handle{}, ErrBusy
	}
	if e.active != nil || goalBlocksQueue(e) {
		return Handle{}, ErrBusy
	}
	if e.permissionsRestartRequired {
		return Handle{}, ErrPermissionRestartRequired
	}
	if len(e.queue.Snapshot()) > 0 {
		return Handle{}, ErrBusy
	}
	h, _, err := g.startTurnLocked(e, input, steering, nil, false)
	return h, err
}

// startTurnLocked requires entry.mu to be held. Callers serialize configuration
// separately when necessary; this helper never acquires either lock. It initializes runtime channels synchronously and returns them;
// its caller owns admission and decides when a queued head can be consumed.
func (g *Gateway) startTurnLocked(e *entry, input string, steering <-chan string, previous *turn, goalTurn bool) (Handle, *turn, error) {
	if e.closing || e.closed {
		return Handle{}, nil, ErrClosed
	}
	if e.active != previous {
		return Handle{}, nil, ErrBusy
	}
	runCtx, cancel := context.WithCancel(context.Background())
	t := &turn{id: newTurnID(), cancel: cancel, done: make(chan struct{}), goal: goalTurn}
	e.active = t
	var queue <-chan string = e.steering
	if steering != nil {
		queue = steering
	}
	attachInteractionHandlers(g, e, t)
	name := mainProviderName(e.session.Session.WorkingDir)
	if _, ok := e.session.Agent.Provider.(*observedProvider); !ok {
		e.session.Agent.Provider = &observedProvider{inner: e.session.Agent.Provider, name: name, onResult: func(n string, err error) { g.recordProviderHealth(e, n, err) }}
	}
	if e.session.Agent.SideProvider != nil {
		if _, ok := e.session.Agent.SideProvider.(*observedProvider); !ok {
			e.session.Agent.SideProvider = &observedProvider{inner: e.session.Agent.SideProvider, name: name, onResult: func(n string, err error) { g.recordProviderHealth(e, n, err) }}
		}
	}
	ev, res := e.session.RunWithSteering(runCtx, input, queue)
	out := make(chan agent.Event, 1)
	result := make(chan agent.Result, 1)
	go func() {
		defer close(out)
		defer close(result)
		defer close(t.done)
		for item := range ev {
			e.publish(t.id, item, g.replayLimit)
			publicItem := redactEvent(item, e.redact)
			select {
			case out <- publicItem:
			default:
			}
		}
		got := <-res
		g.cancelTurnInteractions(e, t)
		publicResult := got
		publicResult.Text = redactText(got.Text, e.redact)
		if got.Err != nil {
			publicResult.Err = clientRedactedError(got.Err, e.redact)
		}
		select {
		case result <- publicResult:
		default:
		}
		g.finishTurn(e, t, got)
	}()
	return Handle{Events: out, Result: result}, t, nil
}

// finishTurn atomically owns completion and follow-up admission under entry.mu.
// No waiter runs while this lock is held; RunWithSteering is asynchronous.
func (g *Gateway) finishTurn(e *entry, t *turn, result agent.Result) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.active != t {
		return
	}
	if g.goalTurnFinished(e, t, result) {
		e.active = nil
		g.resumeQueueAfterGoalLocked(e)
		return
	}
	if result.Err != nil || e.closing || e.closed || e.permissionsRestartRequired {
		e.active = nil
		if result.Err != nil && !e.closing && !e.closed && !e.permissionsRestartRequired && !e.queuePaused {
			e.queuePaused = true
			g.publishQueueLocked(e, "paused", "", "")
		}
		return
	}
	e.active = nil
	g.scheduleQueueLocked(e)
}

// scheduleQueueLocked starts the FIFO head when the session is idle, unpaused
// and not blocked by an active, judging or paused goal.
func (g *Gateway) scheduleQueueLocked(e *entry) {
	if e.active != nil || e.queuePaused || e.closing || e.closed || e.permissionsRestartRequired || goalBlocksQueue(e) {
		return
	}
	snapshot := e.queue.Snapshot()
	if len(snapshot) == 0 {
		return
	}
	next := snapshot[0]
	if _, _, err := g.startTurnLocked(e, next.Text, nil, nil, false); err != nil {
		// The head is retained and execution is not retried automatically.
		e.active = nil
		return
	}
	got, ok := e.queue.Dequeue()
	if !ok || got.ID != next.ID {
		if e.active != nil && e.active.cancel != nil {
			e.active.cancel()
		}
		e.active = nil
		return
	}
	g.publishQueueLocked(e, "scheduled", got.ID, e.active.id)
}

// Steer queues guidance for the next provider round of an active turn.
func (g *Gateway) Steer(id, text string) error {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return ErrClosed
	}
	e := g.sessions[id]
	if e == nil {
		g.mu.Unlock()
		return ErrNotFound
	}
	e.mu.Lock()
	g.mu.Unlock()
	defer e.mu.Unlock()
	if e.closing || e.closed {
		return ErrClosed
	}
	if e.active == nil {
		if e.goal != nil && e.goal.state.Status == goal.StatusJudging {
			return g.steerGoalLocked(e, text)
		}
		return ErrBusy
	}
	if e.goal != nil && e.goal.state.Status == goal.StatusActive {
		// Goal steering must validate and persist the amendment before any
		// guidance is queued, and the queue must have room before mutation.
		return g.steerGoalLocked(e, text)
	}
	select {
	case e.steering <- text:
		return nil
	default:
		return errors.New("session steering queue is full")
	}
}

// SideQuestion asks the side provider using a copy of current history. It does not persist or mutate the main conversation.
func (g *Gateway) SideQuestion(ctx context.Context, id, question string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return "", ErrClosed
	}
	e := g.sessions[id]
	if e == nil {
		g.mu.Unlock()
		return "", ErrNotFound
	}
	e.mu.Lock()
	g.mu.Unlock()
	if e.closing || e.closed {
		e.mu.Unlock()
		return "", ErrClosed
	}
	runtime := e.session
	if runtime.SideProvider == nil && runtime.Agent.SideProvider == nil && runtime.Agent.Provider == nil {
		e.mu.Unlock()
		return "", errors.New("side-question provider unavailable")
	}
	questionState := SideQuestion{ID: fmt.Sprintf("btw-%d", e.nextSideQuestion.Add(1)), Question: question}
	e.sideHistory = append(e.sideHistory, questionState)
	g.publishSideQuestionLocked(e, "started", questionState)
	if e.sideQuestions == 0 {
		e.sideDone = make(chan struct{})
	}
	e.sideQuestions++
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		e.sideQuestions--
		if e.sideQuestions == 0 && e.sideDone != nil {
			close(e.sideDone)
			e.sideDone = nil
		}
		e.mu.Unlock()
	}()
	events, errs := runtime.AskSideQuestion(ctx, nil, question)
	var answer string
	var sideErr error
	for events != nil || errs != nil {
		select {
		case <-ctx.Done():
			sideErr = ctx.Err()
			events, errs = nil, nil
		case ev, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			answer += ev.TextDelta
		case err, ok := <-errs:
			if !ok {
				errs = nil
				continue
			}
			if err != nil {
				sideErr = err
				events, errs = nil, nil
			}
		}
	}
	e.mu.Lock()
	g.finishSideQuestionLocked(e, questionState.ID, answer, sideErr)
	e.mu.Unlock()
	return answer, sideErr
}

func (g *Gateway) finishSideQuestionLocked(e *entry, id, answer string, err error) {
	for i := range e.sideHistory {
		if e.sideHistory[i].ID == id {
			e.sideHistory[i].Answer = answer
			e.sideHistory[i].Completed = true
			if err != nil {
				e.sideHistory[i].Error = err.Error()
			}
			g.publishSideQuestionLocked(e, "completed", e.sideHistory[i])
			return
		}
	}
}

func (g *Gateway) publishSideQuestionLocked(e *entry, action string, question SideQuestion) {
	e.sequence++
	question.Question = redactText(question.Question, e.redact)
	question.Answer = redactText(question.Answer, e.redact)
	event := Event{SessionID: e.session.Session.ID, Sequence: e.sequence, SideQuestion: &SideQuestionUpdate{Action: action, Question: question}}
	e.replay.add(event, g.replayLimit)
	for _, sub := range e.subscribers {
		if sub.closed {
			continue
		}
		select {
		case sub.ch <- event:
		default:
			sub.closed = true
			delete(e.subscribers, sub.id)
			close(sub.ch)
			close(sub.done)
		}
	}
}

func (g *Gateway) Cancel(id string) error {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return ErrClosed
	}
	e := g.sessions[id]
	if e == nil {
		g.mu.Unlock()
		return ErrNotFound
	}
	e.mu.Lock()
	g.mu.Unlock()
	t := e.active
	compactCancel := e.compactCancel
	if e.goal != nil && (e.goal.state.Status == goal.StatusActive || e.goal.state.Status == goal.StatusJudging) {
		if e.goal.judgeCancel != nil {
			e.goal.judgeCancel()
			e.goal.judgeCancel = nil
		}
		e.goal.judging = false
		e.goal.gen++
		now := time.Now().UTC()
		e.goal.state.Status = goal.StatusStopped
		e.goal.state.Notice = "Goal stopped by cancellation."
		e.goal.state.UpdatedAt = now
		e.goal.state.CompletedAt = &now
		g.restoreGoalPromptLocked(e)
		if err := g.persistGoalStateLocked(e); err != nil {
			e.goal.state.Notice = strings.TrimSpace(e.goal.state.Notice + " Persistence failed: " + err.Error())
		}
		g.publishGoalLocked(e, "stopped", GoalUpdate{Notice: e.goal.state.Notice})
	}
	if t != nil {
		if !e.queuePaused {
			e.queuePaused = true
			g.publishQueueLocked(e, "paused", "", "")
		}
		if t.cancel != nil {
			t.cancelling = true
			t.cancel()
		}
	} else if e.goal != nil && e.goal.state.Status == goal.StatusStopped && !e.queuePaused {
		// Cancellation during judging has no active turn to interrupt; keep
		// cancellation's queue-paused behavior consistent.
		e.queuePaused = true
		g.publishQueueLocked(e, "paused", "", "")
	}
	if compactCancel != nil {
		compactCancel()
	}
	// Keep cancellation and the transition marker atomic with turn completion.
	e.mu.Unlock()
	if t != nil {
		g.cancelTurnInteractions(e, t)
	}
	return nil
}

// EmergencyStopComputerUse closes the session's native desktop-control
// backend without cancelling unrelated agent work or changing permission mode.
func (g *Gateway) EmergencyStopComputerUse(id string) error {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return ErrClosed
	}
	e := g.sessions[id]
	if e == nil {
		g.mu.Unlock()
		return ErrNotFound
	}
	e.mu.Lock()
	g.mu.Unlock()
	stop := e.session.Agent.EmergencyStopComputerUse
	e.mu.Unlock()
	if stop == nil {
		return errors.New("computer-use emergency stop is unavailable for this runtime")
	}
	return stop()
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
	return g.closeEntry(e)
}
func (g *Gateway) closeEntry(e *entry) error {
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
	e.queuePaused = true
	e.closeDone = make(chan struct{})
	done := e.closeDone
	t := e.active
	sideDone := e.sideDone
	compactCancel, compactDone := e.compactCancel, e.compactDone
	if e.goal != nil && e.goal.judgeCancel != nil {
		e.goal.gen++
		e.goal.judgeCancel()
		e.goal.judgeCancel = nil
		e.goal.judging = false
	}
	e.mu.Unlock()
	if manager, ok := e.session.Subagents.(*subagents.Manager); ok && manager != nil {
		_ = manager.Close()
	}
	if sideDone != nil {
		<-sideDone
	}
	if compactCancel != nil {
		compactCancel()
	}
	if compactDone != nil {
		<-compactDone
	}
	if t != nil {
		if t.cancel != nil {
			t.cancelling = true
			t.cancel()
		}
		<-t.done
	}
	g.cancelEntryInteractions(e)
	var err error
	if e.session.Agent.Close != nil {
		err = e.session.Agent.Close()
	}
	e.mu.Lock()
	for id, sub := range e.subscribers {
		if !sub.closed {
			sub.closed = true
			close(sub.ch)
			close(sub.done)
		}
		delete(e.subscribers, id)
	}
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
		if err := g.closeEntry(e); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// LoadConfig validates global and project configuration for a session directory.
func LoadConfig(workDir string) (config.Config, error) { return config.Load(workDir) }

// Queue accepts a user message into this session's independent FIFO.
// If idle, Queue starts the accepted message; if busy, it remains pending for handoff.
func (g *Gateway) Queue(id, input string) error {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return ErrClosed
	}
	e := g.sessions[id]
	if e == nil {
		g.mu.Unlock()
		return ErrNotFound
	}
	e.mu.Lock()
	g.mu.Unlock()
	defer e.mu.Unlock()
	if e.closing || e.closed {
		return ErrClosed
	}
	if e.permissionsRestartRequired {
		return ErrPermissionRestartRequired
	}
	if e.compacting {
		return ErrBusy
	}
	msg := e.queue.Enqueue(input)
	g.publishQueueLocked(e, "accepted", msg.ID, "")
	if e.active != nil || e.queuePaused || goalBlocksQueue(e) {
		return nil
	}
	nexts := e.queue.Snapshot()
	if len(nexts) == 0 || nexts[0].ID != msg.ID {
		return nil
	}
	_, _, err := g.startTurnLocked(e, msg.Text, nil, nil, false)
	if err != nil {
		e.active = nil
		return err
	}
	got, ok := e.queue.Dequeue()
	if !ok || got.ID != msg.ID {
		return errors.New("pending queue ownership changed during admission")
	}
	g.publishQueueLocked(e, "scheduled", got.ID, e.active.id)
	return nil
}

// PauseQueue prevents queued follow-ups from starting but does not cancel the active turn.
func (g *Gateway) PauseQueue(id string) error {
	e, err := g.lockSession(id)
	if err != nil {
		return err
	}
	defer e.mu.Unlock()
	if e.closing || e.closed {
		return ErrClosed
	}
	if !e.queuePaused {
		e.queuePaused = true
		g.publishQueueLocked(e, "paused", "", "")
	}
	return nil
}

// ResumeQueue unpauses the queue and starts its first pending message if the session is idle.
func (g *Gateway) ResumeQueue(id string) error {
	e, err := g.lockSession(id)
	if err != nil {
		return err
	}
	defer e.mu.Unlock()
	if e.closing || e.closed {
		return ErrClosed
	}
	if e.permissionsRestartRequired {
		return ErrPermissionRestartRequired
	}
	if e.compacting {
		return ErrBusy
	}
	wasPaused := e.queuePaused
	e.queuePaused = false
	if wasPaused {
		g.publishQueueLocked(e, "resumed", "", "")
	}
	if e.active != nil || goalBlocksQueue(e) {
		return nil
	}
	items := e.queue.Snapshot()
	if len(items) == 0 {
		return nil
	}
	m := items[0]
	_, _, err = g.startTurnLocked(e, m.Text, nil, nil, false)
	if err != nil {
		e.queuePaused = true
		return err
	}
	got, ok := e.queue.Dequeue()
	if !ok || got.ID != m.ID {
		if e.active != nil && e.active.cancel != nil {
			e.active.cancel()
		}
		e.active = nil
		e.queuePaused = true
		return errors.New("pending queue ownership changed during resume")
	}
	g.publishQueueLocked(e, "scheduled", got.ID, e.active.id)
	return nil
}

// ClearQueue removes pending messages without affecting the active turn or pause state.
func (g *Gateway) ClearQueue(id string) error {
	e, err := g.lockSession(id)
	if err != nil {
		return err
	}
	defer e.mu.Unlock()
	if e.closing || e.closed {
		return ErrClosed
	}
	hadPending := len(e.queue.Snapshot()) > 0
	e.queue.Clear()
	if hadPending {
		g.publishQueueLocked(e, "cleared", "", "")
	}
	return nil
}

// lockSession acquires gateway then session locks, releasing gateway.mu after the
// session has been pinned, matching Queue/Start admission and close ordering.
func (g *Gateway) lockSession(id string) (*entry, error) {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return nil, ErrClosed
	}
	e := g.sessions[id]
	if e == nil {
		g.mu.Unlock()
		return nil, ErrNotFound
	}
	e.mu.Lock()
	g.mu.Unlock()
	return e, nil
}

func (e *entry) queueStateLocked() QueueState {
	items := e.queue.Snapshot()
	state := QueueState{Paused: e.queuePaused, Messages: make([]QueuedMessage, 0, len(items))}
	for _, m := range items {
		state.Messages = append(state.Messages, QueuedMessage{ID: m.ID, Text: m.Text, Order: m.Accepted})
	}
	return state
}
func (g *Gateway) publishQueueLocked(e *entry, action, messageID, turnID string) {
	e.sequence++
	state := e.queueStateLocked()
	for i := range state.Messages {
		state.Messages[i].Text = redactText(state.Messages[i].Text, e.redact)
	}
	ev := Event{SessionID: e.session.Session.ID, TurnID: turnID, Sequence: e.sequence, Queue: &QueueUpdate{Action: action, State: state, MessageID: messageID, TurnID: turnID}}
	e.replay.add(ev, g.replayLimit)
	for _, sub := range e.subscribers {
		if sub.closed {
			continue
		}
		select {
		case sub.ch <- ev:
		default:
			sub.closed = true
			delete(e.subscribers, sub.id)
			close(sub.ch)
			close(sub.done)
		}
	}
}

// PendingMessages returns a detached FIFO snapshot for inspection.
func (g *Gateway) PendingMessages(id string) ([]PendingMessage, error) {
	g.mu.Lock()
	e := g.sessions[id]
	closed := g.closed
	if closed {
		g.mu.Unlock()
		return nil, ErrClosed
	}
	if e == nil {
		g.mu.Unlock()
		return nil, ErrNotFound
	}
	e.mu.Lock()
	g.mu.Unlock()
	defer e.mu.Unlock()
	if e.closing || e.closed {
		return nil, ErrClosed
	}
	items := e.queue.Snapshot()
	for i := range items {
		items[i].Text = redactText(items[i].Text, e.redact)
	}
	return items, nil
}

// Subscribe atomically establishes snapshot/replay and an incremental stream. If
// after is zero a snapshot is returned. If the cursor predates the ring, a
// current snapshot is returned with RecoveryRequired set.
func (g *Gateway) Subscribe(id string, after uint64) (*Subscription, error) {
	return g.subscribe(id, after, false)
}

func (g *Gateway) SubscribePresentation(id string, after uint64) (*Subscription, error) {
	return g.subscribe(id, after, true)
}

func (g *Gateway) subscribe(id string, after uint64, presentation bool) (*Subscription, error) {
	g.mu.Lock()
	e := g.sessions[id]
	closed := g.closed
	g.mu.Unlock()
	if closed {
		return nil, ErrClosed
	}
	if e == nil {
		return nil, ErrNotFound
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return nil, ErrClosed
	}
	rd := e.redact
	queueState := e.queueStateLocked()
	for i := range queueState.Messages {
		queueState.Messages[i].Text = redactText(queueState.Messages[i].Text, rd)
	}
	sideHistory := append([]SideQuestion(nil), e.sideHistory...)
	for i := range sideHistory {
		sideHistory[i].Question = redactText(sideHistory[i].Question, rd)
		sideHistory[i].Answer = redactText(sideHistory[i].Answer, rd)
	}
	history := e.session.AgentHistorySnapshot()
	sessionMeta := e.session.MetadataSnapshot()
	runtimeSnapshot := e.session.AgentRuntimeSnapshot()
	contextWindow := runtimeSnapshot.ContextWindow
	ctxUsage := contextUsage(&sessions.Runtime{Agent: runtimeSnapshot}, history)
	ctxUsage.WindowTokens = contextWindow
	visibleHistory := history
	if presentation {
		visibleHistory = presentationMessages(history)
	}
	// Keep the in-flight assistant output in snapshots so clients that switch
	// away and reattach during streaming can restore the complete visible prefix.
	if e.active != nil && e.active.streamText.Len() > 0 {
		visibleHistory = append(append([]agent.Message(nil), visibleHistory...), agent.Message{Role: "assistant", Content: e.active.streamText.String()})
	}
	var goalSnapshot *GoalView
	if e.goal != nil {
		view := goalView(e.goal.state, time.Now().UTC())
		view = redactGoalView(view, rd)
		goalSnapshot = &view
	}
	snapshot := Snapshot{Session: sessionMeta, Messages: redactMessages(visibleHistory, rd), Sequence: e.sequence, Queue: queueState, SideQuestions: sideHistory, Goal: goalSnapshot, ContextUsage: ctxUsage, ExecutionState: ExecutionIdle}
	if e.active != nil {
		snapshot.ActiveTurnID = e.active.id
		snapshot.ExecutionState = ExecutionRunning
		snapshot.ActiveStreamText = redactText(e.active.streamText.String(), rd)
		if e.active.cancelling {
			snapshot.ExecutionState = ExecutionCancelling
		}
	}
	snapshot.Configuration, _ = snapshotConfigLocked(e)
	snapshot.Queue = e.queueStateLocked()
	for i := range snapshot.Queue.Messages {
		snapshot.Queue.Messages[i].Text = redactText(snapshot.Queue.Messages[i].Text, rd)
	}
	if tool, ok := e.session.Agent.Registry.Get("todo"); ok {
		if todo, ok := tool.(*tools.TodoTool); ok {
			state := todo.Snapshot()
			snapshot.Todo = &state
		}
	}
	if manager, ok := e.session.Agent.MCP.(*mcp.Manager); ok {
		snapshot.MCP = redactMCPStatus(manager.List(), e.redact)
	}
	if manager, ok := e.session.Subagents.(*subagents.Manager); ok && manager != nil {
		for _, info := range g.persistedSubagents(e) {
			found := false
			for _, w := range manager.Workers() {
				if w.ID == info.ID {
					found = true
					break
				}
			}
			if !found {
				snapshot.Subagents = append(snapshot.Subagents, SubagentView{ID: info.ID, SessionID: info.SessionID, Profile: info.Profile, Task: info.Task, Status: info.Status, History: info.History, Reasoning: info.Reasoning, Result: info.Result, Usage: info.Usage})
			}
		}
	}
	if m := e.session.Subagents; m != nil {
		if manager, ok := m.(*subagents.Manager); ok && manager != nil {
			for _, w := range manager.Workers() {
				status, hist, result := w.Snapshot()
				snapshot.Subagents = append(snapshot.Subagents, SubagentView{ID: w.ID, SessionID: id, Profile: w.Profile, Task: w.Task, Status: SubagentStatus(status), History: hist, Result: result.Text})
			}
		}
	}
	if manager, ok := e.session.Subagents.(*subagents.Manager); !ok || manager == nil {
		for _, info := range g.persistedSubagents(e) {
			snapshot.Subagents = append(snapshot.Subagents, SubagentView{ID: info.ID, SessionID: info.SessionID, Profile: info.Profile, Task: info.Task, Status: info.Status, History: info.History, Reasoning: info.Reasoning, Result: info.Result, Usage: info.Usage})
		}
	}
	for _, p := range e.pending {
		snapshot.Interactions = append(snapshot.Interactions, redactInteraction(p.public, rd))
	}
	if snapshot.Configuration != nil {
		snapshot.Configuration = redactConfig(snapshot.Configuration, rd)
	}
	for i := range snapshot.Subagents {
		snapshot.Subagents[i] = redactSubagentView(snapshot.Subagents[i], rd)
	}
	events := e.replay.all()
	recovery := false
	var replay []Event
	if after > 0 {
		if e.replay.missed(after, e.sequence) {
			recovery = true
		} else {
			for _, event := range events {
				if event.Sequence > after {
					if presentation {
						event = presentationEvent(event)
					}
					replay = append(replay, redactGatewayEvent(event, rd))
				}
			}
		}
	}
	if after == 0 || recovery {
		replay = nil
	}
	e.nextSubscriber++
	sub := &subscriber{presentation: presentation, id: e.nextSubscriber, ch: make(chan Event, g.subscriberBuffer), done: make(chan struct{})}
	e.subscribers[sub.id] = sub
	subscription := &Subscription{Snapshot: snapshot, Replay: replay, Events: sub.ch, RecoveryRequired: recovery, done: sub.done}
	subscription.cancel = func() { g.unsubscribe(e, sub.id) }
	return subscription, nil
}
func (g *Gateway) unsubscribe(e *entry, id uint64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if sub := e.subscribers[id]; sub != nil && !sub.closed {
		sub.closed = true
		delete(e.subscribers, id)
		close(sub.ch)
		close(sub.done)
	}
}
func withoutImages(messages []agent.Message) []agent.Message {
	out := append([]agent.Message(nil), messages...)
	for i := range out {
		out[i].Images = nil
	}
	return out
}

func (e *entry) publish(turnID string, event agent.Event, capacity int) {
	pub := redactEvent(event, e.redact)
	e.mu.Lock()
	defer e.mu.Unlock()
	if event.Type == agent.EventContextSnapshot {
		// Keep context and the stream prefix in the same snapshot generation.
		// The prefix is per provider round because prior rounds are already in
		// the context snapshot. Screenshot bytes are turn-local to the runtime's
		// provider loop and must not be retained by gateway history.
		e.session.UpdateAgentHistory(withoutImages(event.Messages))
	}
	if e.active != nil && e.active.id == turnID {
		switch event.Type {
		case agent.EventCompleted, agent.EventCancelled, agent.EventFailed:
			// Clients treat terminal events as completion and may submit
			// configuration updates immediately. Keep those updates waiting
			// through the gateway's final state transition below.
			e.active.finishing = true
		case agent.EventTextDelta:
			e.active.streamText.WriteString(event.Text)
		case agent.EventResponseReset, agent.EventContextSnapshot:
			e.active.streamText.Reset()
		}
	}
	if event.Type == agent.EventContextSnapshot {
		e.state = append(e.state[:0], event.Messages...)
		// Publish usage with every round snapshot so clients do not show a stale
		// context indicator until the turn completes.
		usage := contextUsage(e.session, event.Messages)
		pub.ContextUsage = &usage
	}
	e.sequence++
	wrapped := Event{SessionID: e.session.Session.ID, TurnID: turnID, Sequence: e.sequence, Event: pub}
	e.replay.add(wrapped, capacity)
	for _, sub := range e.subscribers {
		if sub.closed {
			continue
		}
		outgoing := wrapped
		if sub.presentation {
			outgoing = presentationEvent(wrapped)
		}
		select {
		case sub.ch <- outgoing:
		default: // Subscriber fell behind: disconnect it; recover by snapshot/replay.
			sub.closed = true
			delete(e.subscribers, sub.id)
			close(sub.ch)
			close(sub.done)
		}
	}
}

// Usage returns persisted usage events scoped to one session.
func (g *Gateway) Usage(id string) ([]usage.Event, error) {
	g.mu.Lock()
	_, ok := g.sessions[id]
	closed := g.closed
	g.mu.Unlock()
	if closed {
		return nil, ErrClosed
	}
	if !ok {
		return nil, ErrNotFound
	}
	events, err := g.usageStore.Load()
	if err != nil {
		return nil, err
	}
	out := make([]usage.Event, 0)
	for _, e := range events {
		if e.SessionID == id {
			out = append(out, e)
		}
	}
	return out, nil
}

func contextUsage(runtime *sessions.Runtime, messages []agent.Message) ContextUsage {
	if runtime == nil {
		return ContextUsage{}
	}
	out := ContextUsage{WindowTokens: runtime.Agent.ContextWindow}
	if runtime.Agent.Tokens != nil {
		out.UsedTokens = runtime.Agent.Tokens.CountRequest(runtime.Agent.SystemPrompt, messages, func() []agent.ToolSpec {
			if runtime.Agent.Registry != nil {
				return runtime.Agent.Registry.Specs()
			}
			return nil
		}())
	}
	return out
}

// MCPStatus reports the live per-session MCP integration state.
func (g *Gateway) MCPStatus(id string) ([]mcp.Status, error) {
	e, err := g.lockSession(id)
	if err != nil {
		return nil, err
	}
	defer e.mu.Unlock()
	manager, ok := e.session.Agent.MCP.(*mcp.Manager)
	if !ok {
		return []mcp.Status{}, nil
	}
	return redactMCPStatus(manager.List(), e.redact), nil
}

// SetMCPEnabled changes only this session runtime's live integration state.
func (g *Gateway) SetMCPEnabled(id, name string, enabled bool) error {
	e, err := g.lockSession(id)
	if err != nil {
		return err
	}
	defer e.mu.Unlock()
	if e.active != nil || e.compacting || e.sideQuestions > 0 {
		return ErrBusy
	}
	manager, ok := e.session.Agent.MCP.(*mcp.Manager)
	if !ok {
		return fmt.Errorf("MCP manager is unavailable")
	}
	if err := manager.SetEnabled(name, enabled); err != nil {
		return err
	}
	e.sequence++
	ev := Event{SessionID: id, Sequence: e.sequence, Event: agent.Event{Type: "mcp.changed", Data: mustJSON(redactMCPStatus(manager.List(), e.redact))}}
	e.replay.add(ev, g.replayLimit)
	for _, sub := range e.subscribers {
		select {
		case sub.ch <- ev:
		default:
			close(sub.done)
			close(sub.ch)
			delete(e.subscribers, sub.id)
		}
	}
	return nil
}

func redactMCPStatus(status []mcp.Status, r redactor) []mcp.Status {
	out := append([]mcp.Status(nil), status...)
	for i := range out {
		out[i].Description = redactText(out[i].Description, r)
		out[i].LastError = redactText(out[i].LastError, r)
	}
	return out
}
