package gateway

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/interaction"
	"github.com/featheragent/featheragent/internal/mcp"
	"github.com/featheragent/featheragent/internal/permissions"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/subagents"
	"github.com/featheragent/featheragent/internal/usage"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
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

func TestEmergencyStopComputerUseCallsOnlyBackendStopHook(t *testing.T) {
	g, dir := testGateway(t)
	created, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	e := g.sessions[created.Session.ID]
	called := false
	e.mu.Lock()
	e.session.Agent.EmergencyStopComputerUse = func() error { called = true; return nil }
	e.mu.Unlock()
	if err := g.EmergencyStopComputerUse(created.Session.ID); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("runtime emergency stop hook was not called")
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
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	defer close(release)
	runtimeA, err := g.Get(a.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	runtimeA.Agent.Provider = cancelGateProvider{started: started, release: release}
	ha, err := g.Start(context.Background(), a.Session.ID, "blocked", nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled session provider did not start")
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
		if aa[i].Sequence != bb[i].Sequence || aa[i].Sequence != uint64(i+1) || aa[i].SessionID != s.Session.ID || (aa[i].TurnID == "" && aa[i].Event.Type != agent.EventUsage) {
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
		g.registerInteraction(e, s.Session.ID, turn.id, "", InteractionApproval, a.Info.ToolName, a.Info.Reason, a.Info.Arguments, nil, a, nil)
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

func TestPendingApprovalPublishesToolArguments(t *testing.T) {
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	e := g.sessions[s.Session.ID]
	turn := &turn{id: "approval-details", done: make(chan struct{})}
	e.mu.Lock()
	e.active = turn
	e.mu.Unlock()
	args := `{"path":"notes/fixture.txt","content":"synthetic"}`
	a := &permissions.Approval{Info: permissions.ApprovalInfo{ToolName: "write_file", Arguments: args, Reason: "manual mode requires approval"}}
	g.registerInteraction(e, s.Session.ID, turn.id, "", InteractionApproval, a.Info.ToolName, a.Info.Reason, a.Info.Arguments, nil, a, nil)
	pending, err := g.PendingInteractions(s.Session.ID)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending interactions = %v, %v", pending, err)
	}
	if pending[0].ToolName != "write_file" || pending[0].Arguments != args {
		t.Fatalf("approval details were lost: %+v", pending[0])
	}
	e.mu.Lock()
	delete(e.pending, pending[0].ID)
	delete(e.interactionHistory, pending[0].ID)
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
		g.registerInteraction(e, s.Session.ID, turn.id, "", InteractionClarification, "", "", "", c.Questions, nil, c)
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
	if err := g.Steer(s.Session.ID, "idle"); !errors.Is(err, ErrBusy) {
		t.Fatalf("idle Steer error=%v", err)
	}
	gate := make(chan struct{})
	started := make(chan struct{}, 2)
	provider := barrierProvider{started: started, release: gate}
	s.Agent.Provider = provider
	h, err := g.Start(context.Background(), s.Session.ID, "hello", nil)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if err = g.Queue(s.Session.ID, "queued user input"); err != nil {
		t.Fatal(err)
	}
	if err = g.Steer(s.Session.ID, "steering guidance"); err != nil {
		t.Fatal(err)
	}
	pending, err := g.PendingMessages(s.Session.ID)
	if err != nil || len(pending) != 1 || pending[0].Text != "queued user input" {
		t.Fatalf("pending=%+v err=%v", pending, err)
	}
	close(gate)
	if r := await(t, h); r.Err != nil {
		t.Fatal(r.Err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("queued follow-up did not start")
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
func TestSideQuestionLeasesDrainBeforeSessionClose(t *testing.T) {
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}, 2), make(chan struct{})
	s.SideProvider = barrierProvider{started: started, release: release}
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { _, err := g.SideQuestion(context.Background(), s.Session.ID, "question"); results <- err }()
	}
	<-started
	<-started
	g.mu.Lock()
	e := g.sessions[s.Session.ID]
	g.mu.Unlock()
	e.mu.Lock()
	if e.sideQuestions != 2 {
		t.Fatalf("leases=%d", e.sideQuestions)
	}
	e.mu.Unlock()
	closed := make(chan error, 1)
	go func() { closed <- g.CloseSession(s.Session.ID) }()
	deadline := time.After(time.Second)
	for {
		e.mu.Lock()
		closing := e.closing
		e.mu.Unlock()
		if closing {
			break
		}
		select {
		case <-deadline:
			t.Fatal("close did not begin")
		default:
			runtime.Gosched()
		}
	}
	select {
	case err := <-closed:
		t.Fatalf("runtime closed while side question active: %v", err)
	default:
	}
	close(release)
	for i := 0; i < 2; i++ {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
}

func TestSideQuestionCancellationAndProviderErrorReleaseLeases(t *testing.T) {
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}, 1), make(chan struct{})
	s.SideProvider = barrierProvider{started: started, release: release}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := g.SideQuestion(ctx, s.Session.ID, "cancel"); done <- err }()
	<-started
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel error=%v", err)
	}
	s.SideProvider = barrierProvider{failure: errors.New("provider failed")}
	if _, err := g.SideQuestion(context.Background(), s.Session.ID, "fail"); err == nil || err.Error() != "provider failed" {
		t.Fatalf("provider error=%v", err)
	}
	g.mu.Lock()
	e := g.sessions[s.Session.ID]
	g.mu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.sideQuestions != 0 {
		t.Fatalf("leaked leases: %d", e.sideQuestions)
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

type barrierProvider struct {
	started chan<- struct{}
	release <-chan struct{}
	seen    chan<- string
	failure error
}

type activePrefixProvider struct {
	started chan<- struct{}
	release <-chan struct{}
}

func (p activePrefixProvider) Stream(ctx context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	events := make(chan agent.StreamEvent, 2)
	errors := make(chan error)
	go func() {
		defer close(events)
		defer close(errors)
		events <- agent.StreamEvent{TextDelta: "published prefix"}
		select {
		case p.started <- struct{}{}:
		case <-ctx.Done():
			return
		}
		select {
		case <-p.release:
		case <-ctx.Done():
			return
		}
		events <- agent.StreamEvent{Finish: true}
	}()
	return events, errors
}

func TestGatewaySnapshotCapturesPublishedActiveStreamPrefix(t *testing.T) {
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	s.Agent.Provider = activePrefixProvider{started: started, release: release}
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	h, err := g.Start(context.Background(), s.Session.ID, "hold stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	deadline := time.After(3 * time.Second)
	for {
		select {
		case event := <-sub.Events:
			if event.Event.Type != agent.EventTextDelta {
				continue
			}
			if event.Event.Text != "published prefix" {
				t.Fatalf("published text=%q", event.Event.Text)
			}
			goto published
		case <-deadline:
			t.Fatal("timed out waiting for the published stream prefix")
		}
	}

published:
	snapshot, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer snapshot.Close()
	if snapshot.Snapshot.ExecutionState != ExecutionRunning || snapshot.Snapshot.ActiveStreamText != "published prefix" {
		t.Fatalf("active snapshot stream=%q state=%q", snapshot.Snapshot.ActiveStreamText, snapshot.Snapshot.ExecutionState)
	}
	close(release)
	if result := await(t, h); result.Err != nil {
		t.Fatalf("held stream result: %v", result.Err)
	}
}

func (p barrierProvider) Stream(ctx context.Context, r agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	var prompt string
	for i := len(r.Messages) - 1; i >= 0; i-- {
		if r.Messages[i].Role == "user" {
			prompt = r.Messages[i].Content
			break
		}
	}
	if p.seen != nil {
		select {
		case p.seen <- prompt:
		case <-ctx.Done():
		}
	}
	if p.started != nil {
		select {
		case p.started <- struct{}{}:
		case <-ctx.Done():
		}
	}
	ev := make(chan agent.StreamEvent, 2)
	er := make(chan error, 1)
	go func() {
		defer close(ev)
		defer close(er)
		if p.release != nil {
			select {
			case <-p.release:
			case <-ctx.Done():
				er <- ctx.Err()
				return
			}
		}
		if p.failure != nil {
			er <- p.failure
			return
		}
		ev <- agent.StreamEvent{TextDelta: "ok"}
		ev <- agent.StreamEvent{Finish: true}
	}()
	return ev, er
}

func TestGatewayQueueSessionIsolation(t *testing.T) {
	g, dir := testGateway(t)
	a, _ := g.Create(context.Background(), dir)
	b, _ := g.Create(context.Background(), dir)
	gateA, gateB := make(chan struct{}), make(chan struct{})
	startedA, startedB := make(chan struct{}, 2), make(chan struct{}, 2)
	a.Agent.Provider = barrierProvider{started: startedA, release: gateA}
	b.Agent.Provider = barrierProvider{started: startedB, release: gateB}
	ha, err := g.Start(context.Background(), a.Session.ID, "hold-a", nil)
	if err != nil {
		t.Fatal(err)
	}
	<-startedA
	hb, err := g.Start(context.Background(), b.Session.ID, "hold-b", nil)
	if err != nil {
		t.Fatal(err)
	}
	<-startedB
	if err = g.Queue(a.Session.ID, "same"); err != nil {
		t.Fatal(err)
	}
	if err = g.Queue(a.Session.ID, "same"); err != nil {
		t.Fatal(err)
	}
	if err = g.Queue(b.Session.ID, "other"); err != nil {
		t.Fatal(err)
	}
	qa, _ := g.PendingMessages(a.Session.ID)
	qb, _ := g.PendingMessages(b.Session.ID)
	if len(qa) != 2 || len(qb) != 1 {
		t.Fatalf("queue lengths: a=%d b=%d", len(qa), len(qb))
	}
	if qa[0].ID == qa[1].ID || qa[0].ID == qb[0].ID || qa[0].Text != qa[1].Text {
		t.Fatalf("message identity/isolation incorrect: %+v %+v", qa, qb)
	}
	close(gateA)
	close(gateB)
	if r := await(t, ha); r.Err != nil {
		t.Fatal(r.Err)
	}
	if r := await(t, hb); r.Err != nil {
		t.Fatal(r.Err)
	}
}

func TestGatewayQueueConcurrentSubmissions(t *testing.T) {
	g, dir := testGateway(t)
	sess, _ := g.Create(context.Background(), dir)
	gate := make(chan struct{})
	started := make(chan struct{}, 80)
	seen := make(chan string, 80)
	sess.Agent.Provider = barrierProvider{started: started, release: gate, seen: seen}
	first, err := g.Start(context.Background(), sess.Session.ID, "hold", nil)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	const n = 64
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			if err := g.Queue(sess.Session.ID, fmt.Sprintf("queued-%03d", i)); err != nil {
				t.Errorf("Queue: %v", err)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	messages, err := g.PendingMessages(sess.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != n {
		t.Fatalf("pending=%d want %d", len(messages), n)
	}
	for i, m := range messages {
		if m.Accepted != uint64(i+1) {
			t.Fatalf("acceptance order at %d: %d", i, m.Accepted)
		}
	}
	close(gate)
	if r := await(t, first); r.Err != nil {
		t.Fatal(r.Err)
	}
	// The first queued item starts after releasing the initial turn. Keep subsequent
	// turns completing immediately, then assert provider-observed FIFO prompts.
	got := make([]string, 0, n+1)
	for i := 0; i < n+1; i++ {
		select {
		case p := <-seen:
			got = append(got, p)
		case <-time.After(5 * time.Second):
			t.Fatalf("only %d provider requests", len(got))
		}
	}
	for i := 0; i < n; i++ {
		want := messages[i].Text
		if got[i+1] != want {
			t.Fatalf("provider request %d=%q want %q", i, got[i+1], want)
		}
	}
}

func TestGatewayQueueAutomaticallyExecutesFollowup(t *testing.T) {
	g, dir := testGateway(t)
	sess, _ := g.Create(context.Background(), dir)
	gate := make(chan struct{})
	started := make(chan struct{}, 4)
	seen := make(chan string, 4)
	sess.Agent.Provider = barrierProvider{started: started, release: gate, seen: seen}
	current, err := g.Start(context.Background(), sess.Session.ID, "current", nil)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if err = g.Queue(sess.Session.ID, "follow-up"); err != nil {
		t.Fatal(err)
	}
	close(gate)
	if r := await(t, current); r.Err != nil {
		t.Fatal(r.Err)
	}
	select {
	case prompt := <-seen:
		if prompt != "current" {
			t.Fatalf("first prompt=%q", prompt)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("initial request missing")
	}
	select {
	case prompt := <-seen:
		if prompt != "follow-up" {
			t.Fatalf("follow-up prompt=%q", prompt)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("queued follow-up did not execute")
	}
}

type errorBarrierProvider struct {
	started chan<- struct{}
	release <-chan struct{}
	failure error
}

func (p errorBarrierProvider) Stream(ctx context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	if p.started != nil {
		select {
		case p.started <- struct{}{}:
		case <-ctx.Done():
		}
	}
	ev := make(chan agent.StreamEvent)
	er := make(chan error, 1)
	go func() {
		defer close(ev)
		defer close(er)
		select {
		case <-p.release:
		case <-ctx.Done():
			er <- ctx.Err()
			return
		}
		er <- p.failure
	}()
	return ev, er
}

func TestGatewayQueueCompetingStartCannotBypass(t *testing.T) {
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	gate := make(chan struct{})
	started := make(chan struct{}, 3)
	seen := make(chan string, 3)
	s.Agent.Provider = barrierProvider{started: started, release: gate, seen: seen}
	h, err := g.Start(context.Background(), s.Session.ID, "active", nil)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if err = g.Queue(s.Session.ID, "queued"); err != nil {
		t.Fatal(err)
	}
	if _, err = g.Start(context.Background(), s.Session.ID, "bypass", nil); !errors.Is(err, ErrBusy) {
		t.Fatalf("competing Start error=%v want ErrBusy", err)
	}
	close(gate)
	if r := await(t, h); r.Err != nil {
		t.Fatal(r.Err)
	}
	for _, want := range []string{"active", "queued"} {
		select {
		case got := <-seen:
			if got != want {
				t.Fatalf("provider prompt=%q want %q", got, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("missing prompt %q", want)
		}
	}
}

func TestGatewayQueueCancellationPreservesPendingAndDoesNotFollow(t *testing.T) {
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	gate := make(chan struct{})
	started := make(chan struct{}, 2)
	seen := make(chan string, 2)
	s.Agent.Provider = barrierProvider{started: started, release: gate, seen: seen}
	h, err := g.Start(context.Background(), s.Session.ID, "active", nil)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if err = g.Queue(s.Session.ID, "pending"); err != nil {
		t.Fatal(err)
	}
	if err = g.Cancel(s.Session.ID); err != nil {
		t.Fatal(err)
	}
	if r := await(t, h); !errors.Is(r.Err, context.Canceled) {
		t.Fatalf("canceled turn error=%v", r.Err)
	}
	pending, err := g.PendingMessages(s.Session.ID)
	if err != nil || len(pending) != 1 || pending[0].Text != "pending" {
		t.Fatalf("pending=%+v err=%v", pending, err)
	}
	select {
	case got := <-seen:
		if got != "active" {
			t.Fatalf("unexpected follow-up provider call %q", got)
		}
	default:
	}
}

func TestGatewayQueueShutdownSuppressesFollowup(t *testing.T) {
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	gate := make(chan struct{})
	started := make(chan struct{}, 2)
	seen := make(chan string, 2)
	s.Agent.Provider = barrierProvider{started: started, release: gate, seen: seen}
	h, err := g.Start(context.Background(), s.Session.ID, "active", nil)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if err = g.Queue(s.Session.ID, "pending"); err != nil {
		t.Fatal(err)
	}
	shutdown := make(chan error, 1)
	go func() { shutdown <- g.Shutdown() }()
	// closeEntry cancels active runtime; provider barrier observes context cancellation.
	if r := await(t, h); r.Err == nil {
		t.Fatal("expected active turn cancellation during shutdown")
	}
	if err := <-shutdown; err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-seen:
		if got != "active" {
			t.Fatalf("unexpected post-shutdown request %q", got)
		}
	default:
	}
}

func TestGatewayQueueInitializationFailureRetainsHead(t *testing.T) {
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	e := g.sessions[s.Session.ID]
	// A nil persistence store is rejected inside sessions.Runtime's asynchronous
	// initializer, after channel admission; the queue must not retry this started turn.
	original := e.session.Store
	e.session.Store = nil
	if err := g.Queue(s.Session.ID, "failed after admission"); err != nil {
		t.Fatalf("Queue admission: %v", err)
	}
	// Restore only after the failed turn is known complete through its active slot.
	deadline := time.After(3 * time.Second)
	for {
		e.mu.Lock()
		idle := e.active == nil
		e.mu.Unlock()
		if idle {
			break
		}
		select {
		case <-deadline:
			t.Fatal("failed turn did not finish")
		default:
			runtime.Gosched()
		}
	}
	e.session.Store = original
	pending, err := g.PendingMessages(s.Session.ID)
	if err != nil || len(pending) != 0 {
		t.Fatalf("started message should not be retried: %+v err=%v", pending, err)
	}
}

func TestGatewayQueueClientlessScheduling(t *testing.T) {
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	called := make(chan string, 1)
	s.Agent.Provider = barrierProvider{seen: called}
	if err := g.Queue(s.Session.ID, "clientless"); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-called:
		if got != "clientless" {
			t.Fatalf("prompt=%q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("queue scheduling depended on client event consumption")
	}
}

func TestGatewayQueuePauseResumeAndClear(t *testing.T) {
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	gate := make(chan struct{})
	started := make(chan struct{}, 5)
	seen := make(chan string, 5)
	s.Agent.Provider = barrierProvider{started: started, release: gate, seen: seen}
	h, err := g.Start(context.Background(), s.Session.ID, "active", nil)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if err = g.PauseQueue(s.Session.ID); err != nil {
		t.Fatal(err)
	}
	if err = g.Queue(s.Session.ID, "discard-me"); err != nil {
		t.Fatal(err)
	}
	if err = g.ClearQueue(s.Session.ID); err != nil {
		t.Fatal(err)
	}
	if err = g.Queue(s.Session.ID, "one"); err != nil {
		t.Fatal(err)
	}
	if err = g.Queue(s.Session.ID, "two"); err != nil {
		t.Fatal(err)
	}
	close(gate)
	if r := await(t, h); r.Err != nil {
		t.Fatal(r.Err)
	}
	// Pause prevents automatic follow-up; both accepted messages remain ordered.
	pending, err := g.PendingMessages(s.Session.ID)
	if err != nil || len(pending) != 2 || pending[0].Text != "one" || pending[1].Text != "two" {
		t.Fatalf("paused pending=%+v err=%v", pending, err)
	}
	if err = g.ResumeQueue(s.Session.ID); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"active", "one", "two"} {
		select {
		case got := <-seen:
			if got != want {
				t.Fatalf("request=%q want %q", got, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("missing request %q", want)
		}
	}
}

func TestGatewayQueueResumeIdleSchedulesPending(t *testing.T) {
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	seen := make(chan string, 3)
	s.Agent.Provider = barrierProvider{seen: seen}
	if err := g.PauseQueue(s.Session.ID); err != nil {
		t.Fatal(err)
	}
	if err := g.Queue(s.Session.ID, "idle-pending"); err != nil {
		t.Fatal(err)
	}
	if err := g.ResumeQueue(s.Session.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-seen:
		if got != "idle-pending" {
			t.Fatalf("prompt=%q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("resume did not schedule idle queue")
	}
}

func TestGatewayQueueResumeWhileActiveDoesNotCompete(t *testing.T) {
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	gate := make(chan struct{})
	started := make(chan struct{}, 4)
	seen := make(chan string, 4)
	s.Agent.Provider = barrierProvider{started: started, release: gate, seen: seen}
	if err := g.PauseQueue(s.Session.ID); err != nil {
		t.Fatal(err)
	}
	h, err := g.Start(context.Background(), s.Session.ID, "active", nil)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if err = g.Queue(s.Session.ID, "pending"); err != nil {
		t.Fatal(err)
	}
	if err = g.ResumeQueue(s.Session.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = g.Start(context.Background(), s.Session.ID, "competing", nil); !errors.Is(err, ErrBusy) {
		t.Fatalf("competing start=%v", err)
	}
	close(gate)
	if r := await(t, h); r.Err != nil {
		t.Fatal(r.Err)
	}
	for _, want := range []string{"active", "pending"} {
		select {
		case got := <-seen:
			if got != want {
				t.Fatalf("request=%q want %q", got, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("missing %q", want)
		}
	}
}

func TestGatewayQueueFailurePausesPending(t *testing.T) {
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	gate := make(chan struct{})
	started := make(chan struct{}, 2)
	seen := make(chan string, 2)
	s.Agent.Provider = barrierProvider{started: started, release: gate, seen: seen, failure: errors.New("provider failed")}
	h, err := g.Start(context.Background(), s.Session.ID, "active", nil)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if err = g.Queue(s.Session.ID, "must-wait"); err != nil {
		t.Fatal(err)
	}
	close(gate)
	if r := await(t, h); r.Err == nil {
		t.Fatal("expected provider failure")
	}
	pending, err := g.PendingMessages(s.Session.ID)
	if err != nil || len(pending) != 1 || pending[0].Text != "must-wait" {
		t.Fatalf("pending=%+v err=%v", pending, err)
	}
	if err = g.ResumeQueue(s.Session.ID); err != nil {
		t.Fatal(err)
	}
	// Provider intentionally fails again; pending item is admitted once but not retried.
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("resume did not start failed head")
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

func TestGatewayQueuePauseAndResumeSessionIsolation(t *testing.T) {
	g, dir := testGateway(t)
	a, _ := g.Create(context.Background(), dir)
	b, _ := g.Create(context.Background(), dir)
	seenA, seenB := make(chan string, 2), make(chan string, 2)
	a.Agent.Provider = barrierProvider{seen: seenA}
	b.Agent.Provider = barrierProvider{seen: seenB}
	if err := g.PauseQueue(a.Session.ID); err != nil {
		t.Fatal(err)
	}
	if err := g.Queue(a.Session.ID, "held"); err != nil {
		t.Fatal(err)
	}
	if err := g.Queue(b.Session.ID, "independent"); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-seenB:
		if got != "independent" {
			t.Fatalf("session B prompt=%q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("session B was blocked by A pause")
	}
	select {
	case got := <-seenA:
		t.Fatalf("paused session executed %q", got)
	default:
	}
	if err := g.ResumeQueue(a.Session.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-seenA:
		if got != "held" {
			t.Fatalf("session A prompt=%q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("resume did not execute session A")
	}
}

func TestGatewayQueueEventsSnapshotsReplayAndSubscribers(t *testing.T) {
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	a, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err = g.PauseQueue(s.Session.ID); err != nil {
		t.Fatal(err)
	}
	if err = g.Queue(s.Session.ID, "queued"); err != nil {
		t.Fatal(err)
	}
	readQueue := func(sub *Subscription, want string) Event {
		t.Helper()
		select {
		case ev := <-sub.Events:
			if ev.Queue == nil || ev.Queue.Action != want {
				t.Fatalf("event=%+v want %s", ev, want)
			}
			return ev
		case <-time.After(time.Second):
			t.Fatalf("missing %s event", want)
			return Event{}
		}
	}
	pauseA := readQueue(a, "paused")
	pauseB := readQueue(b, "paused")
	if pauseA.Sequence != pauseB.Sequence {
		t.Fatal("subscriber sequence mismatch")
	}
	acceptA := readQueue(a, "accepted")
	acceptB := readQueue(b, "accepted")
	if acceptA.Sequence != acceptB.Sequence || len(acceptA.Queue.State.Messages) != 1 {
		t.Fatalf("accept A=%+v B=%+v", acceptA, acceptB)
	}
	msg := acceptA.Queue.State.Messages[0]
	if msg.Order == 0 || msg.ID == "" || msg.Text != "queued" || !acceptA.Queue.State.Paused {
		t.Fatalf("queue snapshot message=%+v", msg)
	}
	reconnect, err := g.Subscribe(s.Session.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer reconnect.Close()
	if len(reconnect.Replay) != 1 || reconnect.Replay[0].Queue == nil || reconnect.Replay[0].Queue.Action != "accepted" {
		t.Fatalf("replay=%+v", reconnect.Replay)
	}
	if !reconnect.Snapshot.Queue.Paused || len(reconnect.Snapshot.Queue.Messages) != 1 {
		t.Fatalf("snapshot queue=%+v", reconnect.Snapshot.Queue)
	}
}

func TestGatewayCancelPausesFollowupAndSnapshotShowsTerminalIdle(t *testing.T) {
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	started := make(chan struct{}, 2)
	seen := make(chan string, 2)
	release := make(chan struct{})
	s.Agent.Provider = cancelGateProvider{started: started, seen: seen, release: release}
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	h, err := g.Start(context.Background(), s.Session.ID, "active", nil)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if err = g.Queue(s.Session.ID, "queued follow-up"); err != nil {
		t.Fatal(err)
	}
	if err = g.Cancel(s.Session.ID); err != nil {
		t.Fatal(err)
	}
	close(release)
	r := await(t, h)
	if !errors.Is(r.Err, context.Canceled) {
		t.Fatalf("cancel result=%v", r.Err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snap, e := g.Subscribe(s.Session.ID, 0)
		if e == nil {
			idle := snap.Snapshot.ActiveTurnID == "" && snap.Snapshot.Queue.Paused && len(snap.Snapshot.Queue.Messages) == 1
			snap.Close()
			if idle {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	snap, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer snap.Close()
	if snap.Snapshot.ExecutionState != ExecutionIdle || !snap.Snapshot.Queue.Paused || len(snap.Snapshot.Queue.Messages) != 1 {
		t.Fatalf("recovery snapshot=%+v", snap.Snapshot)
	}
	if got := <-seen; got != "active" {
		t.Fatalf("unexpected queued execution %q", got)
	}
}

type cancelGateProvider struct {
	started chan<- struct{}
	seen    chan<- string
	release <-chan struct{}
}

func (p cancelGateProvider) Stream(ctx context.Context, r agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out := make(chan agent.StreamEvent, 1)
	errs := make(chan error, 1)
	select {
	case p.seen <- lastUser(r.Messages):
	default:
	}
	select {
	case p.started <- struct{}{}:
	default:
	}
	go func() {
		defer close(out)
		defer close(errs)
		select {
		case <-p.release:
			out <- agent.StreamEvent{TextDelta: "done", Finish: true}
		case <-ctx.Done():
			errs <- ctx.Err()
		}
	}()
	return out, errs
}

func lastUser(messages []agent.Message) string {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "user" {
			return messages[i].Content
		}
	}
	return ""
}

func TestGatewayQueueEventsAssociateAutomaticFollowupTurn(t *testing.T) {
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	gate := make(chan struct{})
	started := make(chan struct{}, 3)
	seen := make(chan string, 3)
	s.Agent.Provider = barrierProvider{started: started, release: gate, seen: seen}
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	h, err := g.Start(context.Background(), s.Session.ID, "active", nil)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if err = g.Queue(s.Session.ID, "follow-up"); err != nil {
		t.Fatal(err)
	}
	var accepted Event
	deadline := time.After(time.Second)
	for accepted.Queue == nil || accepted.Queue.Action != "accepted" {
		select {
		case accepted = <-sub.Events:
		case <-deadline:
			t.Fatal("missing accepted event")
		}
	}
	close(gate)
	if r := await(t, h); r.Err != nil {
		t.Fatal(r.Err)
	}
	var scheduled Event
	for scheduled.Queue == nil || scheduled.Queue.Action != "scheduled" {
		select {
		case scheduled = <-sub.Events:
		case <-time.After(3 * time.Second):
			t.Fatal("missing scheduled event")
		}
	}
	if scheduled.Queue.MessageID != accepted.Queue.MessageID || scheduled.Queue.TurnID == "" || scheduled.TurnID != scheduled.Queue.TurnID {
		t.Fatalf("association=%+v", scheduled)
	}
	select {
	case got := <-seen:
		if got != "active" {
			t.Fatalf("first=%q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("missing first provider call")
	}
	select {
	case got := <-seen:
		if got != "follow-up" {
			t.Fatalf("second=%q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("missing follow-up call")
	}
}

func TestGatewayQueueConcurrentEventStateMatchesSnapshot(t *testing.T) {
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	if err := g.PauseQueue(s.Session.ID); err != nil {
		t.Fatal(err)
	}
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	const n = 20
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := g.Queue(s.Session.ID, fmt.Sprintf("q-%02d", i)); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	snapshot, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer snapshot.Close()
	if len(snapshot.Snapshot.Queue.Messages) != n || !snapshot.Snapshot.Queue.Paused {
		t.Fatalf("snapshot=%+v", snapshot.Snapshot.Queue)
	}
	last := uint64(0)
	seen := 0
	for seen < n {
		select {
		case ev := <-sub.Events:
			if ev.Sequence <= last {
				t.Fatalf("sequence regressed %d <= %d", ev.Sequence, last)
			}
			last = ev.Sequence
			if ev.Queue != nil && ev.Queue.Action == "accepted" {
				seen++
			}
		case <-time.After(time.Second):
			t.Fatal("missing concurrent queue events")
		}
	}
}

func TestGatewayCancellationPublishesAutomaticPause(t *testing.T) {
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	gate := make(chan struct{})
	started := make(chan struct{}, 2)
	s.Agent.Provider = barrierProvider{started: started, release: gate}
	h, err := g.Start(context.Background(), s.Session.ID, "active", nil)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if err = g.Queue(s.Session.ID, "pending"); err != nil {
		t.Fatal(err)
	}
	sub, err := g.Subscribe(s.Session.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if err = g.Cancel(s.Session.ID); err != nil {
		t.Fatal(err)
	}
	if r := await(t, h); !errors.Is(r.Err, context.Canceled) {
		t.Fatalf("result=%v", r.Err)
	}
	snap, err := g.Subscribe(s.Session.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer snap.Close()
	if !snap.Snapshot.Queue.Paused || len(snap.Snapshot.Queue.Messages) != 1 {
		t.Fatalf("queue=%+v", snap.Snapshot.Queue)
	}
	found := false
	for _, ev := range snap.Replay {
		if ev.Queue != nil && ev.Queue.Action == "paused" {
			found = true
		}
	}
	if !found {
		t.Fatal("automatic pause missing from replay")
	}
}

func TestGatewayClientBoundaryRedactsSyntheticCredentials(t *testing.T) {
	g, dir := testGateway(t)
	const secret = "SyntheticCredential-4x9zQ7"
	t.Setenv("GATEWAY_TEST_API_KEY", secret)
	if err := os.WriteFile(filepath.Join(dir, ".featheragent"), nil, 0600); err == nil {
		_ = os.Remove(filepath.Join(dir, ".featheragent"))
	}
	if err := os.MkdirAll(filepath.Join(dir, ".featheragent"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".featheragent", "config.yaml"), []byte("providers:\n  test:\n    base_url: https://example.invalid/v1\n    api_key_env: GATEWAY_TEST_API_KEY\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	e := g.sessions[s.Session.ID]
	rd := redactorForRuntimeConfig(dir)
	if !strings.Contains(redactText("failure "+secret, rd), "[REDACTED]") {
		t.Fatal("known credential not redacted")
	}
	turn := &turn{id: "secret-turn", done: make(chan struct{})}
	defer func() {
		e.mu.Lock()
		if e.active == turn {
			e.active = nil
		}
		e.mu.Unlock()
		select {
		case <-turn.done:
		default:
			close(turn.done)
		}
	}()
	e.mu.Lock()
	e.active = turn
	e.mu.Unlock()
	approvalManager := permissions.New(permissions.ModeManual)
	approvalManager.SetPrompter(approvalManager.Broker())
	approvalManager.Broker().SetPendingHandler(func(a *permissions.Approval) {
		g.registerInteraction(e, s.Session.ID, turn.id, "", InteractionApproval, a.Info.ToolName, a.Info.Reason, a.Info.Arguments, nil, a, nil)
	})
	approvalDone := make(chan struct{})
	go func() {
		defer close(approvalDone)
		_, _ = approvalManager.Broker().Approve(context.Background(), permissions.ApprovalInfo{ToolName: "write_file", Reason: "write using token=" + secret})
	}()
	deadline := time.After(time.Second)
	var pending []Interaction
	for len(pending) == 0 {
		pending, err = g.PendingInteractions(s.Session.ID)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-deadline:
			t.Fatal("approval interaction was not registered")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	if len(pending) != 1 {
		t.Fatalf("pending=%+v", pending)
	}
	if strings.Contains(pending[0].Reason, secret) || !strings.Contains(pending[0].Reason, "write using") {
		t.Fatalf("approval detail not safely preserved: %q", pending[0].Reason)
	}
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	all := append([]Event(nil), sub.Replay...)
	for _, ev := range all {
		if strings.Contains(string(ev.Event.Data), secret) {
			t.Fatalf("secret in replay: %s", ev.Event.Data)
		}
	}
	for _, item := range sub.Snapshot.Interactions {
		if strings.Contains(item.Reason, secret) {
			t.Fatalf("secret in snapshot interaction: %+v", item)
		}
	}
	for _, text := range []string{"Bearer abc.defghijklmnop", "Authorization: Bearer header-token-123", "Authorization: Basic c2VjcmV0", "api_key=topsecret", "password: hunter2"} {
		got := redactText(text, newRedactor())
		if strings.Contains(got, secret) || strings.Contains(got, "abc.defghijklmnop") || strings.Contains(got, "header-token-123") || strings.Contains(got, "c2VjcmV0") || strings.Contains(got, "topsecret") || strings.Contains(got, "hunter2") {
			t.Fatalf("credential pattern not redacted: %q", got)
		}
	}
	// Redaction operates on a detached public copy; raw broker approval remains routed once.
	original := agent.Event{Type: agent.EventToolStarted, Call: &agent.ToolCall{Name: "tool", Arguments: []byte(`{"token":"` + secret + `"}`)}}
	public := redactEvent(original, rd)
	if strings.Contains(string(public.Call.Arguments), secret) {
		t.Fatal("public tool event exposed credential")
	}
	if !strings.Contains(string(original.Call.Arguments), secret) {
		t.Fatal("redaction mutated original runtime arguments")
	}
	if err := g.RespondApproval(s.Session.ID, turn.id, pending[0].ID, true); err != nil {
		t.Fatal(err)
	}
	if err := g.RespondApproval(s.Session.ID, turn.id, pending[0].ID, false); !errors.Is(err, ErrInteractionNotFound) && !errors.Is(err, ErrInteractionResolved) {
		t.Fatalf("duplicate response: %v", err)
	}
	select {
	case <-approvalDone:
	case <-time.After(time.Second):
		t.Fatal("broker response not routed")
	}
	e.mu.Lock()
	e.active = nil
	e.mu.Unlock()
	close(turn.done)
}

func TestSharedPermissionChangeRequiresRestartButAllowsOverrideAndInspection(t *testing.T) {
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	mode := "plan"
	if err = g.UpdateConfig(context.Background(), s.Session.ID, ConfigUpdate{Scope: ConfigProject, Patch: config.ManagedPatch{Permissions: &config.Permissions{Mode: mode}}}); err != nil {
		t.Fatal(err)
	}
	if _, err = g.Start(context.Background(), s.Session.ID, "must not run", nil); !errors.Is(err, ErrPermissionRestartRequired) {
		t.Fatalf("start error=%v", err)
	}
	if err = g.Queue(s.Session.ID, "must not queue/start under stale permissions"); !errors.Is(err, ErrPermissionRestartRequired) {
		t.Fatalf("queue error=%v", err)
	}
	// Simulate accepted work retained before policy changed; resumption must not execute it.
	e := g.sessions[s.Session.ID]
	e.mu.Lock()
	e.queue.Enqueue("previously accepted")
	e.queuePaused = true
	e.mu.Unlock()
	if err = g.ResumeQueue(s.Session.ID); !errors.Is(err, ErrPermissionRestartRequired) {
		t.Fatalf("resume queue error=%v", err)
	}
	pending, err := g.PendingMessages(s.Session.ID)
	if err != nil || len(pending) != 1 || pending[0].Text != "previously accepted" {
		t.Fatalf("stale queue work changed: %+v error=%v", pending, err)
	}
	e.mu.Lock()
	e.queue.Clear()
	e.mu.Unlock()
	view, err := g.Config(s.Session.ID, ConfigProject)
	if err != nil {
		t.Fatal(err)
	}
	if !view.RestartRequiredNow {
		t.Fatal("config did not report restart requirement")
	}
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	sub.Close() // inspection remains available
	sessionMode := "manual"
	if err = g.UpdateConfig(context.Background(), s.Session.ID, ConfigUpdate{Scope: ConfigSession, SessionPermission: &sessionMode}); err != nil {
		t.Fatal(err)
	}
	view, err = g.Config(s.Session.ID, ConfigSession)
	if err != nil || view.RestartRequiredNow {
		t.Fatalf("session override did not clear stale gate: %+v %v", view, err)
	}
	h, err := g.Start(context.Background(), s.Session.ID, "allowed after explicit live override", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = await(t, h)
}

func TestClarificationRedactionPreservesQuestionsAndChoices(t *testing.T) {
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	const secret = "ClarificationCredential-91xQ"
	t.Setenv("CLARIFICATION_SECRET", secret)
	e := g.sessions[s.Session.ID]
	turn := &turn{id: "clarify", done: make(chan struct{})}
	e.mu.Lock()
	e.active = turn
	e.redact = newRedactor(secret)
	e.mu.Unlock()
	defer func() { e.mu.Lock(); e.active = nil; e.mu.Unlock(); close(turn.done) }()
	questions := []interaction.Question{{Question: "Which destination?", Choices: []string{"safe", "token=" + secret}, Recommendation: "safe"}}
	clarificationBroker := interaction.NewBroker()
	requestDone := make(chan struct{})
	go func() { defer close(requestDone); _, _ = clarificationBroker.Ask(context.Background(), questions) }()
	deadline := time.After(time.Second)
	var request *interaction.Request
	for request == nil {
		select {
		case r := <-clarificationBroker.Requests():
			request = r
		case <-deadline:
			t.Fatal("clarification request not queued")
		}
	}
	g.registerInteraction(e, s.Session.ID, turn.id, "", InteractionClarification, "", "", "", questions, nil, request)
	pending, err := g.PendingInteractions(s.Session.ID)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending=%+v err=%v", pending, err)
	}
	q := pending[0].Questions[0]
	if q.Question != "Which destination?" || q.Choices[0] != "safe" || q.Choices[1] != "token=[REDACTED]" || q.Recommendation != "safe" {
		t.Fatalf("clarification lost safe details or leaked secret: %+v", q)
	}
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	for _, ev := range sub.Replay {
		if strings.Contains(string(ev.Event.Data), secret) {
			t.Fatalf("clarification event leaked: %s", ev.Event.Data)
		}
	}
	if err := g.RespondClarification(s.Session.ID, turn.id, pending[0].ID, []string{"safe"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-requestDone:
	case <-time.After(time.Second):
		t.Fatal("clarification response not routed")
	}
}

func TestProviderHealthRedactsObservedError(t *testing.T) {
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	const secret = "HealthToken-7PqX"
	e := g.sessions[s.Session.ID]
	e.redact = newRedactor(secret)
	g.recordProviderHealth(e, "mock", fmt.Errorf("request failed Authorization: Bearer %s", secret))
	e.providerMu.Lock()
	health := e.providerHealth["mock"]
	e.providerMu.Unlock()
	if strings.Contains(health.LastError, secret) || !strings.Contains(health.LastError, "[REDACTED]") {
		t.Fatalf("unsafe provider error: %q", health.LastError)
	}
}

func TestMCPControlRejectsBusySession(t *testing.T) {
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	e, err := g.lockSession(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.active = &turn{id: "busy", done: make(chan struct{})}
	e.mu.Unlock()
	if err := g.SetMCPEnabled(s.Session.ID, "missing", false); !errors.Is(err, ErrBusy) {
		t.Fatalf("SetMCPEnabled error=%v want ErrBusy", err)
	}
	e, err = g.lockSession(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.active = nil
	e.mu.Unlock()
}

func TestMCPStateSnapshotReplayAndSessionIsolation(t *testing.T) {
	g, dir := testGateway(t)
	a, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	enabled := true
	def := config.Integration{Description: "mock", Transport: "http", URL: "https://mock.invalid", Enabled: &enabled}
	ma := mcp.NewManager(map[string]config.Integration{"mock": def}, nil, mcp.ManagerOptions{})
	mb := mcp.NewManager(map[string]config.Integration{"mock": def}, nil, mcp.ManagerOptions{})
	a.Agent.MCP = ma
	b.Agent.MCP = mb
	e, err := g.lockSession(a.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.sequence = 1
	e.mu.Unlock()
	sub, err := g.Subscribe(a.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if err = g.SetMCPEnabled(a.Session.ID, "mock", false); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-sub.Events:
		if ev.Event.Type != "mcp.changed" {
			t.Fatalf("event=%s", ev.Event.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("missing event")
	}
	snap, err := g.Subscribe(a.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer snap.Close()
	if len(snap.Snapshot.MCP) != 1 || snap.Snapshot.MCP[0].Enabled {
		t.Fatalf("snapshot MCP=%+v", snap.Snapshot.MCP)
	}
	replay, err := g.Subscribe(a.Session.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer replay.Close()
	found := false
	for _, ev := range replay.Replay {
		if ev.Event.Type == "mcp.changed" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing change in replay: %+v", replay.Replay)
	}

	if !mb.IsEnabled("mock") {
		t.Fatal("session MCP state leaked")
	}
	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.MCP["mock"].IsEnabled() {
		t.Fatal("persisted defaults changed")
	}
}

type toolNamesProvider struct{ seen chan []string }

func (p toolNamesProvider) Stream(ctx context.Context, r agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	names := []string{}
	for _, x := range r.Tools {
		names = append(names, x.Name)
	}
	p.seen <- names
	ev := make(chan agent.StreamEvent, 1)
	er := make(chan error)
	ev <- agent.StreamEvent{Finish: true}
	close(ev)
	close(er)
	return ev, er
}
func TestDisabledMCPToolsOmittedFromSubsequentRequests(t *testing.T) {
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	enabled := true
	session, done := gatewayMockMCP(t)
	defer done()
	reg, _ := agent.NewRegistry()
	manager := mcp.NewManager(map[string]config.Integration{"mock": {Description: "mock", Transport: "http", URL: "https://mock.invalid", Enabled: &enabled}}, reg, mcp.ManagerOptions{Registry: reg, Connect: func(context.Context, config.Integration) (*sdk.ClientSession, error) { return session, nil }})
	s.Agent.MCP = manager
	if _, err = manager.Load(context.Background(), "mock"); err != nil {
		t.Fatal(err)
	}
	if err = g.SetMCPEnabled(s.Session.ID, "mock", false); err != nil {
		t.Fatal(err)
	}
	seen := make(chan []string, 1)
	s.Agent.Provider = toolNamesProvider{seen}
	h, err := g.Start(context.Background(), s.Session.ID, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	await(t, h)
	for _, name := range <-seen {
		if name == "mcp__mock__echo" {
			t.Fatal("disabled tool exposed to model")
		}
	}
}
func gatewayMockMCP(t *testing.T) (*sdk.ClientSession, func()) {
	t.Helper()
	ctx := context.Background()
	server := sdk.NewServer(&sdk.Implementation{Name: "mock", Version: "1"}, nil)
	sdk.AddTool(server, &sdk.Tool{Name: "echo", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *sdk.CallToolRequest, map[string]any) (*sdk.CallToolResult, any, error) {
		return &sdk.CallToolResult{}, nil, nil
	})
	st, ct := sdk.NewInMemoryTransports()
	go func() { _, _ = server.Connect(ctx, st, nil) }()
	session, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	return session, func() { _ = session.Close() }
}

func TestMCPStatusCredentialRedaction(t *testing.T) {
	secret := "mcp-secret-value"
	t.Setenv("MCP_TOKEN", secret)
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	enabled := true
	def := config.Integration{Description: "credential " + secret, Transport: "http", URL: "https://mock.invalid", Headers: map[string]string{"Authorization": "env:MCP_TOKEN"}, Enabled: &enabled}
	if err := config.UpdateManaged(dir, config.ScopeProject, config.ManagedPatch{MCP: map[string]config.Integration{"mock": def}}); err != nil {
		t.Fatal(err)
	}
	manager := mcp.NewManager(map[string]config.Integration{"mock": def}, nil, mcp.ManagerOptions{Connect: func(context.Context, config.Integration) (*sdk.ClientSession, error) {
		return nil, fmt.Errorf("connection failed: %s", secret)
	}})
	s.Agent.MCP = manager
	e, err := g.lockSession(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.redact = newRedactor(secret)
	e.mu.Unlock()
	if _, err = g.MCPStatus(s.Session.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = manager.Load(context.Background(), "mock"); err == nil {
		t.Fatal("expected connect failure")
	}
	statuses, err := g.MCPStatus(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(statuses[0].Description, secret) || strings.Contains(statuses[0].LastError, secret) {
		t.Fatalf("credential leaked in status: %+v", statuses[0])
	}
}

func TestTrackerUsageUpdatesReachOnlyOwningSession(t *testing.T) {
	g, dir := testGateway(t)
	a, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	sa, err := g.Subscribe(a.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sa.Close()
	sb, err := g.Subscribe(b.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sb.Close()
	if err := a.Usage.RecordCall(usage.Call{SessionID: a.Session.ID, Category: "btw", Model: "m", InputTokens: 11, OutputTokens: 7, CachedTokens: 3, ReasoningTokens: 2, Reported: true}); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-sa.Events:
		if got.Event.Type != agent.EventUsage || got.Event.UsageRecord == nil || got.Event.UsageRecord.Category != "btw" || got.Event.UsageRecord.InputTokens != 11 || got.Event.UsageRecord.CachedTokens != 3 || got.Sequence != 1 {
			t.Fatalf("usage event: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("usage event not published")
	}
	select {
	case got := <-sb.Events:
		t.Fatalf("usage leaked to other session: %+v", got)
	default:
	}
	records, err := g.Usage(a.Session.ID)
	if err != nil || len(records) != 1 || records[0].Category != "btw" {
		t.Fatalf("usage records=%+v err=%v", records, err)
	}
}

func TestSnapshotExecutionStateSharesSequencedTurnLifecycle(t *testing.T) {
	g, dir := testGateway(t)
	rt, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	provider := &gatewayBlockingProvider{entered: entered, release: release, ignoreCancel: true}
	rt.Agent.Provider = provider
	var releaseOnce sync.Once
	releaseProvider := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseProvider()
	sub, err := g.Subscribe(rt.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	handle, err := g.Start(context.Background(), rt.Session.ID, "hold", nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("provider not entered")
	}
	active, err := g.Subscribe(rt.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if active.Snapshot.ExecutionState != ExecutionRunning || active.Snapshot.ActiveTurnID == "" {
		t.Fatalf("active snapshot %+v", active.Snapshot)
	}
	var started Event
	select {
	case started = <-sub.Events:
	case <-time.After(time.Second):
		t.Fatal("started event missing")
	}
	if started.TurnID != active.Snapshot.ActiveTurnID {
		t.Fatalf("snapshot turn %q differs from event %q", active.Snapshot.ActiveTurnID, started.TurnID)
	}
	if !provider.waiting.Load() {
		t.Fatal("provider stopped blocking before cancellation")
	}
	if err := g.Cancel(rt.Session.ID); err != nil {
		t.Fatal(err)
	}
	cancelling, err := g.Subscribe(rt.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if cancelling.Snapshot.ActiveTurnID != active.Snapshot.ActiveTurnID || cancelling.Snapshot.ExecutionState != ExecutionCancelling {
		t.Fatalf("cancel snapshot %+v", cancelling.Snapshot)
	}
	active.Close()
	cancelling.Close()
	releaseProvider()
	select {
	case <-handle.Result:
	case <-time.After(time.Second):
		t.Fatal("cancelled turn did not return a result")
	}
	deadline := time.After(time.Second)
	for {
		idle, err := g.Subscribe(rt.Session.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		state := idle.Snapshot.ExecutionState
		idle.Close()
		if state == ExecutionIdle {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("execution did not become idle: %s", state)
		case <-time.After(time.Millisecond):
		}
	}
}

type gatewayBlockingProvider struct {
	entered      chan struct{}
	release      <-chan struct{}
	waiting      atomic.Bool
	ignoreCancel bool
}

func (p *gatewayBlockingProvider) Stream(ctx context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out := make(chan agent.StreamEvent, 1)
	errs := make(chan error, 1)
	p.waiting.Store(true)
	select {
	case p.entered <- struct{}{}:
	default:
	}
	if p.ignoreCancel {
		<-p.release
		p.waiting.Store(false)
		out <- agent.StreamEvent{TextDelta: "ok", Finish: true}
	} else {
		select {
		case <-p.release:
			p.waiting.Store(false)
			out <- agent.StreamEvent{TextDelta: "ok", Finish: true}
		case <-ctx.Done():
			p.waiting.Store(false)
			errs <- ctx.Err()
		}
	}
	close(out)
	close(errs)
	return out, errs
}

func TestPresentationSnapshotEventsCarryFreshContextUsage(t *testing.T) {
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Agent.Provider = immediateProvider{text: "hello"}
	s.Agent.ContextWindow = 64000
	sub, err := g.SubscribePresentation(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	h, err := g.Start(context.Background(), s.Session.ID, "measure context", nil)
	if err != nil {
		t.Fatal(err)
	}
	if r := await(t, h); r.Err != nil {
		t.Fatal(r.Err)
	}
	snapshots, usageAttached := 0, 0
	deadline := time.After(3 * time.Second)
	for {
		select {
		case event, ok := <-sub.Events:
			if !ok {
				t.Fatalf("subscription closed after %d snapshots (%d with usage)", snapshots, usageAttached)
			}
			if event.Event.Type != agent.EventContextSnapshot {
				if event.Event.Type == agent.EventCompleted {
					if snapshots == 0 || usageAttached != snapshots {
						t.Fatalf("snapshots=%d usage=%d", snapshots, usageAttached)
					}
					return
				}
				continue
			}
			snapshots++
			if event.Event.ContextUsage != nil && event.Event.ContextUsage.WindowTokens == 64000 {
				usageAttached++
			}
		case <-deadline:
			t.Fatalf("timed out waiting for turn events (snapshots=%d usage=%d)", snapshots, usageAttached)
		}
	}
}

func TestApprovalInteractionRedactsArgumentsAtRegistration(t *testing.T) {
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	const secret = "ApprovalCredential-4x9zQ7"
	const jsonSecret = "json-key-secret-77"
	e := g.sessions[s.Session.ID]
	turn := &turn{id: "redacted-arguments-turn", done: make(chan struct{})}
	e.mu.Lock()
	e.active = turn
	e.redact = newRedactor(secret)
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		if e.active == turn {
			e.active = nil
		}
		e.mu.Unlock()
		close(turn.done)
	}()
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	manager := permissions.New(permissions.ModeManual)
	manager.SetPrompter(manager.Broker())
	manager.Broker().SetPendingHandler(func(a *permissions.Approval) {
		if a == nil {
			return
		}
		g.registerInteraction(e, s.Session.ID, turn.id, "", InteractionApproval, a.Info.ToolName, a.Info.Reason, a.Info.Arguments, nil, a, nil)
	})
	args := `{"command":"echo ` + secret + `","api_key":"` + jsonSecret + `"}`
	type approvalResult struct {
		allowed bool
		err     error
	}
	approvalDone := make(chan approvalResult, 1)
	go func() {
		allowed, err := manager.Broker().Approve(context.Background(), permissions.ApprovalInfo{ToolName: "write_file", Arguments: args, Reason: "approval for token=" + secret})
		approvalDone <- approvalResult{allowed: allowed, err: err}
	}()
	deadline := time.After(time.Second)
	var pending []Interaction
	for len(pending) == 0 {
		pending, err = g.PendingInteractions(s.Session.ID)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-deadline:
			t.Fatal("approval interaction was not registered")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	if len(pending) != 1 {
		t.Fatalf("pending=%+v", pending)
	}
	item := pending[0]
	if strings.Contains(item.Arguments, secret) || strings.Contains(item.Arguments, jsonSecret) {
		t.Fatalf("secret leaked in pending arguments: %q", item.Arguments)
	}
	if strings.Contains(item.Reason, secret) || !strings.Contains(item.Reason, "approval for") {
		t.Fatalf("pending reason not safely redacted: %q", item.Reason)
	}
	if !strings.Contains(item.Arguments, "[REDACTED]") {
		t.Fatalf("pending arguments missing redaction marker: %q", item.Arguments)
	}
	e.mu.Lock()
	history, ok := e.interactionHistory[item.ID]
	e.mu.Unlock()
	if !ok {
		t.Fatalf("interaction history missing entry %s", item.ID)
	}
	if strings.Contains(history.Arguments, secret) || strings.Contains(history.Arguments, jsonSecret) {
		t.Fatalf("secret leaked in interaction history arguments: %q", history.Arguments)
	}
	if strings.Contains(history.Reason, secret) {
		t.Fatalf("secret leaked in interaction history reason: %q", history.Reason)
	}
	var foundRequested bool
	for !foundRequested {
		select {
		case ev := <-sub.Events:
			if ev.Event.Type != agent.EventInteractionRequested {
				continue
			}
			foundRequested = true
			data := string(ev.Event.Data)
			if strings.Contains(data, secret) || strings.Contains(data, jsonSecret) {
				t.Fatalf("secret leaked in published interaction event: %s", data)
			}
			if !strings.Contains(data, "[REDACTED]") {
				t.Fatalf("published interaction event missing redaction marker: %s", data)
			}
		case <-time.After(time.Second):
			t.Fatal("interaction requested event was not published")
		}
	}
	snap, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer snap.Close()
	if len(snap.Snapshot.Interactions) != 1 {
		t.Fatalf("snapshot interactions=%+v", snap.Snapshot.Interactions)
	}
	if strings.Contains(snap.Snapshot.Interactions[0].Arguments, secret) || strings.Contains(snap.Snapshot.Interactions[0].Arguments, jsonSecret) {
		t.Fatalf("secret leaked in snapshot interaction: %+v", snap.Snapshot.Interactions[0])
	}
	if err := g.RespondApproval(s.Session.ID, turn.id, item.ID, true); err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-approvalDone:
		if result.err != nil || !result.allowed {
			t.Fatalf("approval resolution failed: allowed=%v err=%v", result.allowed, result.err)
		}
	case <-time.After(time.Second):
		t.Fatal("approval was not resolved after response")
	}
}
