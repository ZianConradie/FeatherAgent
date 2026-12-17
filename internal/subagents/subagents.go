// Package subagents owns asynchronous, disposable worker runtimes. It keeps
// orchestration independent of the TUI: the same manager serves headless runs,
// tests and nested clients.
package subagents

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/interaction"
	"github.com/featheragent/featheragent/internal/permissions"
	"github.com/featheragent/featheragent/internal/tools"
	"github.com/featheragent/featheragent/internal/usage"
)

// Profile is the user-configured model and description exposed to the parent.
type Profile struct {
	Name            string
	Description     string
	Model           string
	Effort          string
	ContextWindow   int
	MaxOutputTokens int
}

// EventType is a manager lifecycle event. Agent events are delivered through
// Worker.Subscribe and are intentionally separate from lifecycle changes.
type EventType string

const (
	EventSpawned   EventType = "subagent.spawned"
	EventMessage   EventType = "subagent.message"
	EventCompleted EventType = "subagent.completed"
	EventFailed    EventType = "subagent.failed"
	EventCancelled EventType = "subagent.cancelled"
)

type Event struct {
	Type    EventType
	AgentID string
	Profile string
	Task    string
	Text    string
	Err     error
}

type Message struct {
	From    string
	To      string
	Content string
	At      time.Time
}

// PersistedEvent is the small, serializable shape handed to session storage.
type PersistedEvent struct {
	AgentID string
	Type    string
	Content string
	Output  string
	Data    json.RawMessage
	Profile string
	Task    string
	Status  Status
}

type WorkerDeps struct {
	Runtime        agent.Runtime
	Permissions    *permissions.Manager
	Clarifications *interaction.Broker
	Process        *tools.ProcessManager
	Todo           *tools.TodoTool
}

type Factory func(Profile, string) (WorkerDeps, error)

type Options struct {
	Profiles      map[string]Profile
	MaxConcurrent int
	Factory       Factory
	Tracker       *usage.Tracker
	SessionID     string
	ParentProcess *tools.ProcessManager
	Budget        agent.BudgetGate
	Persist       func(PersistedEvent) error
	ParentPrompt  string
}

type Manager struct {
	profiles      map[string]Profile
	maxConcurrent int
	factory       Factory
	tracker       *usage.Tracker
	sessionID     string
	parentProcess *tools.ProcessManager
	budget        agent.BudgetGate
	persist       func(PersistedEvent) error
	parentPrompt  string
	workerHandler func(*Worker)

	ctx               context.Context
	cancel            context.CancelFunc
	done              chan struct{}
	mu                sync.Mutex
	active            int
	workers           map[string]*Worker
	order             []string
	events            chan Event
	closed            bool
	admissionReserved bool
	nextID            atomic.Uint64
	inboxMu           sync.Mutex
	inbox             []agent.Message
	wake              chan struct{}
}

func NewManager(options Options) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	profiles := make(map[string]Profile, len(options.Profiles))
	for name, profile := range options.Profiles {
		profile.Name = name
		profiles[name] = profile
	}
	limit := options.MaxConcurrent
	if limit <= 0 {
		limit = 2
	}
	return &Manager{
		profiles: profiles, maxConcurrent: limit, factory: options.Factory, tracker: options.Tracker,
		sessionID: options.SessionID, parentProcess: options.ParentProcess, budget: options.Budget,
		persist: options.Persist, parentPrompt: options.ParentPrompt, ctx: ctx, cancel: cancel, done: make(chan struct{}), workers: map[string]*Worker{},
		events: make(chan Event, 128), wake: make(chan struct{}, 1),
	}
}

func (m *Manager) Context() context.Context { return m.ctx }
func (m *Manager) SessionID() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessionID
}
func (m *Manager) SetSessionID(sessionID string) {
	m.mu.Lock()
	m.sessionID = sessionID
	m.mu.Unlock()
}

// MessagesReady signals that parent messages are available. It is level-triggered:
// callers drain the mailbox after receiving it and may safely coalesce wakes.
func (m *Manager) MessagesReady() <-chan struct{} { return m.wake }

func (m *Manager) NotifyParentMessages() {
	if m != nil && m.HasMessages() {
		select {
		case m.wake <- struct{}{}:
		default:
		}
	}
}
func (m *Manager) SetPersist(persist func(PersistedEvent) error) {
	m.mu.Lock()
	m.persist = persist
	m.mu.Unlock()
}
func (m *Manager) AddPersist(persist func(PersistedEvent) error) {
	if persist == nil {
		return
	}
	m.mu.Lock()
	previous := m.persist
	m.persist = func(ev PersistedEvent) error {
		if previous != nil {
			_ = previous(ev)
		}
		return persist(ev)
	}
	m.mu.Unlock()
}

func (m *Manager) SetParentPrompt(prompt string) {
	m.mu.Lock()
	m.parentPrompt = prompt
	m.mu.Unlock()
}

func (m *Manager) persistEvent(event PersistedEvent) {
	m.mu.Lock()
	persist := m.persist
	m.mu.Unlock()
	if persist != nil {
		_ = persist(event)
	}
}
func (m *Manager) Profiles() []Profile {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Profile, 0, len(m.profiles))
	for _, profile := range m.profiles {
		out = append(out, profile)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (m *Manager) Profile(name string) (Profile, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	profile, ok := m.profiles[name]
	return profile, ok
}

// Index is the deterministic prompt fragment describing available workers.
func (m *Manager) Index() string {
	profiles := m.Profiles()
	if len(profiles) == 0 {
		return ""
	}
	var out strings.Builder
	out.WriteString("Available subagent profiles (choose by description; do not delegate recursively):\n")
	for _, profile := range profiles {
		fmt.Fprintf(&out, "- %s: %s\n", profile.Name, profile.Description)
	}
	return strings.TrimRight(out.String(), "\n")
}

func (m *Manager) Events() <-chan Event { return m.events }

// Done closes when the manager has begun shutdown.
func (m *Manager) Done() <-chan struct{} {
	if m == nil {
		return nil
	}
	return m.done
}

func (m *Manager) Worker(id string) (*Worker, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	worker, ok := m.workers[id]
	return worker, ok
}

func (m *Manager) SetWorkerHandler(handler func(*Worker)) {
	m.mu.Lock()
	m.workerHandler = handler
	workers := make([]*Worker, 0, len(m.order))
	for _, id := range m.order {
		if w := m.workers[id]; w != nil {
			workers = append(workers, w)
		}
	}
	m.mu.Unlock()
	if handler != nil {
		for _, w := range workers {
			handler(w)
		}
	}
}

func (m *Manager) Workers() []*Worker {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*Worker, 0, len(m.order))
	for _, id := range m.order {
		if worker := m.workers[id]; worker != nil {
			out = append(out, worker)
		}
	}
	return out
}

// ActiveAssignments returns concise stable identifiers and task summaries for
// coordination. It does not expose worker history or mutate assignments.
func (m *Manager) ActiveAssignments() []string {
	workers := m.Workers()
	out := make([]string, 0, len(workers))
	for _, worker := range workers {
		if worker.Status() != StatusRunning {
			continue
		}
		task := strings.Join(strings.Fields(worker.Task), " ")
		if len(task) > 240 {
			task = task[:240] + "…"
		}
		out = append(out, fmt.Sprintf("- %s (%s): %s", worker.ID, worker.Profile, task))
	}
	return out
}

func (m *Manager) Active() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.active
}

// ReserveAdmission atomically reserves an idle manager against new Delegate calls.
// It fails if workers are running or still being constructed. The returned release
// function is idempotent and affects only the reservation, never existing workers.
func (m *Manager) ReserveAdmission() (release func(), ok bool) {
	if m == nil {
		return nil, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.admissionReserved || m.active != 0 {
		return nil, false
	}
	m.admissionReserved = true
	var once sync.Once
	return func() { once.Do(func() { m.mu.Lock(); m.admissionReserved = false; m.mu.Unlock() }) }, true
}

// ClearFinished removes workers that have already completed, failed or been
// cancelled. Session switching calls it so finished clients from the previous
// session cannot be reattached to the new session's panes. Running workers are
// left untouched.
func (m *Manager) ClearFinished() []string {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := m.order[:0]
	var removed []string
	for _, id := range m.order {
		worker := m.workers[id]
		if worker == nil {
			continue
		}
		if !worker.Done() {
			kept = append(kept, id)
			continue
		}
		delete(m.workers, id)
		removed = append(removed, id)
	}
	m.order = kept
	return removed
}

func (m *Manager) Delegate(profileName, task, suppliedContext string) (*Worker, error) {
	if m == nil || m.factory == nil {
		return nil, errors.New("subagent execution is not configured")
	}
	task = strings.TrimSpace(task)
	if task == "" {
		return nil, errors.New("task is required")
	}
	if strings.TrimSpace(suppliedContext) == "" {
		suppliedContext = ""
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, errors.New("subagent manager is closed")
	}
	if m.admissionReserved {
		m.mu.Unlock()
		return nil, errors.New("subagent admission is reserved")
	}
	profile, ok := m.profiles[strings.TrimSpace(profileName)]
	if !ok {
		m.mu.Unlock()
		return nil, fmt.Errorf("unknown subagent profile %q", profileName)
	}
	if m.active >= m.maxConcurrent {
		m.mu.Unlock()
		return nil, fmt.Errorf("subagent concurrency limit reached (%d active)", m.maxConcurrent)
	}
	if len(m.workers) >= 1000 {
		m.mu.Unlock()
		return nil, errors.New("subagent retention limit reached")
	}
	m.active++
	id := m.newID()
	m.mu.Unlock()

	deps, err := m.factory(profile, id)
	if err != nil {
		m.mu.Lock()
		m.active--
		m.mu.Unlock()
		return nil, err
	}
	ctx, cancel := context.WithCancel(m.ctx)
	worker := &Worker{
		ID: id, Profile: profile.Name, Task: task, Context: suppliedContext, Runtime: deps.Runtime,
		Permissions: deps.Permissions, Clarifications: deps.Clarifications, Process: deps.Process, Todo: deps.Todo,
		manager: m, ctx: ctx, cancel: cancel, done: make(chan struct{}), subscribers: map[chan agent.Event]struct{}{},
		status: StatusRunning, steering: make(chan string, 16),
	}
	if deps.Runtime.Registry != nil {
		if _, recursive := deps.Runtime.Registry.Get("delegate"); recursive {
			cancel()
			if deps.Runtime.Close != nil {
				_ = deps.Runtime.Close()
			}
			if deps.Process != nil {
				_ = deps.Process.Close()
			}
			m.mu.Lock()
			m.active--
			m.mu.Unlock()
			return nil, errors.New("subagent runtime must not expose recursive delegate")
		}
	}
	if deps.Process != nil && m.parentProcess != nil {
		if err := deps.Process.SetParent(m.parentProcess); err != nil {
			cancel()
			if deps.Runtime.Close != nil {
				_ = deps.Runtime.Close()
			}
			if deps.Process != nil {
				_ = deps.Process.Close()
			}
			m.mu.Lock()
			m.active--
			m.mu.Unlock()
			return nil, err
		}
	}
	if deps.Permissions != nil {
		worker.Runtime.Authorizer = deps.Permissions
	}
	worker.Runtime.Mailbox = worker
	if m.budget != nil {
		worker.Runtime.Budget = sharedBudget{base: m.budget}
	}
	m.mu.Lock()
	parentPrompt := m.parentPrompt
	m.mu.Unlock()
	worker.Runtime.SystemPrompt = subagentPrompt(parentPrompt, worker.Profile, task)

	m.mu.Lock()
	if m.closed {
		m.active--
		m.mu.Unlock()
		cancel()
		worker.closeRuntime()
		worker.closeProcess()
		return nil, errors.New("subagent manager is closed")
	}
	m.workers[id] = worker
	handler := m.workerHandler
	m.order = append(m.order, id)
	m.mu.Unlock()
	if handler != nil {
		handler(worker)
	}
	m.emit(Event{Type: EventSpawned, AgentID: id, Profile: worker.Profile, Task: task})
	worker.persist(PersistedEvent{AgentID: id, Type: "subagent_spawned", Content: fmt.Sprintf("profile: %s\ntask: %s", worker.Profile, task), Data: mustJSON(map[string]any{"profile": worker.Profile, "task": task, "status": StatusRunning}), Profile: worker.Profile, Task: task, Status: StatusRunning})
	go worker.run()
	return worker, nil
}

func subagentPrompt(base, profile, task string) string {
	if strings.TrimSpace(base) == "" {
		base = "You are a disposable FeatherAgent subagent."
	}
	return strings.TrimRight(base, "\n") + "\n\nYou are subagent " + profile + " working on an independent task. " +
		"You cannot delegate to other agents and cannot message siblings. " +
		"Return a concise completion report. Your task:\n" + task
}

func (m *Manager) Send(from, to, content string) error {
	content = strings.TrimSpace(content)
	if content == "" {
		return errors.New("message content is required")
	}
	to = strings.TrimSpace(to)
	if to == "" {
		return errors.New("recipient is required")
	}
	if to == "parent" {
		if from == "" || from == "parent" {
			return errors.New("subagent sender is required")
		}
		worker, ok := m.Worker(from)
		if !ok {
			return fmt.Errorf("unknown subagent %q", from)
		}
		if worker.Done() {
			return fmt.Errorf("subagent %q is already complete", from)
		}
		m.enqueueParent(fmt.Sprintf("Message from subagent %s (%s):\n%s", from, worker.Profile, content))
		worker.persist(PersistedEvent{AgentID: from, Type: "subagent_message", Content: "to parent: " + content})
		m.emit(Event{Type: EventMessage, AgentID: from, Profile: worker.Profile, Text: content})
		return nil
	}
	worker, ok := m.Worker(to)
	if !ok {
		return fmt.Errorf("unknown subagent %q", to)
	}
	if from != "parent" {
		return errors.New("subagents may only message their parent")
	}
	if worker.Done() {
		return fmt.Errorf("subagent %q is already complete", to)
	}
	worker.enqueue(fmt.Sprintf("Message from parent:\n%s", content))
	worker.persist(PersistedEvent{AgentID: to, Type: "subagent_message", Content: "from parent: " + content})
	m.emit(Event{Type: EventMessage, AgentID: to, Profile: worker.Profile, Text: content})
	return nil
}

// QueueParentMessage appends a parent-directed message (used by integration clients).
func (m *Manager) QueueParentMessage(content string) { m.enqueueParent(content) }

func (m *Manager) enqueueParent(content string) {
	m.inboxMu.Lock()
	m.inbox = append(m.inbox, agent.Message{Role: "user", Content: content})
	m.inboxMu.Unlock()
	m.NotifyParentMessages()
}

// DiscardMessages clears undelivered reports when a manager is rebound to a
// different session, preventing cross-session delivery.
func (m *Manager) DiscardMessages() {
	if m == nil {
		return
	}
	m.inboxMu.Lock()
	m.inbox = nil
	m.inboxMu.Unlock()
	select {
	case <-m.wake:
	default:
	}
}

// HasMessages reports whether parent messages are pending without consuming them.
func (m *Manager) HasMessages() bool {
	if m == nil {
		return false
	}
	m.inboxMu.Lock()
	defer m.inboxMu.Unlock()
	return len(m.inbox) > 0
}

// DrainMessages implements agent.Mailbox for the parent runtime.
func (m *Manager) DrainMessages() []agent.Message {
	if m == nil {
		return nil
	}
	m.inboxMu.Lock()
	defer m.inboxMu.Unlock()
	out := m.inbox
	m.inbox = nil
	return out
}

func (m *Manager) emit(event Event) {
	if m == nil {
		return
	}
	select {
	case m.events <- event:
	default:
	}
}

func (m *Manager) newID() string {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err == nil {
		return "s-" + hex.EncodeToString(raw[:])
	}
	return fmt.Sprintf("s-%d-%d", time.Now().UnixNano(), m.nextID.Add(1))
}

func (m *Manager) finish(worker *Worker) {
	m.mu.Lock()
	if m.active > 0 {
		m.active--
	}
	m.mu.Unlock()
}

func (m *Manager) Cancel(id string) error {
	worker, ok := m.Worker(id)
	if !ok {
		return fmt.Errorf("unknown subagent %q", id)
	}
	worker.Cancel()
	return nil
}

func (m *Manager) CancelAll() {
	for _, worker := range m.Workers() {
		worker.Cancel()
	}
}

// Close cancels workers, waits briefly for cleanup and releases their process
// trees. The parent process manager is deliberately not closed here.
func (m *Manager) Close() error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	close(m.done)
	m.mu.Unlock()
	m.cancel()
	workers := m.Workers()
	var errs []error
	for _, worker := range workers {
		select {
		case <-worker.done:
		case <-time.After(3 * time.Second):
			worker.Cancel()
			errs = append(errs, fmt.Errorf("subagent %s did not stop during cleanup", worker.ID))
		}
	}
	return errors.Join(errs...)
}

type Status string

const (
	StatusRunning   Status = "running"
	StatusCompleted Status = "completed"
	StatusFailed    Status = "failed"
	StatusCancelled Status = "cancelled"
)

type Worker struct {
	ID             string
	Profile        string
	Task           string
	Context        string
	Runtime        agent.Runtime
	Permissions    *permissions.Manager
	Clarifications *interaction.Broker
	Process        *tools.ProcessManager
	Todo           *tools.TodoTool

	manager *Manager
	ctx     context.Context
	turnID  string
	cancel  context.CancelFunc
	done    chan struct{}
	once    sync.Once

	mu          sync.Mutex
	status      Status
	history     []agent.Event
	subscribers map[chan agent.Event]struct{}
	pending     []string
	steering    chan string
	result      agent.Result
}

func (w *Worker) Done() bool {
	if w == nil {
		return true
	}
	select {
	case <-w.done:
		return true
	default:
		return false
	}
}

func (w *Worker) DoneChan() <-chan struct{} { return w.done }

func (w *Worker) Status() Status {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.status
}

func (w *Worker) Result() agent.Result {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.result
}

// Snapshot returns an immutable copy of the worker's public inspection state.
func (w *Worker) Snapshot() (Status, []agent.Event, agent.Result) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.status, append([]agent.Event(nil), w.history...), w.result
}
func (w *Worker) Assignment() (string, string) { return w.Profile, w.Task }
func (w *Worker) Manager() *Manager            { return w.manager }
func (w *Worker) Cancel() {
	if w == nil {
		return
	}
	w.cancel()
}

// Steer queues guidance for the worker's next model round.
func (w *Worker) Steer(guidance string) bool {
	if w == nil || strings.TrimSpace(guidance) == "" || w.Done() {
		return false
	}
	select {
	case w.steering <- guidance:
		return true
	default:
		return false
	}
}

// Subscribe returns a replay of events already emitted plus a live stream. The
// caller must call Unsubscribe when the nested client is removed. A finished
// worker returns a closed stream after the replay.
func (w *Worker) Subscribe() ([]agent.Event, <-chan agent.Event) {
	w.mu.Lock()
	defer w.mu.Unlock()
	history := append([]agent.Event(nil), w.history...)
	channel := make(chan agent.Event, 256)
	if w.status != StatusRunning {
		close(channel)
		return history, channel
	}
	w.subscribers[channel] = struct{}{}
	return history, channel
}

func (w *Worker) Unsubscribe(channel <-chan agent.Event) {
	if w == nil || channel == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for candidate := range w.subscribers {
		if candidate == channel {
			delete(w.subscribers, candidate)
			close(candidate)
			return
		}
	}
}

func (w *Worker) enqueue(content string) {
	w.mu.Lock()
	w.pending = append(w.pending, content)
	w.mu.Unlock()
}

func (w *Worker) DrainMessages() []agent.Message {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	pending := w.pending
	w.pending = nil
	w.mu.Unlock()
	out := make([]agent.Message, 0, len(pending))
	for _, content := range pending {
		out = append(out, agent.Message{Role: "user", Content: content})
	}
	return out
}

func (w *Worker) run() {
	defer close(w.done)
	defer w.manager.finish(w)
	defer w.closeRuntime()
	prompt := w.Task
	if w.Context != "" {
		prompt += "\n\nSupplied context:\n" + w.Context
	}
	events, results := w.Runtime.RunWithSteering(w.ctx, prompt, w.steering)
	for event := range events {
		w.publish(event)
		w.persistEvent(event)
	}
	result := <-results
	w.mu.Lock()
	w.result = result
	status := StatusCompleted
	if result.Err != nil {
		status = StatusFailed
		if errors.Is(result.Err, context.Canceled) || errors.Is(result.Err, context.DeadlineExceeded) {
			status = StatusCancelled
		}
	}
	w.status = status
	w.mu.Unlock()
	w.closeProcess()
	eventType := EventCompleted
	if status == StatusFailed {
		eventType = EventFailed
	} else if status == StatusCancelled {
		eventType = EventCancelled
	}
	if status == StatusCompleted {
		report := strings.TrimSpace(result.Text)
		if len(report) > 8000 {
			report = report[:8000] + "\n[completion report truncated]"
		}
		if report == "" {
			report = "(no final text)"
		}
		w.manager.enqueueParent(fmt.Sprintf("Subagent %s (%s) completed:\n%s", w.ID, w.Profile, report))
		w.persist(PersistedEvent{AgentID: w.ID, Type: "subagent_completed", Content: report, Data: mustJSON(map[string]any{"profile": w.Profile, "task": w.Task, "status": StatusCompleted}), Profile: w.Profile, Task: w.Task, Status: StatusCompleted})
	}
	if status == StatusFailed || status == StatusCancelled {
		w.manager.enqueueParent(fmt.Sprintf("Subagent %s (%s) %s: %v", w.ID, w.Profile, status, result.Err))
		w.persist(PersistedEvent{AgentID: w.ID, Type: "subagent_" + string(status), Content: errorString(result.Err), Data: mustJSON(map[string]any{"profile": w.Profile, "task": w.Task, "status": status, "result": result.Text}), Profile: w.Profile, Task: w.Task, Status: status})
	}
	w.manager.emit(Event{Type: eventType, AgentID: w.ID, Profile: w.Profile, Text: result.Text, Err: result.Err})
	w.mu.Lock()
	for subscriber := range w.subscribers {
		close(subscriber)
	}
	w.subscribers = map[chan agent.Event]struct{}{}
	w.mu.Unlock()
}

func (w *Worker) publish(event agent.Event) {
	w.mu.Lock()
	w.history = append(w.history, event)
	if len(w.history) > 2048 {
		copy(w.history, w.history[len(w.history)-1024:])
		w.history = w.history[:1024]
	}
	for subscriber := range w.subscribers {
		select {
		case subscriber <- event:
		default:
		}
	}
	w.mu.Unlock()
}

func (w *Worker) persistEvent(event agent.Event) {
	content, output := event.Text, event.Output
	if event.Err != nil {
		output = "error: " + event.Err.Error()
	}
	if content == "" && output == "" && event.ToolName == "" {
		return
	}
	payload, _ := json.Marshal(event)
	w.persist(PersistedEvent{AgentID: w.ID, Type: "subagent_event", Content: content, Output: output, Data: payload, Profile: w.Profile, Task: w.Task, Status: w.Status()})
}

func (w *Worker) persist(event PersistedEvent) {
	if w.manager != nil {
		w.manager.persistEvent(event)
	}
}

func (w *Worker) closeProcess() {
	if w.Process != nil {
		_ = w.Process.Close()
	}
}

func (w *Worker) closeRuntime() {
	if w.Runtime.Close != nil {
		_ = w.Runtime.Close()
	}
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

type sharedBudget struct{ base agent.BudgetGate }

func (b sharedBudget) BeginTurn() {}
func (b sharedBudget) Check(ctx context.Context) error {
	if b.base == nil {
		return nil
	}
	return b.base.Check(ctx)
}

func mustJSON(value any) json.RawMessage {
	data, _ := json.Marshal(value)
	return data
}
