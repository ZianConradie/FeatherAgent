package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/sessions"
)

func TestConfigSessionOverridesAndIsolation(t *testing.T) {
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(t.TempDir(), "home"))
	g, dir := testGateway(t)
	a, _ := g.Create(context.Background(), dir)
	b, _ := g.Create(context.Background(), dir)
	model := "session-model"
	effort := "high"
	mode := "plan"
	sub, err := g.Subscribe(a.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	other, err := g.Subscribe(b.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if e := g.UpdateConfig(context.Background(), a.Session.ID, ConfigUpdate{Scope: ConfigSession, SessionModel: &model, SessionEffort: &effort, SessionPermission: &mode}); e != nil {
		t.Fatal(e)
	}
	av, e := g.Config(a.Session.ID, ConfigSession)
	if e != nil {
		t.Fatal(e)
	}
	bv, e := g.Config(b.Session.ID, ConfigSession)
	if e != nil {
		t.Fatal(e)
	}
	if av.SessionModel != model || av.SessionEffort != effort || av.SessionPermission != mode {
		t.Fatalf("override not applied: %+v", av)
	}
	select {
	case ev := <-sub.Events:
		if ev.Event.Type != "config.changed" {
			t.Fatalf("event type=%s", ev.Event.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("session override update was not broadcast")
	}
	select {
	case ev := <-other.Events:
		t.Fatalf("session override leaked to other client: %+v", ev)
	default:
	}
	if bv.SessionModel == model || bv.SessionPermission == mode {
		t.Fatalf("session leaked: %+v", bv)
	}
}
func TestConfigRejectsUpdateDuringActiveTurn(t *testing.T) {
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(t.TempDir(), "home"))
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	hold := make(chan string)
	h, e := g.Start(context.Background(), s.Session.ID, "blocked", hold)
	if e != nil {
		t.Fatal(e)
	}
	v := 12
	e = g.UpdateConfig(context.Background(), s.Session.ID, ConfigUpdate{Scope: ConfigProject, Patch: config.ManagedPatch{MaxPanes: &v}})
	if !errors.Is(e, ErrConfigBusy) {
		t.Fatalf("got %v", e)
	}
	if !strings.Contains(e.Error(), s.Session.ID) {
		t.Fatalf("busy error did not identify the blocking session: %v", e)
	}
	_ = g.Cancel(s.Session.ID)
	for range h.Events {
	}
	select {
	case <-h.Result:
	case <-time.After(time.Second):
		t.Fatal("turn stuck")
	}
	// A completed cancellation must release the project-wide config guard.
	if err := g.UpdateConfig(context.Background(), s.Session.ID, ConfigUpdate{Scope: ConfigProject, Patch: config.ManagedPatch{MaxPanes: &v}}); err != nil {
		t.Fatalf("configuration remained blocked after turn cancellation: %v", err)
	}
}

func TestConfigWaitsForTerminalTurnFinalization(t *testing.T) {
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(t.TempDir(), "home"))
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	entry := g.sessions[s.Session.ID]
	active := &turn{id: "finishing-turn", done: make(chan struct{})}
	entry.mu.Lock()
	entry.active = active
	entry.mu.Unlock()

	entry.publish(active.id, agent.Event{Type: agent.EventCompleted, Text: "done"}, g.replayLimit)
	entry.mu.Lock()
	finishing := entry.active == active && active.finishing
	entry.mu.Unlock()
	if !finishing {
		t.Fatal("terminal event did not mark the active turn as finalizing")
	}

	maxPanes := 2
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	err = g.UpdateConfig(ctx, s.Session.ID, ConfigUpdate{Scope: ConfigProject, Patch: config.ManagedPatch{MaxPanes: &maxPanes}})
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("config update did not wait for terminal cleanup, error=%v", err)
	}

	entry.mu.Lock()
	entry.active = nil
	entry.mu.Unlock()
	close(active.done)
	if err := g.UpdateConfig(context.Background(), s.Session.ID, ConfigUpdate{Scope: ConfigProject, Patch: config.ManagedPatch{MaxPanes: &maxPanes}}); err != nil {
		t.Fatalf("config update after terminal cleanup: %v", err)
	}
}

func TestProjectConfigWaitsForFinishingSiblingTurn(t *testing.T) {
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(t.TempDir(), "home"))
	g, dir := testGateway(t)
	activeSession, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	updateSession, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	entry := g.sessions[activeSession.Session.ID]
	active := &turn{id: "finishing-sibling-turn", done: make(chan struct{})}
	entry.mu.Lock()
	entry.active = active
	entry.mu.Unlock()
	entry.publish(active.id, agent.Event{Type: agent.EventCompleted, Text: "done"}, g.replayLimit)

	maxPanes := 2
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	err = g.UpdateConfig(ctx, updateSession.Session.ID, ConfigUpdate{Scope: ConfigProject, Patch: config.ManagedPatch{MaxPanes: &maxPanes}})
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("project config did not wait for finishing sibling, error=%v", err)
	}

	entry.mu.Lock()
	entry.active = nil
	entry.mu.Unlock()
	close(active.done)
	if err := g.UpdateConfig(context.Background(), updateSession.Session.ID, ConfigUpdate{Scope: ConfigProject, Patch: config.ManagedPatch{MaxPanes: &maxPanes}}); err != nil {
		t.Fatalf("project config after sibling cleanup: %v", err)
	}
}

func TestConfigTransactionSerializesTurnAdmission(t *testing.T) {
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(t.TempDir(), "home"))
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}

	g.configMu.Lock()
	started := make(chan struct{})
	startedTurn := make(chan Handle, 1)
	startErr := make(chan error, 1)
	createdSession := make(chan *sessions.Runtime, 1)
	createErr := make(chan error, 1)
	go func() {
		close(started)
		h, err := g.Start(context.Background(), s.Session.ID, "after config transaction", nil)
		if err != nil {
			startErr <- err
			return
		}
		startedTurn <- h
	}()
	go func() {
		session, err := g.Create(context.Background(), dir)
		if err != nil {
			createErr <- err
			return
		}
		createdSession <- session
	}()
	<-started
	select {
	case h := <-startedTurn:
		g.configMu.Unlock()
		_ = g.Cancel(s.Session.ID)
		for range h.Events {
		}
		t.Fatal("turn was admitted while the configuration transaction lock was held")
	case err := <-startErr:
		g.configMu.Unlock()
		t.Fatalf("turn admission failed before the configuration transaction ended: %v", err)
	case session := <-createdSession:
		g.configMu.Unlock()
		t.Fatalf("session %s was created while the configuration transaction lock was held", session.Session.ID)
	case err := <-createErr:
		g.configMu.Unlock()
		t.Fatalf("session creation failed before the configuration transaction ended: %v", err)
	case <-time.After(25 * time.Millisecond):
	}
	g.configMu.Unlock()
	select {
	case h := <-startedTurn:
		for range h.Events {
		}
		select {
		case <-h.Result:
		case <-time.After(time.Second):
			t.Fatal("turn did not finish after config transaction")
		}
	case err := <-startErr:
		t.Fatalf("turn admission after config transaction: %v", err)
	case <-time.After(time.Second):
		t.Fatal("turn admission did not resume after config transaction")
	}
	select {
	case session := <-createdSession:
		if session == nil || session.Session.ID == s.Session.ID {
			t.Fatalf("new session was not created after config transaction: %+v", session)
		}
	case err := <-createErr:
		t.Fatalf("session creation after config transaction: %v", err)
	case <-time.After(time.Second):
		t.Fatal("session creation did not resume after config transaction")
	}
}

func TestConfigSharedUpdateBroadcastAndPersists(t *testing.T) {
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(t.TempDir(), "home"))
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	sub, e := g.Subscribe(s.Session.ID, 0)
	if e != nil {
		t.Fatal(e)
	}
	defer sub.Close()
	v := 10
	if e = g.UpdateConfig(context.Background(), s.Session.ID, ConfigUpdate{Scope: ConfigProject, Patch: config.ManagedPatch{MaxPanes: &v}}); e != nil {
		t.Fatal(e)
	}
	select {
	case ev := <-sub.Events:
		if ev.Event.Type != "config.changed" {
			t.Fatalf("event type %s", ev.Event.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("config change not broadcast")
	}
	view, e := g.Config(s.Session.ID, ConfigProject)
	if e != nil || view.MaxPanes != v {
		t.Fatalf("view %+v error %v", view, e)
	}
	contents, e := os.ReadFile(filepath.Join(dir, ".featheragent", "config.yaml"))
	if e != nil || len(contents) == 0 {
		t.Fatalf("persisted file %q %v", contents, e)
	}
}
func TestSharedPermissionConfigIsPersistedButNotAppliedToLiveRuntime(t *testing.T) {
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(t.TempDir(), "home"))
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	before, err := g.Config(s.Session.ID, ConfigSession)
	if err != nil {
		t.Fatal(err)
	}
	mode := "plan"
	if err := g.UpdateConfig(context.Background(), s.Session.ID, ConfigUpdate{Scope: ConfigProject, Patch: config.ManagedPatch{Permissions: &config.Permissions{Mode: mode}}}); err != nil {
		t.Fatal(err)
	}
	persisted, err := config.ReadManaged(dir, ConfigProject)
	if err != nil {
		t.Fatal(err)
	}
	if persisted.Permissions.Mode != mode {
		t.Fatalf("persisted permission mode = %q, want %q", persisted.Permissions.Mode, mode)
	}
	after, err := g.Config(s.Session.ID, ConfigSession)
	if err != nil {
		t.Fatal(err)
	}
	if after.SessionPermission != before.SessionPermission {
		t.Fatalf("live permission mode changed unexpectedly: before=%q after=%q", before.SessionPermission, after.SessionPermission)
	}
}

func TestConfigRejectsInvalidModeAndEffort(t *testing.T) {
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(t.TempDir(), "home"))
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	bad := "root"
	if e := g.UpdateConfig(context.Background(), s.Session.ID, ConfigUpdate{Scope: ConfigSession, SessionPermission: &bad}); e == nil {
		t.Fatal("unsafe mode accepted")
	}
	bad = "unbounded"
	if e := g.UpdateConfig(context.Background(), s.Session.ID, ConfigUpdate{Scope: ConfigSession, SessionEffort: &bad}); e == nil {
		t.Fatal("invalid effort accepted")
	}
}
func TestConfigSettingsValidationAndOtherSessionIsolation(t *testing.T) {
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(t.TempDir(), "home"))
	g, dir := testGateway(t)
	a, _ := g.Create(context.Background(), dir)
	b, _ := g.Create(context.Background(), dir)
	v := 33
	e := g.UpdateConfig(context.Background(), a.Session.ID, ConfigUpdate{Scope: ConfigProject, Patch: config.ManagedPatch{MaxPanes: &v}})
	if e == nil {
		t.Fatal("invalid panes accepted")
	}
	bv, e := g.Config(b.Session.ID, ConfigProject)
	if e != nil || bv.MaxPanes != 0 {
		t.Fatalf("invalid shared change leaked: %+v %v", bv, e)
	}
}

func TestConfigPropagationProjectGlobalAndSnapshots(t *testing.T) {
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(t.TempDir(), "home"))
	g, dir1 := testGateway(t)
	dir2 := filepath.Join(filepath.Dir(dir1), "project-two")
	if err := os.MkdirAll(dir2, 0700); err != nil {
		t.Fatal(err)
	}
	dir3 := filepath.Join(filepath.Dir(dir1), "project-three")
	if err := os.MkdirAll(dir3, 0700); err != nil {
		t.Fatal(err)
	}
	a, _ := g.Create(context.Background(), dir1)
	a2, _ := g.Create(context.Background(), dir1)
	b, _ := g.Create(context.Background(), dir2)
	c, _ := g.Create(context.Background(), dir3)
	subscribe := func(id string) *Subscription {
		s, e := g.Subscribe(id, 0)
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	sa, sa2, sb, sc := subscribe(a.Session.ID), subscribe(a2.Session.ID), subscribe(b.Session.ID), subscribe(c.Session.ID)
	defer sa.Close()
	defer sa2.Close()
	defer sb.Close()
	defer sc.Close()
	max := 7
	if err := g.UpdateConfig(context.Background(), a.Session.ID, ConfigUpdate{Scope: ConfigProject, Patch: config.ManagedPatch{MaxPanes: &max}}); err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]*Subscription{"a": sa, "a2": sa2} {
		select {
		case ev := <-s.Events:
			if ev.Event.Type != "config.changed" {
				t.Fatalf("%s event %s", name, ev.Event.Type)
			}
		case <-time.After(time.Second):
			t.Fatalf("%s missed project config event", name)
		}
	}
	select {
	case <-sb.Events:
		t.Fatal("other project received project change")
	default:
	}
	select {
	case <-sc.Events:
		t.Fatal("third project received project change")
	default:
	}
	snap, err := g.Subscribe(a.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Snapshot.Configuration == nil || snap.Snapshot.Configuration.MaxPanes != max {
		t.Fatalf("snapshot config: %+v", snap.Snapshot.Configuration)
	}
	snap.Close()
	cost := 1.25
	if err := g.UpdateConfig(context.Background(), b.Session.ID, ConfigUpdate{Scope: ConfigGlobal, Patch: config.ManagedPatch{Budget: &config.Budget{MaxCostUSD: cost}}}); err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]*Subscription{"a": sa, "a2": sa2, "b": sb, "c": sc} {
		select {
		case ev := <-s.Events:
			if ev.Event.Type != "config.changed" {
				t.Fatalf("%s event %s", name, ev.Event.Type)
			}
		case <-time.After(time.Second):
			t.Fatalf("%s missed global config event", name)
		}
	}
	for name, id := range map[string]string{"a": a.Session.ID, "b": b.Session.ID, "c": c.Session.ID} {
		v, err := g.Config(id, ConfigProject)
		if err != nil || v.Budget.MaxCostUSD != cost {
			t.Fatalf("%s effective global config: %+v %v", name, v, err)
		}
	}
	mode := "plan"
	if err := g.UpdateConfig(context.Background(), a.Session.ID, ConfigUpdate{Scope: ConfigSession, SessionPermission: &mode}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-sa.Events:
	case <-time.After(time.Second):
		t.Fatal("session change missing")
	}
	select {
	case <-sa2.Events:
		t.Fatal("session config event leaked to sibling session")
	default:
	}
	select {
	case <-sb.Events:
		t.Fatal("session config event leaked to other project")
	default:
	}
	latest, err := g.Subscribe(a.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer latest.Close()
	if latest.Snapshot.Configuration == nil || latest.Snapshot.Configuration.SessionPermission != mode || latest.Snapshot.Configuration.Budget.MaxCostUSD != cost {
		t.Fatalf("reconnect effective config: %+v", latest.Snapshot.Configuration)
	}
}

func TestConfigViewExposesLayerAndEffectiveValuesAndBroadcasts(t *testing.T) {
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(t.TempDir(), "home"))
	g, dir := testGateway(t)
	a, _ := g.Create(context.Background(), dir)
	b, _ := g.Create(context.Background(), dir)
	global := config.Context{WindowTokens: 81000}
	project := config.Context{WindowTokens: 42000}
	falseValue := false
	zero := 0
	if err := config.UpdateManaged(dir, config.ScopeGlobal, config.ManagedPatch{Context: &global, RTK: &config.RTK{Enabled: &falseValue}, SubagentConcurrency: ptrInt(5)}); err != nil {
		t.Fatal(err)
	}
	if err := config.UpdateManaged(dir, config.ScopeProject, config.ManagedPatch{Context: &project, RTK: &config.RTK{Enabled: &falseValue}, SubagentConcurrency: &zero}); err != nil {
		t.Fatal(err)
	}
	view, err := g.Config(a.Session.ID, ConfigProject)
	if err != nil {
		t.Fatal(err)
	}
	if view.Context.WindowTokens != 42000 || view.Layer.Context.WindowTokens != 42000 || !view.Layer.Presence["context"] || view.Layer.RTK.Enabled == nil || *view.Layer.RTK.Enabled || view.Layer.SubagentConcurrency != 0 || !view.Layer.Presence["subagent_concurrency"] {
		t.Fatalf("project view: %+v", view)
	}
	globalView, err := g.Config(a.Session.ID, ConfigGlobal)
	if err != nil {
		t.Fatal(err)
	}
	if globalView.Context.WindowTokens != 42000 || globalView.Layer.Context.WindowTokens != 81000 {
		t.Fatalf("effective/global layer mismatch: %+v", globalView)
	}
	sub, err := g.Subscribe(a.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	other, err := g.Subscribe(b.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	updated := config.Context{WindowTokens: 50000}
	if err := g.UpdateConfig(context.Background(), a.Session.ID, ConfigUpdate{Scope: ConfigGlobal, Patch: config.ManagedPatch{Context: &updated}}); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-sub.Events:
		if ev.Event.Type != "config.changed" {
			t.Fatalf("event %s", ev.Event.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("config notification missing")
	}
	select {
	case ev := <-other.Events:
		if ev.Event.Type != "config.changed" {
			t.Fatalf("unexpected event %s", ev.Event.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("same-project client missed global config change")
	}
	got, err := g.Config(b.Session.ID, ConfigProject)
	if err != nil {
		t.Fatal(err)
	}
	if got.Context.WindowTokens != 42000 {
		t.Fatalf("project isolation/inheritance lost: %+v", got)
	}
}
func ptrInt(v int) *int { return &v }

func TestLiveCreateRejectsMissingMainProfileWithoutPersistingFailedSession(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "config"))
	store := sessions.NewStore(filepath.Join(root, "sessions"))
	g, err := New(Options{Store: store, Live: true})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Shutdown()
	if _, err := g.Create(context.Background(), project); err == nil || !strings.Contains(err.Error(), "models.main") {
		t.Fatalf("missing profile error = %v", err)
	}
	listed, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 0 {
		t.Fatalf("failed first-run session was persisted: %+v", listed)
	}
}

func TestCancelActiveTurnClearsExecutionAndAllowsConfigSave(t *testing.T) {
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(t.TempDir(), "home"))
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 1)
	seen := make(chan string, 1)
	release := make(chan struct{})
	defer close(release)
	s.Agent.Provider = cancelGateProvider{started: started, seen: seen, release: release}
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	h, err := g.Start(context.Background(), s.Session.ID, "cancel me", nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("provider did not start")
	}
	if err := g.Cancel(s.Session.ID); err != nil {
		t.Fatal(err)
	}
	if r := await(t, h); !errors.Is(r.Err, context.Canceled) {
		t.Fatalf("cancelled turn result=%v", r.Err)
	}
	cancelledEvent := false
	deadline := time.After(2 * time.Second)
	for !cancelledEvent {
		select {
		case ev := <-sub.Events:
			if ev.Event.Type == agent.EventCancelled {
				cancelledEvent = true
			}
		case <-deadline:
			t.Fatal("cancellation event was not published")
		}
	}
	maxPanes := 3
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := g.UpdateConfig(ctx, s.Session.ID, ConfigUpdate{Scope: ConfigProject, Patch: config.ManagedPatch{MaxPanes: &maxPanes}}); err != nil {
		t.Fatalf("config update after cancellation failed: %v", err)
	}
	snap, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer snap.Close()
	if snap.Snapshot.ActiveTurnID != "" || snap.Snapshot.ExecutionState != ExecutionIdle {
		t.Fatalf("session stuck after cancellation: %+v", snap.Snapshot)
	}
}

func TestProviderErrorClearsActiveAndAllowsConfigSave(t *testing.T) {
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(t.TempDir(), "home"))
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Agent.Provider = immediateProvider{err: errors.New("synthetic provider failure")}
	h, err := g.Start(context.Background(), s.Session.ID, "fail", nil)
	if err != nil {
		t.Fatal(err)
	}
	if r := await(t, h); r.Err == nil {
		t.Fatal("expected provider failure")
	}
	maxPanes := 4
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := g.UpdateConfig(ctx, s.Session.ID, ConfigUpdate{Scope: ConfigProject, Patch: config.ManagedPatch{MaxPanes: &maxPanes}}); err != nil {
		t.Fatalf("config update after provider error failed: %v", err)
	}
	s.Agent.Provider = immediateProvider{text: "recovered"}
	next, err := g.Start(context.Background(), s.Session.ID, "after error", nil)
	if err != nil {
		t.Fatalf("start after provider error: %v", err)
	}
	if r := await(t, next); r.Err != nil {
		t.Fatalf("turn after provider error failed: %v", r.Err)
	}
}

type toolFailureThenCompletionProvider struct{ calls atomic.Int32 }

func (p *toolFailureThenCompletionProvider) Stream(_ context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out := make(chan agent.StreamEvent, 2)
	errs := make(chan error, 1)
	if p.calls.Add(1) == 1 {
		call := agent.ToolCall{ID: "missing-tool-1", Name: "missing_tool", Arguments: json.RawMessage(`{}`)}
		out <- agent.StreamEvent{ToolCall: &call}
		out <- agent.StreamEvent{Finish: true}
	} else {
		out <- agent.StreamEvent{TextDelta: "recovered after tool error"}
		out <- agent.StreamEvent{Finish: true}
	}
	close(out)
	close(errs)
	return out, errs
}

func TestToolErrorPathClearsActiveAndAllowsConfigSave(t *testing.T) {
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(t.TempDir(), "home"))
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	s.Agent.Provider = &toolFailureThenCompletionProvider{}
	h, err := g.Start(context.Background(), s.Session.ID, "tool failure", nil)
	if err != nil {
		t.Fatal(err)
	}
	if r := await(t, h); r.Err != nil {
		t.Fatalf("tool-error turn failed unexpectedly: %v", r.Err)
	}
	failedEvent := false
	deadline := time.After(2 * time.Second)
	for !failedEvent {
		select {
		case ev := <-sub.Events:
			if ev.Event.Type == agent.EventToolFailed && ev.Event.ToolName == "missing_tool" {
				failedEvent = true
			}
		case <-deadline:
			t.Fatal("tool failure event was not published")
		}
	}
	maxPanes := 5
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := g.UpdateConfig(ctx, s.Session.ID, ConfigUpdate{Scope: ConfigProject, Patch: config.ManagedPatch{MaxPanes: &maxPanes}}); err != nil {
		t.Fatalf("config update after tool error failed: %v", err)
	}
	snap, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer snap.Close()
	if snap.Snapshot.ActiveTurnID != "" || snap.Snapshot.ExecutionState != ExecutionIdle {
		t.Fatalf("session stuck after tool error: %+v", snap.Snapshot)
	}
}

func TestConfigUpdateCancellationWhileTurnFinalizing(t *testing.T) {
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(t.TempDir(), "home"))
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	entry := g.sessions[s.Session.ID]
	active := &turn{id: "cancelling-config-turn", done: make(chan struct{})}
	entry.mu.Lock()
	entry.active = active
	entry.mu.Unlock()
	entry.publish(active.id, agent.Event{Type: agent.EventCompleted, Text: "done"}, g.replayLimit)
	entry.mu.Lock()
	finishing := entry.active == active && active.finishing
	entry.mu.Unlock()
	if !finishing {
		t.Fatal("terminal event did not mark active turn as finalizing")
	}
	maxPanes := 6
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		result <- g.UpdateConfig(ctx, s.Session.ID, ConfigUpdate{Scope: ConfigProject, Patch: config.ManagedPatch{MaxPanes: &maxPanes}})
	}()
	// Wait until UpdateConfig owns configMu and is waiting on active.done.
	deadline := time.Now().Add(time.Second)
	for {
		if g.configMu.TryLock() {
			g.configMu.Unlock()
			if time.Now().After(deadline) {
				t.Fatal("config update did not begin waiting")
			}
			time.Sleep(time.Millisecond)
			continue
		}
		break
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled config update error=%v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled config update remained blocked")
	}
	entry.mu.Lock()
	entry.active = nil
	entry.mu.Unlock()
	close(active.done)
	nextCtx, nextCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer nextCancel()
	if err := g.UpdateConfig(nextCtx, s.Session.ID, ConfigUpdate{Scope: ConfigProject, Patch: config.ManagedPatch{MaxPanes: &maxPanes}}); err != nil {
		t.Fatalf("config update after cancelled waiter failed: %v", err)
	}
}

func TestShutdownCancelsCooperativeProviderTurn(t *testing.T) {
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(t.TempDir(), "home"))
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 1)
	seen := make(chan string, 1)
	release := make(chan struct{})
	defer close(release)
	s.Agent.Provider = cancelGateProvider{started: started, seen: seen, release: release}
	h, err := g.Start(context.Background(), s.Session.ID, "shutdown wait", nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("provider did not start")
	}
	shutdownDone := make(chan error, 1)
	go func() { shutdownDone <- g.Shutdown() }()
	select {
	case err := <-shutdownDone:
		if err != nil {
			t.Fatalf("shutdown error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown blocked on cooperative provider cancellation")
	}
	if r := await(t, h); !errors.Is(r.Err, context.Canceled) {
		t.Fatalf("shutdown turn result=%v", r.Err)
	}
}
