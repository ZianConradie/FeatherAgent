package gateway

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/sessions"
)

type gateCompactor struct {
	entered chan struct{}
	release chan struct{}
	err     error
	result  agent.CompactionResult
}

func (c *gateCompactor) Compact(ctx context.Context, _ agent.CompactionRequest) (agent.CompactionResult, error) {
	if c.entered != nil {
		close(c.entered)
	}
	if c.release != nil {
		select {
		case <-c.release:
		case <-ctx.Done():
			return agent.CompactionResult{}, ctx.Err()
		}
	}
	return c.result, c.err
}
func historyForCompaction(t *testing.T, g *Gateway, id string) {
	t.Helper()
	for _, content := range []string{"u1", "a1", "u2", "a2", "u3", "a3"} {
		recordType := "user_message"
		if strings.HasPrefix(content, "a") {
			recordType = "assistant_delta"
		}
		if err := g.sessions[id].session.Store.Append(id, sessions.Record{Type: recordType, Content: content}); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err := g.store.Load(id)
	if err != nil {
		t.Fatal(err)
	}
	g.sessions[id].session.Agent.History = loaded.Messages
	g.sessions[id].state = append([]agent.Message(nil), loaded.Messages...)
}
func collectCompaction(t *testing.T, h CompactionHandle) ([]agent.Event, agent.Result) {
	t.Helper()
	var events []agent.Event
	for ev := range h.Events {
		events = append(events, ev)
	}
	select {
	case result := <-h.Result:
		return events, result
	case <-time.After(3 * time.Second):
		t.Fatal("compaction result timed out")
		return events, agent.Result{}
	}
}
func TestGatewayCompactionSuccessEventsSnapshotAndSessionIsolation(t *testing.T) {
	g, dir := testGateway(t)
	a, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := g.Create(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	historyForCompaction(t, g, a.Session.ID)
	historyForCompaction(t, g, b.Session.ID)
	compacted := []agent.Message{{Role: "system", Content: "summary"}, {Role: "user", Content: "u3"}, {Role: "assistant", Content: "a3"}}
	g.sessions[a.Session.ID].session.Agent.Compactor = &gateCompactor{result: agent.CompactionResult{Summary: "summary", Context: compacted, Removed: 4}}
	sub, err := g.Subscribe(a.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	h, err := g.Compact(context.Background(), a.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	events, result := collectCompaction(t, h)
	if result.Err != nil || result.Text != "summary" {
		t.Fatalf("result=%+v", result)
	}
	if len(events) < 3 || events[0].Type != agent.EventStarted || events[len(events)-1].Type != agent.EventCompleted {
		t.Fatalf("event order=%+v", events)
	}
	var compactUsage *ContextUsage
	for _, event := range events {
		if event.Type == agent.EventContextCompacted {
			if event.ContextUsage == nil {
				t.Fatal("missing context usage")
			}
			compactUsage = event.ContextUsage
		}
	}
	if compactUsage == nil {
		t.Fatal("compacted context event missing synchronized context usage")
	}
	stored, err := g.store.Load(a.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Messages) != len(compacted) || stored.Metadata.ID != a.Session.ID {
		t.Fatalf("compacted store=%+v", stored)
	}
	snap, err := g.Subscribe(a.Session.ID, ^uint64(0))
	if err != nil {
		t.Fatal(err)
	}
	defer snap.Close()
	if len(snap.Snapshot.Messages) != len(compacted) || snap.Snapshot.Messages[0].Content != "summary" {
		t.Fatalf("snapshot context=%+v", snap.Snapshot.Messages)
	}
	if snap.Snapshot.ContextUsage.WindowTokens != eContextWindow(g, a.Session.ID) {
		t.Fatalf("context usage snapshot=%+v", snap.Snapshot.ContextUsage)
	}

	if *compactUsage != snap.Snapshot.ContextUsage {
		t.Fatalf("event usage=%+v, snapshot usage=%+v",
			*compactUsage, snap.Snapshot.ContextUsage)
	}

	var sequence uint64
	timeout := time.After(3 * time.Second)
	for sequence == 0 {
		select {
		case update, ok := <-sub.Events:
			if !ok {
				t.Fatal("subscription closed unexpectedly")
			}
			if update.Event.Type == agent.EventContextCompacted {
				if update.Event.ContextUsage == nil ||
					*update.Event.ContextUsage != *compactUsage {
					t.Fatal("live context usage mismatch")
				}
				sequence = update.Sequence
			}
		case <-timeout:
			t.Fatal("compaction subscription event missing")
		}
	}

	replay, err := g.Subscribe(a.Session.ID, sequence-1)
	if err != nil {
		t.Fatal(err)
	}
	defer replay.Close()

	var replayFound bool
	for _, update := range replay.Replay {
		if update.Sequence == sequence {
			if update.Event.ContextUsage == nil ||
				*update.Event.ContextUsage != *compactUsage {
				t.Fatal("replayed context usage mismatch")
			}
			replayFound = true
		}
	}
	if !replayFound {
		t.Fatal("compaction event missing from replay")
	}

	other, _ := g.store.Load(b.Session.ID)
	if len(other.Messages) != 6 {
		t.Fatalf("other session modified: %+v", other.Messages)
	}
}
func TestGatewayCompactionFailureAndCancellationKeepSessionUsable(t *testing.T) {
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	historyForCompaction(t, g, s.Session.ID)
	before, _ := g.store.Load(s.Session.ID)
	g.sessions[s.Session.ID].session.Agent.Compactor = &gateCompactor{err: errors.New("provider failed")}
	h, err := g.Compact(context.Background(), s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, result := collectCompaction(t, h)
	if result.Err == nil {
		t.Fatal("failure not returned")
	}
	after, _ := g.store.Load(s.Session.ID)
	if len(after.Messages) != len(before.Messages) {
		t.Fatal("failed compaction altered history")
	}
	entered, release := make(chan struct{}), make(chan struct{})
	g.sessions[s.Session.ID].session.Agent.Compactor = &gateCompactor{entered: entered, release: release}
	h, err = g.Compact(context.Background(), s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	<-entered
	h.Cancel()
	_, result = collectCompaction(t, h)
	if !errors.Is(result.Err, context.Canceled) {
		t.Fatalf("cancel result=%v", result.Err)
	}
	after, _ = g.store.Load(s.Session.ID)
	if len(after.Messages) != len(before.Messages) {
		t.Fatal("cancelled compaction altered history")
	}
	next, err := g.Start(context.Background(), s.Session.ID, "still usable", nil)
	if err != nil {
		t.Fatal(err)
	}
	if await(t, next).Err != nil {
		t.Fatal("session unusable after cancellation")
	}
	close(release)
}
func TestGatewayCompactionBlocksConflictingAdmissions(t *testing.T) {
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	g.sessions[s.Session.ID].session.Agent.Compactor = &gateCompactor{entered: entered, release: release}
	h, err := g.Compact(context.Background(), s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	<-entered
	if _, err = g.Start(context.Background(), s.Session.ID, "conflict", nil); !errors.Is(err, ErrBusy) {
		t.Fatalf("start while compacting=%v", err)
	}
	if err = g.Queue(s.Session.ID, "conflict"); !errors.Is(err, ErrBusy) {
		t.Fatalf("queue while compacting=%v", err)
	}
	if _, err = g.Compact(context.Background(), s.Session.ID); !errors.Is(err, ErrBusy) {
		t.Fatalf("second compact=%v", err)
	}
	close(release)
	_, result := collectCompaction(t, h)
	if result.Err != nil {
		t.Fatal(result.Err)
	}
}

func TestResumeQueueDuringCompactionLeavesQueueStateUnchanged(t *testing.T) {
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	e := g.sessions[s.Session.ID]
	e.mu.Lock()
	e.queuePaused = true
	e.queue.Enqueue("pending")
	e.mu.Unlock()
	entered, release := make(chan struct{}), make(chan struct{})
	e.session.Agent.Compactor = &gateCompactor{entered: entered, release: release}
	h, err := g.Compact(context.Background(), s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	<-entered
	if err = g.ResumeQueue(s.Session.ID); !errors.Is(err, ErrBusy) {
		t.Fatalf("resume during compact=%v", err)
	}
	e.mu.Lock()
	state := e.queueStateLocked()
	e.mu.Unlock()
	if !state.Paused || len(state.Messages) != 1 || state.Messages[0].Text != "pending" {
		t.Fatalf("queue changed: %+v", state)
	}
	close(release)
	_, result := collectCompaction(t, h)
	if result.Err != nil {
		t.Fatal(result.Err)
	}
}

func eContextWindow(g *Gateway, id string) int { r, _ := g.Get(id); return r.Agent.ContextWindow }
func TestGatewayCancelAndCloseWaitForCompaction(t *testing.T) {
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	e := g.sessions[s.Session.ID]
	e.session.Agent.Compactor = &gateCompactor{entered: entered, release: release}
	h, err := g.Compact(context.Background(), s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	<-entered
	if err = g.Cancel(s.Session.ID); err != nil {
		t.Fatal(err)
	}
	_, result := collectCompaction(t, h)
	if !errors.Is(result.Err, context.Canceled) {
		t.Fatalf("cancel result=%v", result.Err)
	}
	close(release)
	entered = make(chan struct{})
	release = make(chan struct{})
	e.session.Agent.Compactor = &gateCompactor{entered: entered, release: release}
	h, err = g.Compact(context.Background(), s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	<-entered
	closed := make(chan error, 1)
	go func() { closed <- g.CloseSession(s.Session.ID) }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("session close did not cancel/wait for compaction")
	}
	_, result = collectCompaction(t, h)
	if result.Err == nil {
		t.Fatal("closing session compaction was not cancelled")
	}
	close(release)
}
