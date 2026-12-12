package gateway

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/interaction"
	"github.com/featheragent/featheragent/internal/permissions"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/subagents"
	"github.com/featheragent/featheragent/internal/usage"
)

func testGateway(t *testing.T) (*Gateway, string) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "project")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "config"))
	g, err := New(Options{Store: sessions.NewStore(filepath.Join(root, "sessions")), UsageStore: usage.NewStore(filepath.Join(root, "usage.jsonl"))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = g.Shutdown() })
	return g, dir
}
func await(t *testing.T, h Handle) agent.Result {
	t.Helper()
	for range h.Events {
	}
	select {
	case r := <-h.Result:
		return r
	case <-time.After(3 * time.Second):
		t.Fatal("turn timed out")
		return agent.Result{}
	}
}
func TestConcurrentSessionsAndSameProjectIsolation(t *testing.T) {
	g, dir := testGateway(t)
	a, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if a.Session.ID == b.Session.ID {
		t.Fatal("session ids not independent")
	}
	ha, err := g.Start(context.Background(), a.Session.ID, "alpha", nil)
	if err != nil {
		t.Fatal(err)
	}
	hb, err := g.Start(context.Background(), b.Session.ID, "beta", nil)
	if err != nil {
		t.Fatal(err)
	}
	if await(t, ha).Err != nil || await(t, hb).Err != nil {
		t.Fatal("independent mock turns failed")
	}
	sa, _ := g.store.Load(a.Session.ID)
	sb, _ := g.store.Load(b.Session.ID)
	if len(sa.Messages) == 0 || len(sb.Messages) == 0 || sa.Messages[0].Content == sb.Messages[0].Content {
		t.Fatal("session histories were not isolated")
	}
}
func TestCompetingTurnRejected(t *testing.T) {
	g, dir := testGateway(t)
	sess, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	hold := make(chan string)
	first, err := g.Start(context.Background(), sess.Session.ID, "first", hold)
	if err != nil {
		t.Fatal(err)
	}
	_, err = g.Start(context.Background(), sess.Session.ID, "second", nil)
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("second turn error = %v", err)
	}
	if err := g.Cancel(sess.Session.ID); err != nil {
		t.Fatal(err)
	}
	_ = await(t, first)
}
func TestCancelOneSessionDoesNotCancelAnother(t *testing.T) {
	g, dir := testGateway(t)
	a, _ := g.Create(context.Background(), dir)
	b, _ := g.Create(context.Background(), dir)
	block := make(chan string)
	ha, err := g.Start(context.Background(), a.Session.ID, "blocked", block)
	if err != nil {
		t.Fatal(err)
	}
	hb, err := g.Start(context.Background(), b.Session.ID, "unrelated", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Cancel(a.Session.ID); err != nil {
		t.Fatal(err)
	}
	ra := await(t, ha)
	rb := await(t, hb)
	if ra.Err == nil {
		t.Fatal("cancelled session completed successfully")
	}
	if rb.Err != nil {
		t.Fatalf("other session was cancelled: %v", rb.Err)
	}
}
func TestPersistenceAppendConcurrentRecords(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "project")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	store := sessions.NewStore(filepath.Join(root, "sessions"))
	meta, err := store.Create(dir)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := store.Append(meta.ID, sessions.Record{Type: "parallel", Content: "record"}); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	session, err := store.Load(meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(session.Records) != 24 {
		t.Fatalf("records=%d want 24", len(session.Records))
	}
}
func TestShutdownCancelsAndIsIdempotent(t *testing.T) {
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	block := make(chan string)
	h, err := g.Start(context.Background(), s.Session.ID, "hold", block)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if r := await(t, h); r.Err == nil {
		t.Fatal("shutdown did not cancel active turn")
	}
	if err := g.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Create(context.Background(), dir); !errors.Is(err, ErrClosed) {
		t.Fatalf("create after shutdown: %v", err)
	}
}
func TestConstructionRejectsCancellationBeforeSideEffects(t *testing.T) {
	g, dir := testGateway(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := g.Create(ctx, dir); !errors.Is(err, context.Canceled) {
		t.Fatalf("error=%v", err)
	}
}

func TestSessionWorkingDirectoriesDoNotChangeProcessCWD(t *testing.T) {
	g, dir := testGateway(t)
	before, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Create(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	after, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if before != after {
		t.Fatalf("working directory changed: %q -> %q", before, after)
	}
}

func TestTurnCompletesWithoutConnectedClient(t *testing.T) {
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	h, err := g.Start(context.Background(), s.Session.ID, "no consumer", nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-h.Result:
		if r.Err != nil {
			t.Fatal(r.Err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("turn blocked without client event consumer")
	}
	snap, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer snap.Close()
	if snap.Snapshot.Sequence == 0 {
		t.Fatal("gateway did not own events")
	}
	if len(snap.Snapshot.Messages) == 0 {
		t.Fatal("authoritative state missing messages")
	}
}
func TestMultipleSubscribersReceiveSameOrderedEvents(t *testing.T) {
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	a, _ := g.Subscribe(s.Session.ID, 0)
	defer a.Close()
	b, _ := g.Subscribe(s.Session.ID, 0)
	defer b.Close()
	h, err := g.Start(context.Background(), s.Session.ID, "fanout", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = await(t, h)
	var aa, bb []Event
	for len(a.Events) > 0 {
		aa = append(aa, <-a.Events)
	}
	for len(b.Events) > 0 {
		bb = append(bb, <-b.Events)
	}
	if len(aa) == 0 || len(aa) != len(bb) {
		t.Fatalf("subscriber event counts %d and %d", len(aa), len(bb))
	}
	for i := range aa {
		if aa[i].Sequence != bb[i].Sequence || aa[i].Sequence != uint64(i+1) || aa[i].SessionID != s.Session.ID || aa[i].TurnID == "" {
			t.Fatalf("event mismatch at %d: %#v %#v", i, aa[i], bb[i])
		}
	}
}
func TestSlowSubscriberIsEvictedAndAgentContinues(t *testing.T) {
	g, dir := testGateway(t)
	g.subscriberBuffer = 1
	s, _ := g.Create(context.Background(), dir)
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	h, err := g.Start(context.Background(), s.Session.ID, "slow", nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-h.Result:
		if r.Err != nil {
			t.Fatal(r.Err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("slow subscriber blocked turn")
	}
	if _, ok := <-sub.Events; !ok {
		t.Fatal("expected buffered event before disconnect")
	}
	if _, ok := <-sub.Events; ok {
		t.Fatal("slow subscriber should have been disconnected")
	}
	sub.Close()
}
func TestReplaySnapshotAndGapRecovery(t *testing.T) {
	g, dir := testGateway(t)
	g.replayLimit = 12
	s, _ := g.Create(context.Background(), dir)
	h, err := g.Start(context.Background(), s.Session.ID, "first", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = await(t, h)
	first, err := g.Subscribe(s.Session.ID, 6)
	if err != nil {
		t.Fatal(err)
	}
	if first.RecoveryRequired || len(first.Replay) == 0 {
		t.Fatalf("expected available replay: %#v", first)
	}
	cursor := first.Snapshot.Sequence
	first.Close()
	h, err = g.Start(context.Background(), s.Session.ID, "second", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = await(t, h)
	sub, err := g.Subscribe(s.Session.ID, cursor)
	if err != nil {
		t.Fatal(err)
	}
	if len(sub.Replay) == 0 || sub.Replay[0].Sequence != cursor+1 {
		t.Fatalf("replay cursor mismatch: %#v", sub.Replay)
	}
	sub.Close()
	h, err = g.Start(context.Background(), s.Session.ID, "third", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = await(t, h)
	recovery, err := g.Subscribe(s.Session.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer recovery.Close()
	if !recovery.RecoveryRequired || recovery.Snapshot.Sequence == 0 || len(recovery.Replay) != 0 {
		t.Fatalf("expected snapshot recovery, got %#v", recovery)
	}
}
func TestSubscriptionCloseAndShutdownAreSafe(t *testing.T) {
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { sub.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("subscription close blocked")
	}
	sub2, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Shutdown(); err != nil {
		t.Fatal(err)
	}
	select {
	case _, ok := <-sub2.Events:
		if ok {
			t.Fatal("subscriber channel remained open after shutdown")
		}
	case <-time.After(time.Second):
		t.Fatal("shutdown did not clean subscription")
	}
	sub2.Close()
}

func TestInteractionConcurrentResponsesAreExactlyOnce(t *testing.T) {
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	manager := permissions.New(permissions.ModeManual)
	manager.SetPrompter(manager.Broker())
	e := g.sessions[s.Session.ID]
	turn := &turn{id: "concurrent", done: make(chan struct{})}
	e.mu.Lock()
	e.active = turn
	e.mu.Unlock()
	manager.Broker().SetPendingHandler(func(a *permissions.Approval) {
		g.registerInteraction(e, s.Session.ID, turn.id, "", InteractionApproval, a.Info.ToolName, a.Info.Reason, nil, a, nil)
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = manager.Authorize(context.Background(), agent.PermissionRequest{ToolName: "write_file"})
	}()
	deadline := time.After(time.Second)
	var pending []Interaction
	for len(pending) == 0 {
		pending, _ = g.PendingInteractions(s.Session.ID)
		select {
		case <-deadline:
			t.Fatal("interaction not registered")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	item := pending[0]
	var wg sync.WaitGroup
	answers := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); answers <- g.RespondApproval(s.Session.ID, turn.id, item.ID, true) }()
	}
	wg.Wait()
	close(answers)
	success := 0
	for err := range answers {
		if err == nil {
			success++
		}
	}
	if success != 1 {
		t.Fatalf("success responses=%d", success)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("broker response blocked")
	}
	close(turn.done)
	e.mu.Lock()
	e.active = nil
	e.mu.Unlock()
}

func TestInteractionReconnectAndScopeIsolation(t *testing.T) {
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	manager := permissions.New(permissions.ModeManual)
	manager.SetPrompter(manager.Broker())
	s.Agent.Authorizer = manager

	e := g.sessions[s.Session.ID]
	turn := &turn{id: "reconnect-turn", done: make(chan struct{})}
	e.mu.Lock()
	e.active = turn
	e.mu.Unlock()
	attachInteractionHandlers(g, e, turn)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = manager.Authorize(context.Background(), agent.PermissionRequest{ToolName: "terminal"})
	}()
	deadline := time.After(time.Second)
	var p []Interaction
	for len(p) == 0 {
		p, _ = g.PendingInteractions(s.Session.ID)
		select {
		case <-deadline:
			t.Fatal("pending request missing")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(sub.Snapshot.Interactions) == 0 {
		t.Fatalf("reconnect snapshot omitted pending interaction: snapshot=%+v pending=%+v", sub.Snapshot.Interactions, p)
	}
	sub.Close()
	other, _ := g.Create(context.Background(), dir)
	if err := g.RespondApproval(other.Session.ID, turn.id, p[0].ID, true); !errors.Is(err, ErrInteractionNotFound) {
		t.Fatalf("cross-session response: %v", err)
	}
	if err := g.RespondApproval(s.Session.ID, "stale-turn", p[0].ID, true); !errors.Is(err, ErrInteractionScope) {
		t.Fatalf("cross-turn response: %v", err)
	}
	if err := g.RespondApproval(s.Session.ID, turn.id, p[0].ID, false); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("approval did not resolve")
	}
	close(turn.done)
	e.mu.Lock()
	e.active = nil
	e.mu.Unlock()
}
func TestInteractionCancellationAndShutdownFailsClosed(t *testing.T) {
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	manager := permissions.New(permissions.ModeManual)
	manager.SetPrompter(manager.Broker())
	s.Agent.Authorizer = manager

	e := g.sessions[s.Session.ID]
	turn := &turn{id: "cancel-turn", done: make(chan struct{})}
	var once sync.Once
	turn.cancel = func() { once.Do(func() { close(turn.done) }) }
	e.mu.Lock()
	e.active = turn
	e.mu.Unlock()
	attachInteractionHandlers(g, e, turn)
	done := make(chan struct{})
	go func() {
		defer close(done)
		decision, _ := manager.Authorize(context.Background(), agent.PermissionRequest{ToolName: "terminal"})
		if decision.Allowed {
			t.Error("cancel implicitly allowed approval")
		}
	}()
	until := time.After(time.Second)
	var p []Interaction
	for len(p) == 0 {
		p, _ = g.PendingInteractions(s.Session.ID)
		select {
		case <-until:
			t.Fatal("no pending approval")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	if err := g.Cancel(s.Session.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cancel left approval hanging")
	}
	if err := g.RespondApproval(s.Session.ID, p[0].TurnID, p[0].ID, true); !errors.Is(err, ErrInteractionNotFound) {
		t.Fatalf("stale response=%v", err)
	}
}
func TestClarificationInteractionAndSubagentIdentity(t *testing.T) {
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	b := interaction.NewBroker()
	s.Clarifications = b
	e := g.sessions[s.Session.ID]
	turn := &turn{id: "question-turn", done: make(chan struct{})}
	e.mu.Lock()
	e.active = turn
	e.mu.Unlock()
	b.SetPendingHandler(func(c *interaction.Request) {
		g.registerInteraction(e, s.Session.ID, turn.id, "", InteractionClarification, "", "", c.Questions, nil, c)
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = b.Ask(context.Background(), []interaction.Question{{Question: "Choose", Choices: []string{"a", "b"}}})
	}()
	deadline := time.After(time.Second)
	var p []Interaction
	for len(p) == 0 {
		p, _ = g.PendingInteractions(s.Session.ID)
		select {
		case <-deadline:
			t.Fatal("clarification missing")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	if p[0].Kind != InteractionClarification {
		t.Fatal("wrong interaction kind")
	}
	if err := g.RespondClarification(s.Session.ID, p[0].TurnID, p[0].ID, []string{"invalid"}); !errors.Is(err, ErrInteractionInvalid) {
		t.Fatalf("invalid answer accepted: %v", err)
	}
	if err := g.RespondClarification(s.Session.ID, p[0].TurnID, p[0].ID, []string{"a"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("clarification unresolved")
	}
	if err := g.RespondClarification(s.Session.ID, turn.id, p[0].ID, []string{"a"}); !errors.Is(err, ErrInteractionNotFound) {
		t.Fatalf("duplicate clarification response=%v", err)
	}
	close(turn.done)
	e.mu.Lock()
	e.active = nil
	e.mu.Unlock()
	// Exercise worker-origin identity through the manager's registration callback.
	manager := subagents.NewManager(subagents.Options{Profiles: map[string]subagents.Profile{}, Factory: nil})
	s.Subagents = manager
	workerTurnPtr := makeWorkerTurn()
	entry := g.sessions[s.Session.ID]
	entry.mu.Lock()
	entry.active = workerTurnPtr
	entry.mu.Unlock()
	workerManager := permissions.New(permissions.ModeManual)
	workerManager.SetPrompter(workerManager.Broker())
	worker := &subagents.Worker{ID: "worker-7", Permissions: workerManager}
	g.attachWorkerInteractions(entry, workerTurnPtr, worker)
	pendingApproval := make(chan struct{})
	go func() {
		defer close(pendingApproval)
		_, _ = worker.Permissions.Authorize(context.Background(), agent.PermissionRequest{ToolName: "write_file"})
	}()
	until := time.After(time.Second)
	p = nil
	for len(p) == 0 {
		p, _ = g.PendingInteractions(s.Session.ID)
		select {
		case <-until:
			t.Fatal("worker approval missing")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	if p[0].AgentID != "worker-7" {
		t.Fatalf("agent id=%q", p[0].AgentID)
	}
	if err := g.RespondApproval(s.Session.ID, workerTurnPtr.id, p[0].ID, false); err != nil {
		t.Fatal(err)
	}
	<-pendingApproval
	close(workerTurnPtr.done)
	entry.mu.Lock()
	entry.active = nil
	entry.mu.Unlock()
}

func makeWorkerTurn() *turn { return &turn{id: "worker-turn", done: make(chan struct{})} }

type immediateProvider struct {
	err  error
	text string
}

func (p immediateProvider) Stream(ctx context.Context, r agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	if len(r.Messages) >= 1 {
		time.Sleep(20 * time.Millisecond)
		for _, m := range r.Messages {
			if m.Content == "Steering guidance: prefer concise" {
				ev := make(chan agent.StreamEvent, 2)
				er := make(chan error)
				ev <- agent.StreamEvent{TextDelta: p.text}
				ev <- agent.StreamEvent{Finish: true}
				close(ev)
				close(er)
				return ev, er
			}
		}
	}
	ev := make(chan agent.StreamEvent, 2)
	er := make(chan error, 1)
	if p.err != nil {
		er <- p.err
	} else {
		ev <- agent.StreamEvent{TextDelta: p.text}
		ev <- agent.StreamEvent{Finish: true}
	}
	close(ev)
	close(er)
	return ev, er
}
func TestQueueAndSteerRemainDistinct(t *testing.T) {
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	h, err := g.Start(context.Background(), s.Session.ID, "hello", nil)
	if err != nil {
		t.Fatal(err)
	}
	e := g.sessions[s.Session.ID]
	e.mu.Lock()
	e.active.cancel()
	e.mu.Unlock()
	_ = await(t, h)
	if err = g.Queue(s.Session.ID, "outside turn"); err != nil {
		t.Fatalf("queue outside active turn=%v", err)
	}
	queued, err := g.PendingMessages(s.Session.ID)
	if err != nil || len(queued) != 1 || queued[0].Text != "outside turn" {
		t.Fatalf("queued snapshot=%+v err=%v", queued, err)
	}
	if err = g.Steer(s.Session.ID, "outside turn"); !errors.Is(err, ErrBusy) {
		t.Fatalf("steer outside active turn=%v", err)
	}
}

type requestProvider struct{ requests chan []agent.Message }

func (p requestProvider) Stream(ctx context.Context, r agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	select {
	case p.requests <- append([]agent.Message(nil), r.Messages...):
	case <-ctx.Done():
	}
	ev := make(chan agent.StreamEvent, 2)
	er := make(chan error)
	ev <- agent.StreamEvent{TextDelta: "ok"}
	ev <- agent.StreamEvent{Finish: true}
	close(ev)
	close(er)
	return ev, er
}

type countingProvider struct{ calls atomic.Int32 }

func (p *countingProvider) Stream(ctx context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.calls.Add(1)
	ev := make(chan agent.StreamEvent, 2)
	er := make(chan error)
	ev <- agent.StreamEvent{TextDelta: "ok"}
	ev <- agent.StreamEvent{Finish: true}
	close(ev)
	close(er)
	return ev, er
}

func TestProviderHealthIsPassive(t *testing.T) {
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	provider := &countingProvider{}
	s.Agent.Provider = provider
	// Health inspection must never invoke the provider.
	for i := 0; i < 2; i++ {
		if _, err = g.ProviderHealth(s.Session.ID); err != nil {
			t.Fatal(err)
		}
	}
	if got := provider.calls.Load(); got != 0 {
		t.Fatalf("health check made %d provider requests", got)
	}
	// A normal turn is observed through the wrapper and updates passive state.
	h, err := g.Start(context.Background(), s.Session.ID, "normal turn", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = await(t, h)
	if got := provider.calls.Load(); got == 0 {
		t.Fatal("normal runtime call did not reach provider")
	}
	report, err := g.ProviderHealth(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, health := range report.Providers {
		if health.Connection == "connected" {
			return
		}
	}
	// The mock default config has no named provider entry; the request was made
	// through the normal session runtime and health remains observational.
	if len(report.Providers) != 0 {
		t.Fatalf("unexpected providers: %+v", report.Providers)
	}
}
func TestSideQuestionCancellation(t *testing.T) {
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = g.SideQuestion(ctx, s.Session.ID, "question"); !errors.Is(err, context.Canceled) {
		t.Fatalf("error=%v", err)
	}
}

func TestGatewayQueueSessionIsolation(t *testing.T) {
	g, dir := testGateway(t)
	a, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Queue(a.Session.ID, "same"); err != nil {
		t.Fatal(err)
	}
	if err := g.Queue(a.Session.ID, "same"); err != nil {
		t.Fatal(err)
	}
	if err := g.Queue(b.Session.ID, "other"); err != nil {
		t.Fatal(err)
	}
	qa, err := g.PendingMessages(a.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	qb, err := g.PendingMessages(b.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(qa) != 2 || len(qb) != 1 {
		t.Fatalf("queue lengths: a=%d b=%d", len(qa), len(qb))
	}
	if qa[0].ID == qa[1].ID || qa[0].ID == qb[0].ID || qa[0].Text != qa[1].Text {
		t.Fatalf("message identity/isolation incorrect: %+v %+v", qa, qb)
	}
}

func TestGatewayQueueConcurrentSubmissions(t *testing.T) {
	g, dir := testGateway(t)
	sess, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	const n = 64
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if err := g.Queue(sess.Session.ID, "payload"); err != nil {
				t.Errorf("Queue: %v", err)
			}
		}()
	}
	close(start)
	wg.Wait()
	messages, err := g.PendingMessages(sess.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != n {
		t.Fatalf("got %d accepted messages, want %d", len(messages), n)
	}
	seen := make(map[string]bool, n)
	for i, m := range messages {
		if seen[m.ID] {
			t.Fatalf("duplicate ID %q", m.ID)
		}
		seen[m.ID] = true
		if m.Accepted != uint64(i+1) {
			t.Fatalf("message order %d has acceptance %d", i, m.Accepted)
		}
	}
}

func TestGatewayQueueRemainsPendingAfterTurnCompletion(t *testing.T) {
	g, dir := testGateway(t)
	sess, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	// Queue is deliberately independent of active turns and does not execute.
	if err := g.Queue(sess.Session.ID, "follow-up"); err != nil {
		t.Fatal(err)
	}
	h, err := g.Start(context.Background(), sess.Session.ID, "current", nil)
	if err != nil {
		t.Fatal(err)
	}
	if result := await(t, h); result.Err != nil {
		t.Fatalf("current turn failed: %v", result.Err)
	}
	pending, err := g.PendingMessages(sess.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].Text != "follow-up" {
		t.Fatalf("queued follow-up lost or executed: %+v", pending)
	}
}

func TestGatewayQueueRejectsSessionClosure(t *testing.T) {
	g, dir := testGateway(t)
	sess, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.CloseSession(sess.Session.ID); err != nil {
		t.Fatal(err)
	}
	if err := g.Queue(sess.Session.ID, "after close"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Queue after close error=%v, want ErrNotFound", err)
	}
	if _, err := g.PendingMessages(sess.Session.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("snapshot after close error=%v, want ErrNotFound", err)
	}
}
