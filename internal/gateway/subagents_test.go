package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/permissions"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/subagents"
)

type subagentTestProvider struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (p *subagentTestProvider) Stream(ctx context.Context, r agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.once.Do(func() { close(p.started) })
	ev := make(chan agent.StreamEvent, 2)
	errc := make(chan error, 1)
	go func() {
		defer close(ev)
		defer close(errc)
		select {
		case <-p.release:
			ev <- agent.StreamEvent{TextDelta: "child output"}
			ev <- agent.StreamEvent{Finish: true}
		case <-ctx.Done():
			errc <- ctx.Err()
		}
	}()
	return ev, errc
}
func makeTestWorkerManager(p *subagentTestProvider) *subagents.Manager {
	return subagents.NewManager(subagents.Options{Profiles: map[string]subagents.Profile{"review": {Name: "review", Model: "mock"}}, MaxConcurrent: 2, Factory: func(_ subagents.Profile, _ string) (subagents.WorkerDeps, error) {
		return subagents.WorkerDeps{Runtime: agent.Runtime{Provider: p, Model: "mock"}, Permissions: permissions.New(permissions.ModePlan)}, nil
	}})
}
func installTestManager(g *Gateway, s *sessions.Runtime, m *subagents.Manager) {
	e := g.sessions[s.Session.ID]
	s.Subagents = m
	g.attachSubagents(e, m)
}

func TestGatewaySubagentInspectionEventsReconnectAndIsolation(t *testing.T) {
	g, dir := testGateway(t)
	s1, _ := g.Create(context.Background(), dir)
	dir2 := t.TempDir()
	s2, _ := g.Create(context.Background(), dir2)
	p := &subagentTestProvider{started: make(chan struct{}), release: make(chan struct{})}
	manager := makeTestWorkerManager(p)
	installTestManager(g, s1, manager)
	sub, err := g.Subscribe(s1.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	w, err := manager.Delegate("review", "inspect parser", "context")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.started:
	case <-time.After(time.Second):
		t.Fatal("worker did not start")
	}
	info, err := g.GetSubagent(s1.Session.ID, w.ID)
	if err != nil || info.Task != "inspect parser" || info.Status != SubagentStatus(subagents.StatusRunning) {
		t.Fatalf("inspection %+v %v", info, err)
	}
	if _, err := g.GetSubagent(s2.Session.ID, w.ID); !errors.Is(err, ErrSubagentNotFound) {
		t.Fatalf("cross-session access: %v", err)
	}
	close(p.release)
	select {
	case ev := <-sub.Events:
		if ev.Event.Type != agent.EventSubagent {
			t.Fatalf("event type %s", ev.Event.Type)
		}
		var envelope struct {
			AgentID string      `json:"agent_id"`
			Event   agent.Event `json:"event"`
		}
		if err := json.Unmarshal(ev.Event.Data, &envelope); err != nil {
			t.Fatalf("serialized subagent event %s: %v", ev.Event.Data, err)
		}
		if envelope.AgentID != w.ID {
			t.Fatalf("subagent identity %q want %q", envelope.AgentID, w.ID)
		}
	case <-time.After(time.Second):
		t.Fatal("child event not delivered")
	}
	<-w.DoneChan()
	sub.Close()
	reconnected, err := g.Subscribe(s1.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer reconnected.Close()
	found := false
	for _, snapshot := range reconnected.Snapshot.Subagents {
		if snapshot.ID == w.ID && snapshot.Status == SubagentStatus(subagents.StatusCompleted) {
			found = true
		}
	}
	if !found {
		t.Fatalf("subagent missing from reconnect snapshot: %+v", reconnected.Snapshot.Subagents)
	}
	got, err := g.GetSubagent(s1.Session.ID, w.ID)
	if err != nil || got.Result == "" {
		t.Fatalf("completed subagent %+v %v", got, err)
	}
}
func TestGatewayConcurrentSubagentsMessageSteerAndCancel(t *testing.T) {
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	other, _ := g.Create(context.Background(), t.TempDir())
	p := &subagentTestProvider{started: make(chan struct{}), release: make(chan struct{})}
	manager := makeTestWorkerManager(p)
	installTestManager(g, s, manager)
	w1, err := manager.Delegate("review", "first", "")
	if err != nil {
		t.Fatal(err)
	}
	w2, err := manager.Delegate("review", "second", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = g.MessageSubagent(s.Session.ID, w1.ID, "check this"); !errors.Is(err, ErrSubagentDirectControl) {
		t.Fatalf("direct message must be rejected, got %v", err)
	}
	if err = g.SteerSubagent(s.Session.ID, w2.ID, "focus tests"); !errors.Is(err, ErrSubagentDirectControl) {
		t.Fatalf("direct steer must be rejected, got %v", err)
	}
	if err = g.CancelSubagent(s.Session.ID, w1.ID); !errors.Is(err, ErrSubagentDirectControl) {
		t.Fatalf("direct cancel must be rejected, got %v", err)
	}
	if w1.Status() == subagents.StatusCancelled {
		t.Fatalf("rejected direct cancel must not cancel worker: %s", w1.Status())
	}
	if err = g.CancelSubagent(s.Session.ID, w2.ID); !errors.Is(err, ErrSubagentDirectControl) {
		t.Fatalf("direct cancel must be rejected, got %v", err)
	}
	if w2.Status() == subagents.StatusCancelled {
		t.Fatalf("rejected direct cancel must not cancel second worker: %s", w2.Status())
	}
	close(p.release)
	select {
	case <-w1.DoneChan():
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not finish after release")
	}
	select {
	case <-w2.DoneChan():
	case <-time.After(2 * time.Second):
		t.Fatal("second worker did not finish after release")
	}
	if err = g.MessageSubagent(other.Session.ID, w2.ID, "x"); !errors.Is(err, ErrSubagentDirectControl) {
		t.Fatalf("other session direct message must be rejected, got %v", err)
	}
}

func TestParentAgentSubagentControlRemainsFunctional(t *testing.T) {
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	p := &subagentTestProvider{started: make(chan struct{}), release: make(chan struct{})}
	manager := makeTestWorkerManager(p)
	installTestManager(g, s, manager)
	w1, err := manager.Delegate("review", "first", "")
	if err != nil {
		t.Fatal(err)
	}
	w2, err := manager.Delegate("review", "second", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Send("parent", w1.ID, "check the boundary"); err != nil {
		t.Fatalf("parent message failed: %v", err)
	}
	if !w1.Steer("focus tests") {
		t.Fatal("parent steering failed")
	}
	if info, err := g.GetSubagent(s.Session.ID, w1.ID); err != nil || info.Status != SubagentStatus(subagents.StatusRunning) {
		t.Fatalf("observation while parent-managed = %+v err=%v", info, err)
	}
	if err := g.MessageSubagent(s.Session.ID, w1.ID, "direct"); !errors.Is(err, ErrSubagentDirectControl) {
		t.Fatalf("direct message rejection = %v", err)
	}
	if err := manager.Cancel(w1.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-w1.DoneChan():
	case <-time.After(2 * time.Second):
		t.Fatal("parent cancel did not stop first worker")
	}
	if w2.Done() {
		t.Fatal("parent cancel stopped unrelated worker")
	}
	manager.CancelAll()
	select {
	case <-w2.DoneChan():
	case <-time.After(2 * time.Second):
		t.Fatal("session-wide cancellation did not stop second worker")
	}
}

func TestPersistedSubagentInspectionAfterResume(t *testing.T) {
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	p := &subagentTestProvider{started: make(chan struct{}), release: make(chan struct{})}
	m := makeTestWorkerManager(p)
	installTestManager(g, s, m)
	w, err := m.Delegate("review", "persisted task", "")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.started:
	case <-time.After(time.Second):
		t.Fatal("worker did not start")
	}
	close(p.release)
	<-w.DoneChan()
	id := s.Session.ID
	if err = g.CloseSession(id); err != nil {
		t.Fatal(err)
	}
	resumed, err := g.Resume(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	xs, err := g.ListSubagents(id)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, x := range xs {
		if x.ID == w.ID && x.Task == "persisted task" && x.Status == SubagentStatus(subagents.StatusCompleted) {
			found = true
			if len(x.History) == 0 {
				t.Fatal("persisted events were not restored")
			}
		}
	}
	if !found {
		t.Fatalf("restored subagent missing: %+v", xs)
	}
	_ = resumed
}
