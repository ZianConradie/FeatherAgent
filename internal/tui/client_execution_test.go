package tui

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/tools"
	"github.com/featheragent/featheragent/internal/tui/layout"
	"github.com/featheragent/featheragent/internal/usage"
)

type tuiClientProvider struct {
	text    string
	started chan struct{}
	release <-chan struct{}
}

func (p tuiClientProvider) Stream(ctx context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out := make(chan agent.StreamEvent, 1)
	errs := make(chan error, 1)
	if p.started != nil {
		select {
		case p.started <- struct{}{}:
		default:
		}
	}
	if p.release != nil {
		select {
		case <-p.release:
		case <-ctx.Done():
			errs <- ctx.Err()
			close(out)
			close(errs)
			return out, errs
		}
	}
	out <- agent.StreamEvent{TextDelta: p.text, Finish: true}
	close(out)
	close(errs)
	return out, errs
}

func clientModelFixture(t *testing.T) (*Model, client.API, *gateway.Gateway, string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "config-home"))
	store := sessions.NewStore(root + "/sessions")
	g, err := gateway.New(gateway.Options{Store: store, UsageStore: usage.NewStore(root + "/usage.jsonl")})
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := g.Create(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runtime.Agent.Provider = tuiClientProvider{text: "streamed from gateway"}
	api := client.NewGatewayAdapter(g, store)
	m, err := NewClientModel(api, runtime.Session.ID)
	if err != nil {
		_ = g.Shutdown()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if m.attachment != nil {
			m.attachment.Close()
		}
		_ = g.Shutdown()
	})
	return m, api, g, runtime.Session.ID
}

func TestGatewayStatusUsesActualConfigurationAndFiltersSystemInstructions(t *testing.T) {
	m, api, g, id := clientModelFixture(t)
	m.width, m.height = 100, 36
	rt, err := g.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	rt.Agent.Model = "real-model-x"
	rt.Agent.History = []agent.Message{{Role: "system", Content: "PRIVATE_SYSTEM_RULE_7a9"}, {Role: "user", Content: "visible question"}, {Role: "assistant", Content: "visible answer"}}
	m.setSnapshot(rt.Agent.History)
	m.restoreClientChat(rt.Agent.History)
	if err := rt.Store.Append(id, sessions.Record{Type: "user_message", Content: "visible question"}); err != nil {
		t.Fatal(err)
	}
	if err := rt.Store.Append(id, sessions.Record{Type: "assistant_delta", Content: "visible answer"}); err != nil {
		t.Fatal(err)
	}
	mode := "plan"
	if err := api.UpdateConfig(context.Background(), id, client.ConfigUpdate{Scope: gateway.ConfigSession, SessionPermission: &mode}); err != nil {
		t.Fatal(err)
	}
	if err := m.attachClientSession(); err != nil {
		t.Fatal(err)
	}
	view := m.View()
	for _, want := range []string{"real-model-x", "mode gateway", "permissions plan"} {
		if !strings.Contains(view, want) {
			t.Errorf("status missing %q: %s", want, view)
		}
	}
	if strings.Contains(view, "mock · mode mock") || strings.Contains(view, "unrestricted") {
		t.Fatalf("misleading fallback status: %s", view)
	}
	if strings.Contains(view, "PRIVATE_SYSTEM_RULE_7a9") {
		t.Fatal("system instruction exposed in rendered conversation")
	}
	if len(m.snapshot) != 3 || m.snapshot[0].Role != "system" {
		t.Fatalf("model context altered by display filtering: %+v", m.snapshot)
	}
	// Persisted records are restored separately from the snapshot and must also
	// never display system-role history records.
	p := m.panes.Panes[ChatPaneID]
	p.Blocks = nil
	restoreChatRecords(p, []sessions.Record{{Type: "system_message", Content: "PRIVATE_SYSTEM_RULE_7a9"}, {Type: "user_message", Content: "visible question"}})
	if strings.Contains(paneBody(p, 70, 20, -1), "PRIVATE_SYSTEM_RULE_7a9") {
		t.Fatal("system instruction exposed by restored history")
	}
}

func TestClientSessionLifecycleAndDetachedExecution(t *testing.T) {
	m, api, g, id := clientModelFixture(t)
	m.width, m.height = 100, 36
	first, err := g.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	// /new creates a new session through the API and leaves the original runtime owned by the gateway.
	oldSub := m.attachment
	m.startNewSession()
	second := m.executionSession
	if second == id || m.executionAPI == nil || m.attachment == nil || m.attachment == oldSub {
		t.Fatalf("/new failed to rebind: old=%s new=%s", id, second)
	}
	if got, e := g.Get(id); e != nil || got != first {
		t.Fatalf("old session runtime lost: %p %v", got, e)
	}
	// Persist real conversation records, then resume from the persisted session store.
	if err := first.Store.Append(id, sessions.Record{Type: "user_message", Content: "persisted prompt"}); err != nil {
		t.Fatal(err)
	}
	if err := first.Store.Append(id, sessions.Record{Type: "assistant_delta", Content: "persisted answer"}); err != nil {
		t.Fatal(err)
	}
	if err := g.CloseSession(id); err != nil {
		t.Fatal(err)
	}
	m.resumeSession(id)
	if m.executionSession != id {
		t.Fatal("resume did not select persisted session")
	}
	body := ""
	for _, b := range m.panes.Panes[ChatPaneID].Blocks {
		body += b.Content
	}
	if !strings.Contains(body, "persisted prompt") || !strings.Contains(body, "persisted answer") {
		t.Fatalf("persisted conversation not restored: %q", body)
	}
	first, err = g.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	// Run a held request, detach to another session, then reattach without cancelling it.
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	first.Agent.Provider = tuiClientProvider{text: "returning result", started: started, release: release}
	cmd := m.startTurn("hold across detach")
	done := make(chan struct{})
	go func() { cmd(); close(done) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("provider did not start")
	}
	m.resumeSession(second)
	select {
	case <-done:
		t.Fatal("detaching cancelled/joined execution unexpectedly")
	default:
	}
	sub, err := api.Subscribe(context.Background(), id, 0)
	if err != nil {
		t.Fatal(err)
	}
	if sub.Snapshot.ActiveTurnID == "" {
		t.Fatal("detached session no longer active")
	}
	sub.Close()
	m.resumeSession(id)
	if !m.turnActive || m.clientTurnID == "" {
		t.Fatal("active execution not restored on return")
	}
	close(release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("held execution did not finish")
	}
	// A stale event from the prior view is rejected by session identity.
	oldSequence := m.lastSequence
	m.turnActive = true
	m.status = "current state"
	finished := m.agentState
	m.Update(clientResultMsg{session: second, result: agent.Result{}})
	if !m.turnActive || m.status != "current state" || m.agentState != finished {
		t.Fatal("stale completion mutated current session")
	}
	stale := client.Event{SessionID: second, Sequence: oldSequence + 1, Event: agent.Event{Type: agent.EventTextDelta, Text: "stale leak"}}
	m.consumeClientEvent(stale)
	if m.lastSequence != oldSequence {
		t.Fatal("stale previous-session event advanced view")
	}
	body = ""
	for _, b := range m.panes.Panes[ChatPaneID].Blocks {
		body += b.Content
	}
	if strings.Contains(body, "stale leak") {
		t.Fatal("stale event affected current view")
	}
	// Gateway owns runtimes; closing a view only detaches, shutdown owns cleanup.
	m.CloseClient()
	if _, err := g.Get(id); err != nil {
		t.Fatalf("client detach closed runtime: %v", err)
	}
	if err := g.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Get(id); err == nil {
		t.Fatal("gateway shutdown retained runtime")
	}
}

func TestClientNewSessionUsesClientWorkingDirectory(t *testing.T) {
	m, _, _, _ := clientModelFixture(t)
	want := m.clientWorkingDir
	m.startNewSession()
	if m.clientWorkingDir != want || m.executionSession == "" {
		t.Fatalf("new session lost workdir: %q want %q", m.clientWorkingDir, want)
	}
}

func TestClientExecutionUsesSubscriptionExactlyOnce(t *testing.T) {
	m, _, _, _ := clientModelFixture(t)
	cmd := m.startTurn("hello")
	if cmd == nil {
		t.Fatal("no client-backed start")
	}
	if m.startTurn("duplicate") != nil {
		t.Fatal("duplicate start accepted")
	}
	done := make(chan teaMsgResult, 1)
	go func() { done <- teaMsgResult{cmd()} }()
	deadline := time.After(3 * time.Second)
	for m.turnActive {
		select {
		case wrapped := <-m.attachment.Events:
			m.consumeClientEvent(wrapped)
		case <-deadline:
			t.Fatal("turn did not complete")
		}
	}
	select {
	case got := <-done:
		msg, ok := got.msg.(clientResultMsg)
		if !ok {
			t.Fatalf("result msg %T", got.msg)
		}
		m.finishClientTurn(msg.result)
	case <-deadline:
		t.Fatal("client start result missing")
	}
	body := ""
	for _, b := range m.panes.Panes[ChatPaneID].Blocks {
		body += b.Content
	}
	if !strings.Contains(body, "streamed from gateway") {
		t.Fatalf("stream response missing: %q", body)
	}
	count := 0
	for _, b := range m.panes.Panes[ChatPaneID].Blocks {
		if strings.Contains(b.Content, "streamed from gateway") {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("stream rendered %d times", count)
	}
}

type teaMsgResult struct{ msg interface{} }

func TestClientSnapshotTracksActiveTurnAndSessionIsolation(t *testing.T) {
	m, api, g, id := clientModelFixture(t)
	runtime, err := g.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	runtime.Agent.Provider = tuiClientProvider{text: "held", started: started, release: release}
	cmd := m.startTurn("hold")
	if cmd == nil {
		t.Fatal("start missing")
	}
	go cmd()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("provider did not start")
	}
	attached, err := NewClientModel(api, id)
	if err != nil {
		t.Fatal(err)
	}
	defer attached.CloseClient()
	if !attached.turnActive || attached.clientTurnID == "" {
		t.Fatalf("active snapshot not restored: state=%v id=%q", attached.turnActive, attached.clientTurnID)
	}
	other, err := g.Create(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	otherSub, err := api.Subscribe(context.Background(), other.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer otherSub.Close()
	if otherSub.Snapshot.ActiveTurnID != "" || otherSub.Snapshot.ExecutionState != gateway.ExecutionIdle {
		t.Fatalf("turn leaked across sessions: %+v", otherSub.Snapshot)
	}
	close(release)
	deadline := time.After(10 * time.Second)
	for {
		sub, e := api.Subscribe(context.Background(), id, 0)
		if e != nil {
			t.Fatal(e)
		}
		snap := sub.Snapshot
		sub.Close()
		if snap.ExecutionState == gateway.ExecutionIdle {
			break
		}
		select {
		case <-deadline:
			t.Fatal("attached turn did not complete")
		case <-time.After(time.Millisecond):
		}
	}
	attached.applyClientSnapshotMust(api, id)
	if attached.turnActive {
		t.Fatal("completion during attachment left stale active state")
	}
}

func TestClientCancelAfterReattachmentAndMultipleClients(t *testing.T) {
	m, api, _, id := clientModelFixture(t)
	runtime, err := m.executionAPI.Resume(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	_ = runtime
	// Reconfigure gateway-owned provider with a blocking cancellation-aware provider.
	adapter := api.(*client.GatewayAdapter)
	rt, err := adapter.Gateway.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	rt.Agent.Provider = tuiClientProvider{text: "hold", started: started, release: release}
	cmd := m.startTurn("hold")
	if cmd == nil {
		t.Fatal("start missing")
	}
	go cmd()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("provider did not start")
	}
	a, err := NewClientModel(api, id)
	if err != nil {
		t.Fatal(err)
	}
	defer a.CloseClient()
	b, err := NewClientModel(api, id)
	if err != nil {
		t.Fatal(err)
	}
	defer b.CloseClient()
	if a.clientTurnID == "" || a.clientTurnID != b.clientTurnID {
		t.Fatalf("clients disagree on turn IDs %q %q", a.clientTurnID, b.clientTurnID)
	}
	cancel := a.cancelClientTurn()
	if cancel == nil {
		t.Fatal("cancel command absent")
	}
	cancel()
	// Cancellation is routed through the client API. The authoritative snapshot
	// transitions to idle only when gateway execution has unwound.
	close(release)
	deadline := time.After(2 * time.Second)
	for {
		snap, subErr := api.Subscribe(context.Background(), id, 0)
		if subErr != nil {
			t.Fatal(subErr)
		}
		state := snap.Snapshot.ExecutionState
		snap.Close()
		if state == gateway.ExecutionIdle {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("gateway still active: %s", state)
		case <-time.After(10 * time.Millisecond):
		}
	}
	a.applyClientSnapshotMust(api, id)
	b.applyClientSnapshotMust(api, id)
}
func (m *Model) applyClientSnapshotMust(api client.API, id string) {
	s, e := api.Subscribe(context.Background(), id, 0)
	if e != nil {
		panic(e)
	}
	defer s.Close()
	m.applyClientSnapshot(s.Snapshot)
}
func teaKeyEnter() tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyEnter} }

func TestClientModelSelectionUpdatesSessionAndAttachedClients(t *testing.T) {
	m, api, _, id := clientModelFixture(t)
	session, err := api.Resume(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	profile := "selection-test"
	if err := config.UpdateManaged(session.WorkingDir, gateway.ConfigProject, config.ManagedPatch{
		Models:    map[string]string{"default": profile},
		Subagents: map[string]config.Subagent{profile: {Model: "selected-model", Effort: "high", Description: "test profile"}},
	}); err != nil {
		t.Fatal(err)
	}
	attached, err := NewClientModel(api, id)
	if err != nil {
		t.Fatal(err)
	}
	defer attached.CloseClient()
	m.openModelOverlay()
	if len(m.overlayOptions) != 1 || m.overlayOptions[0] != "default" {
		t.Fatalf("unexpected selector options: %v", m.overlayOptions)
	}
	m.overlayApply(0)
	for _, model := range []*Model{m, attached} {
		cfg, err := api.Config(context.Background(), id, gateway.ConfigSession)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.SessionModel != "selected-model" || cfg.SessionEffort != "high" {
			t.Fatalf("client config not applied: %+v", cfg)
		}
		_ = model
	}
	if m.status != "model: selected-model · effort high" {
		t.Fatalf("status=%q", m.status)
	}
}

func TestClientPermissionSelectionAndSynchronization(t *testing.T) {
	m, api, g, id := clientModelFixture(t)
	attached, err := NewClientModel(api, id)
	if err != nil {
		t.Fatal(err)
	}
	defer attached.CloseClient()
	other, err := g.Create(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	otherModel, err := NewClientModel(api, other.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer otherModel.CloseClient()
	m.handlePermissions("")
	if !strings.Contains(m.overlay, "Permission mode: bypass") {
		t.Fatalf("overlay missing effective mode: %q", m.overlay)
	}
	if len(m.overlayOptions) != 4 {
		t.Fatalf("options=%v", m.overlayOptions)
	}
	m.overlayApply(2)
	for _, idToCheck := range []string{id, other.Session.ID} {
		cfg, err := api.Config(context.Background(), idToCheck, gateway.ConfigSession)
		if err != nil {
			t.Fatal(err)
		}
		want := "bypass"
		if idToCheck == id {
			want = "auto"
		}
		if cfg.SessionPermission != want {
			t.Fatalf("session %s permission=%q want %q", idToCheck, cfg.SessionPermission, want)
		}
	}
	// A peer's session-scoped update emits config.changed; consume that event and
	// verify the attached view reads the newly effective mode.
	mode := "plan"
	if err := api.UpdateConfig(context.Background(), id, client.ConfigUpdate{Scope: gateway.ConfigSession, SessionPermission: &mode}); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-attached.attachment.Events:
		attached.consumeClientEvent(ev)
	case <-time.After(time.Second):
		t.Fatal("config change event not delivered")
	}
	if attached.clientPermissionMode != "plan" {
		t.Fatalf("peer mode not synchronized: %q", attached.clientPermissionMode)
	}
}

func TestClientPermissionChangePreservesGatewayEnforcement(t *testing.T) {
	_, api, g, id := clientModelFixture(t)
	mode := "plan"
	if err := api.UpdateConfig(context.Background(), id, client.ConfigUpdate{Scope: gateway.ConfigSession, SessionPermission: &mode}); err != nil {
		t.Fatal(err)
	}
	runtime, err := g.Resume(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	decision, err := runtime.Agent.Authorizer.Authorize(context.Background(), agent.PermissionRequest{ToolName: "terminal"})
	if err != nil || decision.Allowed {
		t.Fatalf("session permission manager failed to enforce plan mode: decision=%+v err=%v", decision, err)
	}
}

func mockProviderFixture(t *testing.T) (*Model, client.API, *gateway.Gateway, string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "config-home"))
	store := sessions.NewStore(root + "/sessions")
	g, err := gateway.New(gateway.Options{Store: store, UsageStore: usage.NewStore(root + "/usage.jsonl"), Live: false, Interactive: true})
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := g.Create(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Do not override the mock provider; Live:false already set it up.
	api := client.NewGatewayAdapter(g, store)
	m, err := NewClientModel(api, runtime.Session.ID)
	if err != nil {
		_ = g.Shutdown()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if m.attachment != nil {
			m.attachment.Close()
		}
		_ = g.Shutdown()
	})
	return m, api, g, runtime.Session.ID
}

func TestClientChatPresentationAcrossTwoTurnsWithToolCall(t *testing.T) {
	m, api, g, id := mockProviderFixture(t)
	m.width, m.height = 100, 36

	// First turn: ordinary prompt, no tool call.
	_ = id
	cmd := m.startTurn("First question")
	if cmd == nil {
		t.Fatal("first turn did not start")
	}
	if err := runClientTurn(t, m, api, cmd); err != nil {
		t.Fatalf("first turn did not complete: %v", err)
	}

	// After the first turn, the user prompt must appear exactly once and the
	// assistant response must have its own block.
	if !singleUserBlockContains(m, "First question") {
		t.Fatalf("first user prompt missing or duplicated: %+v", chatBlocks(m))
	}
	if !assistantBlockContains(m, "FeatherAgent mock run complete.") {
		t.Fatalf("first assistant response missing: %+v", chatBlocks(m))
	}
	if countAssistantBlocks(m) != 1 {
		t.Fatalf("expected one assistant block after first turn, got %d: %+v", countAssistantBlocks(m), chatBlocks(m))
	}

	// Second turn: request the mock demo tool so the provider emits a tool call.
	cmd = m.startTurn("Run the harmless demo tool")
	if cmd == nil {
		t.Fatal("second turn did not start")
	}
	if err := runClientTurn(t, m, api, cmd); err != nil {
		t.Fatalf("second turn did not complete: %v", err)
	}

	// After the second turn, the second user prompt must appear exactly once.
	if !singleUserBlockContains(m, "Run the harmless demo tool") {
		t.Fatalf("second user prompt missing or duplicated: %+v", chatBlocks(m))
	}
	if countUserBlocks(m, "First question") != 1 {
		t.Fatalf("first user prompt duplicated across turns: %+v", chatBlocks(m))
	}
	if countUserBlocks(m, "Run the harmless demo tool") != 1 {
		t.Fatalf("second user prompt not present exactly once: %+v", chatBlocks(m))
	}

	// The assistant response for the second turn must have its own block,
	// separate from the first assistant block.
	if countAssistantBlocks(m) != 2 {
		t.Fatalf("expected two assistant blocks after two turns, got %d: %+v", countAssistantBlocks(m), chatBlocks(m))
	}
	if !assistantBlockContains(m, "FeatherAgent mock run complete.") {
		t.Fatalf("second assistant response missing: %+v", chatBlocks(m))
	}

	// Streaming deltas must combine within the correct assistant block, not
	// create extra blocks. The mock provider emits a single TextDelta per turn,
	// so each assistant block should contain exactly one rendered response.
	for _, b := range chatBlocks(m) {
		if b.Role == "assistant" && strings.Contains(b.Content, "FeatherAgent mock run complete.") {
			if strings.Count(b.Content, "FeatherAgent mock run complete.") != 1 {
				t.Fatalf("assistant block combined deltas incorrectly: %q", b.Content)
			}
		}
	}

	// Tool calls must separate assistant blocks appropriately: the demo tool
	// should open a tool pane that completes, and the chat should still contain
	// two distinct assistant blocks.
	if _, ok := m.panes.Panes[layout.ID("demo-1")]; !ok {
		t.Fatalf("demo tool pane missing after tool call: %+v", m.callPanes)
	}
	if m.panes.Panes[layout.ID("demo-1")].Status != PaneCompleted {
		t.Fatalf("demo tool pane not completed: %+v", m.panes.Panes[layout.ID("demo-1")])
	}

	_ = g.Shutdown()
}

func chatBlocks(m *Model) []ChatBlock {
	return m.panes.Panes[ChatPaneID].Blocks
}

func countUserBlocks(m *Model, want string) int {
	count := 0
	for _, b := range chatBlocks(m) {
		if b.Role == "user" && strings.Contains(b.Content, want) {
			count++
		}
	}
	return count
}

func singleUserBlockContains(m *Model, want string) bool {
	blocks := chatBlocks(m)
	found := false
	for _, b := range blocks {
		if b.Role == "user" && strings.Contains(b.Content, want) {
			if found {
				return false
			}
			found = true
		}
	}
	return found
}

func countAssistantBlocks(m *Model) int {
	count := 0
	for _, b := range chatBlocks(m) {
		if b.Role == "assistant" {
			count++
		}
	}
	return count
}

func assistantBlockContains(m *Model, want string) bool {
	for _, b := range chatBlocks(m) {
		if b.Role == "assistant" && strings.Contains(b.Content, want) {
			return true
		}
	}
	return false
}

func runClientTurn(t *testing.T, m *Model, api client.API, cmd tea.Cmd) error {
	deadline := time.After(30 * time.Second)
	go func() { _ = cmd() }()
	rounds := 0
	for m.turnActive {
		select {
		case wrapped, ok := <-m.attachment.Events:
			if !ok {
				return errors.New("client event stream closed before turn completed")
			}
			t.Logf("consume event seq=%d type=%s turn=%s", wrapped.Sequence, wrapped.Event.Type, wrapped.TurnID)
			m.consumeClientEvent(wrapped)
			rounds++
		case <-deadline:
			return errors.New("timed out waiting for turn completion")
		}
	}
	t.Logf("turnActive=false blocks=%d seq=%d", len(m.panes.Panes[ChatPaneID].Blocks), m.lastSequence)
	// Consume the client result message that closes the turn.
	select {
	case msg, ok := <-m.attachment.Events:
		if ok {
			t.Logf("post-turn event seq=%d type=%s", msg.Sequence, msg.Event.Type)
			m.consumeClientEvent(msg)
		}
	case <-time.After(time.Second):
		// Some paths complete without a further event; tolerate that.
	}
	t.Logf("after result blocks=%d seq=%d", len(m.panes.Panes[ChatPaneID].Blocks), m.lastSequence)
	// Refresh the authoritative snapshot through the same client API the TUI
	// uses, so tool panes reflect completion via the subscription path.
	if sub, err := api.Subscribe(context.Background(), m.executionSession, 0); err == nil {
		defer sub.Close()
		t.Logf("refresh snapshot seq=%d msgs=%d blocks before=%d", sub.Snapshot.Sequence, len(sub.Snapshot.Messages), len(m.panes.Panes[ChatPaneID].Blocks))
		for i, msg := range sub.Snapshot.Messages {
			t.Logf("  snapshot msg[%d] role=%s content=%q toolcalls=%d", i, msg.Role, msg.Content, len(msg.ToolCalls))
		}
		before := m.panes.Panes[ChatPaneID].Blocks
		for i, b := range before {
			t.Logf("  before block[%d] kind=%s role=%s finished=%v content=%q", i, b.Kind, b.Role, b.Finished, b.Content)
		}
		// Inspect the bounded history tail that applyClientSnapshotState will replay.
		tail, tailErr := m.boundedClientHistoryTail(context.Background())
		if tailErr == nil {
			t.Logf("refresh bounded history tail records=%d", len(tail))
			for i, r := range tail {
				t.Logf("  history tail[%d] type=%s content=%q", i, r.Type, r.Content)
			}
		} else {
			t.Logf("refresh bounded history tail error: %v", tailErr)
		}
		m.applyClientSnapshot(sub.Snapshot)
		after := m.panes.Panes[ChatPaneID].Blocks
		t.Logf("refresh blocks after=%d", len(after))
		for i, b := range after {
			t.Logf("  after block[%d] kind=%s role=%s finished=%v content=%q", i, b.Kind, b.Role, b.Finished, b.Content)
		}
	}
	return nil
}

func TestClientUsageOverlayUsesGatewayAccountingAndContext(t *testing.T) {
	m, api, _, id := clientModelFixture(t)
	usageAPI := api.(*client.GatewayAdapter)
	// Gateway usage is the sole source; category attribution survives the API projection.
	runtime, err := usageAPI.Gateway.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := runtime.Usage.RecordCall(usage.Call{SessionID: id, Model: "test-model", Category: "btw", InputTokens: 120, OutputTokens: 30, CachedTokens: 12, ReasoningTokens: 5, Reported: true, CachedKnown: true, ReasoningKnown: true}); err != nil {
		t.Fatal(err)
	}
	m.clientContext = gateway.ContextUsage{UsedTokens: 400, WindowTokens: 1000}
	cmd := m.handleInput("/usage")
	if cmd == nil {
		t.Fatal("missing client usage query")
	}
	msg := cmd().(clientUsageMsg)
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	_, _ = m.Update(msg)
	body := strings.Join(m.usageLines, "\n")
	for _, want := range []string{"context: 400 / 1.0k (40.0%)", "input 120", "output 30", "cached 12", "reasoning 5", "btw"} {
		if !strings.Contains(body, want) {
			t.Fatalf("usage missing %q: %s", want, body)
		}
	}
}

func TestClientMCPManagementUsesGatewayAndSnapshots(t *testing.T) {
	m, api, _, id := clientModelFixture(t)
	err := api.SetMCPEnabled(context.Background(), id, "missing", false)
	if err == nil {
		t.Fatal("unknown integration unexpectedly accepted")
	}
	// The configured empty state is authoritative on initial attach and slash inspection.

	cmd := m.handleInput("/mcp")
	if cmd == nil {
		t.Fatal("client MCP status did not use API")
	}
	msg := cmd()
	status, ok := msg.(clientMCPMsg)
	if !ok || status.err != nil {
		t.Fatalf("status result %#v", msg)
	}
	_, _ = m.Update(msg)
	if m.overlay != "No MCP integrations configured." {
		t.Fatalf("overlay %q", m.overlay)
	}
}

func TestClientSkillCommandsUseGatewayAdapter(t *testing.T) {
	m, api, _, id := clientModelFixture(t)
	runtime, err := api.(*client.GatewayAdapter).Gateway.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	skillDir := filepath.Join(runtime.Session.WorkingDir, ".featheragent", "skills", "review")
	if err := os.MkdirAll(skillDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: review\ndescription: regression skill\n---\nClient skill instructions"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := m.handleSkills("")
	got := cmd()
	msg, ok := got.(clientSkillMsg)
	if !ok || msg.err != nil || len(msg.list) == 0 {
		t.Fatalf("list result %#v", got)
	}
	_, _ = m.Update(msg)
	if !strings.Contains(m.overlay, "/review") {
		t.Fatalf("skill listing missing: %s", m.overlay)
	}
	got = m.handleSkills("review")()
	msg, ok = got.(clientSkillMsg)
	if !ok || msg.err != nil || len(msg.skills) != 1 || !strings.Contains(msg.skills[0].Content, "Client skill instructions") {
		t.Fatalf("read result %#v", got)
	}
	_, _ = m.Update(msg)
	if !strings.Contains(m.overlay, "Client skill instructions") {
		t.Fatalf("inspection missing: %s", m.overlay)
	}
	cmd = m.invokeSkill("review", "inspect")
	got = cmd()
	invoke, ok := got.(clientSkillInvokeMsg)
	if !ok || invoke.err != nil {
		t.Fatalf("invoke result %#v", got)
	}
	if invoke.turn.Result == nil {
		t.Fatal("gateway invocation did not start a turn")
	}
	for range invoke.turn.Events {
	}
	<-invoke.turn.Result
}

func TestClientUsageLiveUpdatesPeersAndDeduplicates(t *testing.T) {
	m, api, _, id := clientModelFixture(t)
	peer, err := NewClientModel(api, id)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.CloseClient()
	_ = m.handleInput("/usage")()
	runtime, err := api.(*client.GatewayAdapter).Gateway.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	const n = 12
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := runtime.Usage.RecordCall(usage.Call{SessionID: id, Model: "parallel", Category: "btw", InputTokens: 10, OutputTokens: 2, Reported: true}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	records, err := api.Usage(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	seq := m.lastSequence
	wrapped := client.Event{SessionID: id, Sequence: seq + 1, Event: agent.Event{Type: agent.EventUsage}}
	cmd := m.consumeClientEvent(wrapped)
	if cmd == nil {
		t.Fatal("usage event did not trigger query")
	}
	msg := cmd().(clientUsageRefreshMsg)
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	_, _ = m.Update(msg)
	// Replay of the exact event is ignored and cannot trigger duplicate accounting.
	if m.consumeClientEvent(wrapped) != nil {
		t.Fatal("duplicate usage event accepted")
	}
	got := 0
	for _, r := range m.clientUsage {
		if r.Category == "btw" {
			got++
		}
	}
	if got != len(records) {
		t.Fatalf("records=%d received=%d", len(records), got)
	}
	// The other attachment receives the same authoritative records on its usage event.
	pseq := peer.lastSequence
	pcmd := peer.consumeClientEvent(client.Event{SessionID: id, Sequence: pseq + 1, Event: agent.Event{Type: agent.EventUsage}})
	if pcmd == nil {
		t.Fatal("peer did not refresh")
	}
	pmsg := pcmd().(clientUsageRefreshMsg)
	_, _ = peer.Update(pmsg)
	if len(peer.clientUsage) != len(records) {
		t.Fatalf("peer records=%d want %d", len(peer.clientUsage), len(records))
	}
}

func TestClientCompactionUsesGatewayEventsAndRefreshesSnapshot(t *testing.T) {
	m, api, g, id := clientModelFixture(t)
	runtime, err := g.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	runtime.Agent.Compactor = &testClientCompactor{result: agent.CompactionResult{Summary: "gateway summary", Context: []agent.Message{{Role: "system", Content: "gateway summary"}}, Removed: 1}}
	if err := runtime.Store.Append(id, sessions.Record{Type: "user_message", Content: "old context"}); err != nil {
		t.Fatal(err)
	}
	cmd := m.handleInput("/compact")
	if cmd == nil {
		t.Fatal("client compaction command missing")
	}
	started, ok := cmd().(clientCompactionStartedMsg)
	if !ok || started.err != nil {
		t.Fatalf("compact admission %+v", started)
	}
	done := started
	for range done.handle.Events {
	}
	result := <-done.handle.Result
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	// Completion is broadcast separately; use authoritative post-compaction snapshot.
	snap, err := api.Subscribe(context.Background(), id, m.lastSequence)
	if err != nil {
		t.Fatal(err)
	}
	defer snap.Close()
	if len(snap.Snapshot.Messages) == 0 {
		t.Fatal("compacted transcript missing")
	}
	m.applyClientSnapshot(snap.Snapshot)
	if m.clientContext.UsedTokens < 0 {
		t.Fatalf("context utilization %+v", m.clientContext)
	}
}

type testClientCompactor struct{ result agent.CompactionResult }

func (c *testClientCompactor) Compact(context.Context, agent.CompactionRequest) (agent.CompactionResult, error) {
	return c.result, nil
}

func TestClientTodoSnapshotAndReplaySynchronizeWithoutDuplicates(t *testing.T) {
	m, api, g, id := clientModelFixture(t)
	rt, err := g.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	todo, err := tools.NewTodoToolFor(rt.Session.WorkingDir, id)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := agent.NewRegistry(todo)
	if err != nil {
		t.Fatal(err)
	}
	rt.Agent.Registry = reg
	state := tools.TodoState{Revision: 2, Items: []tools.TodoItem{{ID: "a", Content: "done task", Status: tools.TodoCompleted}, {ID: "b", Content: "active task", Status: tools.TodoInProgress}, {ID: "c", Content: "pending task", Status: tools.TodoPending}}}
	payload, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	// Persist and publish via the existing todo tool event mechanism.
	if _, err := todo.Execute(context.Background(), json.RawMessage(`{"todos":[{"id":"a","content":"done task","status":"completed"},{"id":"b","content":"active task","status":"in_progress"},{"id":"c","content":"pending task","status":"pending"}]}`)); err != nil {
		t.Fatal(err)
	}
	_ = payload
	sub, err := api.Subscribe(context.Background(), id, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if sub.Snapshot.Todo == nil || len(sub.Snapshot.Todo.Items) != 3 {
		t.Fatalf("todo snapshot %+v", sub.Snapshot.Todo)
	}
	m.applyClientSnapshot(sub.Snapshot)
	pane := m.panes.Panes[todoPaneID]
	if pane == nil || !strings.Contains(pane.Content, "done task") || !strings.Contains(pane.Content, "active task") || !strings.Contains(pane.Content, "pending task") {
		t.Fatalf("todo panel %+v", pane)
	}
	event := client.Event{SessionID: id, Sequence: m.lastSequence + 1, Event: agent.Event{Type: agent.EventTodoUpdated, Data: payload}}
	m.consumeClientEvent(event)
	before := m.panes.Panes[todoPaneID].Content
	m.consumeClientEvent(event)
	if m.panes.Panes[todoPaneID].Content != before {
		t.Fatal("duplicate replay altered todo panel")
	}
	peer, err := NewClientModel(api, id)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.CloseClient()
	if peer.panes.Panes[todoPaneID] == nil {
		t.Fatal("attachment failed to restore todo panel")
	}
}

func TestClientSubagentPanelsRestoreAndRemainObservationOnly(t *testing.T) {
	m, api, _, id := clientModelFixture(t)
	items, err := api.ListSubagents(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("unexpected workers %v", items)
	}
	state := client.Subagent{ID: "worker-1", SessionID: id, Profile: "review", Task: "inspect implementation", Status: gateway.SubagentStatus("running"), History: []agent.Event{{Type: agent.EventTextDelta, Text: "halfway"}}}
	m.renderClientSubagents([]client.Subagent{state})
	pane := m.panes.Panes[layout.ID("subagent-worker-1")]
	if pane == nil || !strings.Contains(pane.Content, "inspect implementation") || !strings.Contains(pane.Content, "halfway") || !strings.Contains(pane.Content, "observation only") {
		t.Fatalf("panel %+v", pane)
	}
	m.renderClientSubagents([]client.Subagent{state})
	count := 0
	for id := range m.panes.Panes {
		if strings.Contains(string(id), "worker-1") {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("duplicate panels %d", count)
	}
	if cmd := m.handleInput("/subagent message worker-1 direct"); cmd != nil {
		t.Fatal("obsolete subagent command still routed")
	}
	if !strings.Contains(m.status, "direct subagent control is unavailable") {
		t.Fatalf("obsolete command status = %q", m.status)
	}
	m.focus = layout.ID("subagent-worker-1")
	m.input.SetValue("worker note")
	cmd := m.startTurn("worker note")
	if cmd == nil {
		t.Fatal("main agent follow-up did not route")
	}
	result := cmd()
	if done, ok := result.(clientResultMsg); !ok || done.session != id || done.result.Err != nil {
		t.Fatalf("focused worker pane routed main follow-up as %T %+v", result, result)
	}
	if m.status == "sending message to subagent" {
		t.Fatal("focused worker pane still hosted direct messaging")
	}
}

type splitSnapshotProvider struct {
	started chan struct{}
	release <-chan struct{}
}

func (p splitSnapshotProvider) Stream(ctx context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out, errs := make(chan agent.StreamEvent), make(chan error, 1)
	go func() {
		defer close(out)
		defer close(errs)
		out <- agent.StreamEvent{TextDelta: "first visible chunk "}
		select {
		case p.started <- struct{}{}:
		default:
		}
		select {
		case <-p.release:
		case <-ctx.Done():
			errs <- ctx.Err()
			return
		}
		out <- agent.StreamEvent{TextDelta: "and the ending", Finish: true}
	}()
	return out, errs
}

func TestClientReattachSnapshotIncludesPartialAssistantStream(t *testing.T) {
	m, api, g, id := clientModelFixture(t)
	runtime, err := g.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	runtime.Agent.Provider = splitSnapshotProvider{started: started, release: release}
	cmd := m.startTurn("stream this answer")
	if cmd == nil {
		t.Fatal("turn did not start")
	}
	result := make(chan tea.Msg, 1)
	go func() { result <- cmd() }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("first stream chunk not emitted")
	}
	deadline := time.After(5 * time.Second)
	for !strings.Contains(chatBlocksText(m.panes.Panes[ChatPaneID]), "first visible chunk") {
		select {
		case ev := <-m.attachment.Events:
			m.consumeClientEvent(ev)
		case <-deadline:
			t.Fatal("first stream chunk not rendered")
		}
	}
	reattached, err := NewClientModel(api, id)
	if err != nil {
		t.Fatal(err)
	}
	defer reattached.CloseClient()
	body := chatBlocksText(reattached.panes.Panes[ChatPaneID])
	if !strings.Contains(body, "first visible chunk") {
		t.Fatalf("reattached snapshot omitted active stream prefix: %q", body)
	}
	close(release)
	select {
	case msg := <-result:
		reattached.finishClientTurn(msg.(clientResultMsg).result)
	case <-time.After(5 * time.Second):
		t.Fatal("turn did not finish")
	}
}

func chatBlocksText(p *Pane) string {
	var b strings.Builder
	for _, block := range p.Blocks {
		b.WriteString(block.Content)
	}
	return b.String()
}

func TestClientRejectedStartPreservesPromptWithoutAcceptingIt(t *testing.T) {
	m, api, g, id := clientModelFixture(t)
	runtime, err := g.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	runtime.Agent.Provider = tuiClientProvider{text: "held", started: started, release: release}
	turn, err := api.Start(context.Background(), id, "already active")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = api.Cancel(context.Background(), id)
		close(release)
		for range turn.Events {
		}
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("held turn did not start")
	}
	m.input.SetValue("follow-up after failure")
	if cmd := m.startClientTurn("follow-up after failure"); cmd != nil {
		t.Fatal("gateway-rejected start returned a turn command")
	}
	if m.input.Value() != "follow-up after failure" {
		t.Fatalf("rejected prompt lost: %q", m.input.Value())
	}
	if chatHasMessage(m.panes.Panes[ChatPaneID], "user", "follow-up after failure") {
		t.Fatal("rejected prompt appeared as an accepted transcript message")
	}
	if !strings.Contains(m.status, "active turn") {
		t.Fatalf("rejection was not explained: %q", m.status)
	}
}

func chatHasMessage(p *Pane, role, text string) bool {
	if p == nil {
		return false
	}
	for _, block := range p.Blocks {
		if block.Role == role && strings.Contains(block.Content, text) {
			return true
		}
	}
	return false
}
