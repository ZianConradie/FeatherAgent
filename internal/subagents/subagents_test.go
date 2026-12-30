package subagents

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/permissions"
	"github.com/featheragent/featheragent/internal/tools"
)

type scriptedProvider struct {
	mu       sync.Mutex
	requests []agent.Request
	release  chan struct{}
	started  chan struct{}
}

type failOnceProvider struct{ calls atomic.Int32 }

func (p *failOnceProvider) Stream(ctx context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out := make(chan agent.StreamEvent, 1)
	errs := make(chan error, 1)
	if p.calls.Add(1) == 1 {
		errs <- errors.New("synthetic provider failure")
	} else {
		out <- agent.StreamEvent{TextDelta: "retry completed", Finish: true}
	}
	close(out)
	close(errs)
	return out, errs
}

func newScriptedProvider() *scriptedProvider {
	return &scriptedProvider{release: make(chan struct{}), started: make(chan struct{}, 8)}
}

func (p *scriptedProvider) Stream(ctx context.Context, request agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.mu.Lock()
	p.requests = append(p.requests, request)
	p.mu.Unlock()
	select {
	case p.started <- struct{}{}:
	default:
	}
	if p.release != nil {
		select {
		case <-p.release:
		case <-ctx.Done():
			errs := make(chan error, 1)
			errs <- ctx.Err()
			close(errs)
			out := make(chan agent.StreamEvent)
			close(out)
			return out, errs
		}
	}
	out := make(chan agent.StreamEvent, 1)
	errs := make(chan error)
	out <- agent.StreamEvent{TextDelta: "completed", Finish: true}
	close(out)
	close(errs)
	return out, errs
}

func (p *scriptedProvider) Requests() []agent.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]agent.Request(nil), p.requests...)
}

func testFactory(t *testing.T, provider *scriptedProvider) Factory {
	return func(profile Profile, id string) (WorkerDeps, error) {
		root := permissions.New(permissions.ModeBypass)
		child := root.Fork()
		return WorkerDeps{
			Runtime:     agent.Runtime{Provider: provider, Registry: mustRegistry(t, &echoTool{})},
			Permissions: child,
		}, nil
	}
}

func mustRegistry(t *testing.T, tools ...agent.Tool) *agent.Registry {
	t.Helper()
	registry, err := agent.NewRegistry(tools...)
	if err != nil {
		t.Fatal(err)
	}
	return registry
}

type echoTool struct{}

func (*echoTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{Name: "echo", Description: "echo", Parameters: json.RawMessage(`{"type":"object"}`)}
}
func (*echoTool) Execute(context.Context, json.RawMessage) (string, error) { return "ok", nil }

func newTestManager(t *testing.T, factory Factory, profiles map[string]Profile, max int) *Manager {
	t.Helper()
	manager := NewManager(Options{Profiles: profiles, Factory: factory, MaxConcurrent: max})
	t.Cleanup(func() { _ = manager.Close() })
	return manager
}

func TestDelegateIsAsynchronousAndParallelContextsAreIndependent(t *testing.T) {
	first := newScriptedProvider()
	second := newScriptedProvider()
	factory := func(profile Profile, id string) (WorkerDeps, error) {
		provider := first
		if profile.Name == "second" {
			provider = second
		}
		return testFactory(t, provider)(profile, id)
	}
	manager := newTestManager(t, factory, map[string]Profile{
		"first":  {Description: "first worker"},
		"second": {Description: "second worker"},
	}, 2)
	firstWorker, err := manager.Delegate("first", "task one", "context one")
	if err != nil {
		t.Fatal(err)
	}
	secondWorker, err := manager.Delegate("second", "task two", "")
	if err != nil {
		t.Fatal(err)
	}
	if firstWorker.ID == secondWorker.ID || firstWorker.Done() || secondWorker.Done() {
		t.Fatal("delegate did not return independent running workers")
	}
	<-first.started
	<-second.started
	close(first.release)
	close(second.release)
	<-firstWorker.done
	<-secondWorker.done
	for _, request := range first.Requests() {
		text := request.Messages[len(request.Messages)-1].Content
		if !strings.Contains(text, "task one") || strings.Contains(text, "task two") {
			t.Fatalf("first worker context = %q", text)
		}
	}
	for _, request := range second.Requests() {
		text := request.Messages[len(request.Messages)-1].Content
		if !strings.Contains(text, "task two") || strings.Contains(text, "task one") {
			t.Fatalf("second worker context = %q", text)
		}
	}
}

func TestRecursiveDelegateIsRejectedAndConcurrencyIsBounded(t *testing.T) {
	factory := func(profile Profile, id string) (WorkerDeps, error) {
		registry := mustRegistry(t, &DelegateTool{Manager: nil}, &echoTool{})
		return WorkerDeps{Runtime: agent.Runtime{Provider: newScriptedProvider(), Registry: registry}}, nil
	}
	manager := newTestManager(t, factory, map[string]Profile{"worker": {Description: "worker"}}, 1)
	if _, err := manager.Delegate("worker", "recursive", ""); err == nil || !strings.Contains(err.Error(), "recursive delegate") {
		t.Fatalf("recursive delegate error = %v", err)
	}

	provider := newScriptedProvider()
	manager = newTestManager(t, testFactory(t, provider), map[string]Profile{"worker": {Description: "worker"}}, 1)
	worker, err := manager.Delegate("worker", "one", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Delegate("worker", "two", ""); err == nil || !strings.Contains(err.Error(), "concurrency limit") {
		t.Fatalf("concurrency error = %v", err)
	}
	worker.Cancel()
	<-worker.done
}

func TestMessagesArriveAtNextRoundAndCompletionReportsAreQueued(t *testing.T) {
	provider := &twoRoundProvider{firstRequest: make(chan struct{}, 1), release: make(chan struct{})}
	manager := newTestManager(t, func(profile Profile, id string) (WorkerDeps, error) {
		return WorkerDeps{
			Runtime:     agent.Runtime{Provider: provider, Registry: mustRegistry(t, &echoTool{})},
			Permissions: permissions.New(permissions.ModeBypass).Fork(),
		}, nil
	}, map[string]Profile{"worker": {Description: "worker"}}, 1)
	worker, err := manager.Delegate("worker", "message test", "")
	if err != nil {
		t.Fatal(err)
	}
	<-provider.firstRequest
	if err := manager.Send("parent", worker.ID, "please check the boundary"); err != nil {
		t.Fatal(err)
	}
	close(provider.release)
	<-worker.done
	requests := provider.Requests()
	if len(requests) < 2 {
		t.Fatalf("provider requests = %d", len(requests))
	}
	found := false
	for _, message := range requests[1].Messages {
		if strings.Contains(message.Content, "please check the boundary") {
			found = true
		}
	}
	if !found {
		t.Fatalf("queued message missing from next round: %+v", requests[1].Messages)
	}
	messages := manager.DrainMessages()
	if len(messages) == 0 || !strings.Contains(messages[len(messages)-1].Content, "completed") {
		t.Fatalf("completion report = %+v", messages)
	}
	if len(manager.DrainMessages()) != 0 {
		t.Fatal("completion report was delivered twice")
	}
	if err := manager.Send("parent", worker.ID, "late"); err == nil {
		t.Fatal("completed worker accepted a message")
	}
}

type twoRoundProvider struct {
	mu           sync.Mutex
	requests     []agent.Request
	firstRequest chan struct{}
	release      chan struct{}
}

func (p *twoRoundProvider) Stream(ctx context.Context, request agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.mu.Lock()
	p.requests = append(p.requests, request)
	first := len(p.requests) == 1
	p.mu.Unlock()
	out := make(chan agent.StreamEvent, 2)
	errs := make(chan error)
	if first {
		p.firstRequest <- struct{}{}
		select {
		case <-p.release:
		case <-ctx.Done():
			errs <- ctx.Err()
			close(errs)
			close(out)
			return out, errs
		}
		call := agent.ToolCall{ID: "echo-1", Name: "echo", Arguments: json.RawMessage(`{}`)}
		out <- agent.StreamEvent{ToolCall: &call, Finish: true}
	} else {
		out <- agent.StreamEvent{TextDelta: "completed", Finish: true}
	}
	close(out)
	close(errs)
	return out, errs
}
func (p *twoRoundProvider) Requests() []agent.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]agent.Request(nil), p.requests...)
}

func TestCancellationReleasesWorker(t *testing.T) {
	provider := newScriptedProvider()
	manager := newTestManager(t, testFactory(t, provider), map[string]Profile{"worker": {Description: "worker"}}, 1)
	worker, err := manager.Delegate("worker", "cancel me", "")
	if err != nil {
		t.Fatal(err)
	}
	<-provider.started
	worker.Cancel()
	select {
	case <-worker.done:
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled worker did not finish")
	}
	if worker.Status() != StatusCancelled {
		t.Fatalf("worker status = %s", worker.Status())
	}
}

func TestProviderFailureReleasesAdmissionAndRetryCompletes(t *testing.T) {
	provider := &failOnceProvider{}
	manager := newTestManager(t, func(Profile, string) (WorkerDeps, error) {
		return WorkerDeps{Runtime: agent.Runtime{Provider: provider, Registry: mustRegistry(t, &echoTool{})}}, nil
	}, map[string]Profile{"worker": {Description: "worker"}}, 1)

	failed, err := manager.Delegate("worker", "fail once", "")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-failed.DoneChan():
	case <-time.After(2 * time.Second):
		t.Fatal("failed provider turn did not finish")
	}
	if failed.Status() != StatusFailed || failed.Result().Err == nil || !strings.Contains(failed.Result().Err.Error(), "synthetic provider failure") {
		t.Fatalf("failed worker status=%s result=%+v", failed.Status(), failed.Result())
	}
	if manager.Active() != 0 {
		t.Fatalf("failed worker retained admission: active=%d", manager.Active())
	}

	retried, err := manager.Delegate("worker", "retry once", "")
	if err != nil {
		t.Fatalf("retry after provider failure: %v", err)
	}
	select {
	case <-retried.DoneChan():
	case <-time.After(2 * time.Second):
		t.Fatal("retry did not finish")
	}
	if retried.Status() != StatusCompleted || !strings.Contains(retried.Result().Text, "retry completed") {
		t.Fatalf("retried worker status=%s result=%+v", retried.Status(), retried.Result())
	}
	if got := manager.DrainMessages(); len(got) != 2 || !strings.Contains(got[0].Content, "synthetic provider failure") || !strings.Contains(got[1].Content, "retry completed") {
		t.Fatalf("parent failure/retry reports=%+v", got)
	}
	removed := manager.ClearFinished()
	if len(removed) != 2 || len(manager.Workers()) != 0 {
		t.Fatalf("finished retention cleanup removed=%v remaining=%d", removed, len(manager.Workers()))
	}
}

type countingBudget struct {
	mu     sync.Mutex
	checks int
	begins int
}

func (b *countingBudget) BeginTurn() {
	b.mu.Lock()
	b.begins++
	b.mu.Unlock()
}
func (b *countingBudget) Check(context.Context) error {
	b.mu.Lock()
	b.checks++
	b.mu.Unlock()
	return nil
}

func TestParallelWorkersShareBudgetWithoutIndependentReset(t *testing.T) {
	first, second := newScriptedProvider(), newScriptedProvider()
	factory := func(profile Profile, id string) (WorkerDeps, error) {
		provider := first
		if profile.Name == "second" {
			provider = second
		}
		return testFactory(t, provider)(profile, id)
	}
	budget := &countingBudget{}
	manager := NewManager(Options{
		Profiles: map[string]Profile{"first": {Description: "first"}, "second": {Description: "second"}},
		Factory:  factory, MaxConcurrent: 2, Budget: budget,
	})
	t.Cleanup(func() { _ = manager.Close() })
	one, err := manager.Delegate("first", "one", "")
	if err != nil {
		t.Fatal(err)
	}
	two, err := manager.Delegate("second", "two", "")
	if err != nil {
		t.Fatal(err)
	}
	close(first.release)
	close(second.release)
	<-one.done
	<-two.done
	budget.mu.Lock()
	defer budget.mu.Unlock()
	if budget.begins != 0 {
		t.Fatalf("workers reset the shared budget %d times", budget.begins)
	}
	if budget.checks < 2 {
		t.Fatalf("workers bypassed the shared budget: %d checks", budget.checks)
	}
}

func TestTodoOwnershipUsesIndependentFiles(t *testing.T) {
	root := t.TempDir()
	parent, err := tools.NewTodoToolFor(root, "session-a")
	if err != nil {
		t.Fatal(err)
	}
	one, err := tools.NewTodoToolFor(root, "session-a-agent-1")
	if err != nil {
		t.Fatal(err)
	}
	two, err := tools.NewTodoToolFor(root, "session-a-agent-2")
	if err != nil {
		t.Fatal(err)
	}
	if one.Path == two.Path || parent.Path == one.Path || parent.Path == two.Path {
		t.Fatalf("todo paths are shared: parent=%s one=%s two=%s", parent.Path, one.Path, two.Path)
	}
	if _, err := one.Execute(context.Background(), json.RawMessage(`{"todos":[{"content":"one","status":"pending"}]}`)); err != nil {
		t.Fatal(err)
	}
	if got := two.Snapshot(); len(got.Items) != 0 {
		t.Fatalf("second agent saw another agent's todo: %+v", got)
	}
	if got := parent.Snapshot(); len(got.Items) != 0 {
		t.Fatalf("parent saw a subagent's todo: %+v", got)
	}
}

func TestActiveAssignmentsAreStableAndVisibleToLaterDelegation(t *testing.T) {
	provider := newScriptedProvider()
	manager := newTestManager(t, testFactory(t, provider), map[string]Profile{"worker": {Description: "worker"}}, 2)
	first, err := manager.Delegate("worker", "inspect parser errors", "")
	if err != nil {
		t.Fatal(err)
	}
	<-provider.started
	assignments := manager.ActiveAssignments()
	if len(assignments) != 1 || !strings.Contains(assignments[0], first.ID) || !strings.Contains(assignments[0], "inspect parser errors") {
		t.Fatalf("active assignments=%v", assignments)
	}
	secondContext := "Other active assignments (coordinate ownership; do not duplicate unless independent review is intended):\\n" + strings.Join(assignments, "\\n")
	second, err := manager.Delegate("worker", "implement parser errors", secondContext)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(second.Context, first.ID) || !strings.Contains(second.Context, "inspect parser errors") {
		t.Fatalf("delegated coordination context=%q", second.Context)
	}
	first.Cancel()
	second.Cancel()
	<-first.DoneChan()
	<-second.DoneChan()
}

func TestAdmissionReservationBlocksConcurrentDelegateAndReleases(t *testing.T) {
	entered, releaseFactory := make(chan struct{}, 2), make(chan struct{}, 2)
	manager := NewManager(Options{Profiles: map[string]Profile{"worker": {Description: "worker"}}, MaxConcurrent: 2, Factory: func(Profile, string) (WorkerDeps, error) {
		entered <- struct{}{}
		<-releaseFactory
		return WorkerDeps{Runtime: agent.Runtime{Provider: newScriptedProvider()}}, nil
	}})
	delegated := make(chan error, 1)
	go func() { _, err := manager.Delegate("worker", "constructing", ""); delegated <- err }()
	<-entered
	if _, ok := manager.ReserveAdmission(); ok {
		t.Fatal("reserved while worker factory was in progress")
	}
	releaseFactory <- struct{}{}
	if err := <-delegated; err != nil {
		t.Fatal(err)
	}
	worker := manager.Workers()[0]
	worker.Cancel()
	<-worker.DoneChan()
	reservation, ok := manager.ReserveAdmission()
	if !ok {
		t.Fatal("failed to reserve idle manager")
	}
	if _, err := manager.Delegate("worker", "blocked", ""); err == nil || !strings.Contains(err.Error(), "admission is reserved") {
		t.Fatalf("delegate error=%v", err)
	}
	reservation()
	reservation()
	enteredAgain := make(chan struct{}, 1)
	go func() {
		_, err := manager.Delegate("worker", "after release", "")
		if err != nil {
			enteredAgain <- struct{}{}
			return
		}
		enteredAgain <- struct{}{}
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("released admission did not permit factory")
	}
	releaseFactory <- struct{}{}
	<-enteredAgain
	manager.CancelAll()
	_ = manager.Close()
}

func TestAdmissionReservationConstructionFailureAndShutdown(t *testing.T) {
	manager := NewManager(Options{Profiles: map[string]Profile{"worker": {Description: "worker"}}, Factory: func(Profile, string) (WorkerDeps, error) { return WorkerDeps{}, errors.New("factory failed") }})
	if _, err := manager.Delegate("worker", "fails", ""); err == nil {
		t.Fatal("expected factory error")
	}
	if manager.Active() != 0 {
		t.Fatalf("failed construction leaked active count: %d", manager.Active())
	}
	release, ok := manager.ReserveAdmission()
	if !ok {
		t.Fatal("reservation failed after construction error")
	}
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
	if _, ok := manager.ReserveAdmission(); ok {
		t.Fatal("reserved closed manager")
	}
	release()
}

func TestCloseRacingDelegateFactoryReleasesReservedConcurrency(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	manager := NewManager(Options{Profiles: map[string]Profile{"worker": {Description: "worker"}}, MaxConcurrent: 1, Factory: func(Profile, string) (WorkerDeps, error) {
		close(entered)
		<-release
		return WorkerDeps{Runtime: agent.Runtime{Provider: newScriptedProvider()}}, nil
	}})
	done := make(chan error, 1)
	go func() { _, err := manager.Delegate("worker", "task", ""); done <- err }()
	<-entered
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err == nil || !strings.Contains(err.Error(), "manager is closed") {
		t.Fatalf("delegate error=%v", err)
	}
	if got := manager.Active(); got != 0 {
		t.Fatalf("reserved active count leaked: %d", got)
	}
	if workers := manager.Workers(); len(workers) != 0 {
		t.Fatalf("closed manager retained workers: %d", len(workers))
	}
}
