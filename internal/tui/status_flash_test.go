package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/harness/gatewayenv"
	"github.com/featheragent/featheragent/internal/harness/scripted"
	"github.com/featheragent/featheragent/internal/tui/layout"
)

// statusDriver mirrors bubbletea's command driver around a real client model
// connected to the isolated HTTP gateway environment.
type statusDriver struct {
	t        *testing.T
	m        *Model
	api      client.API
	env      *gatewayenv.Env
	msgs     chan tea.Msg
	states   []string
	statuses []string
	overlays []string

	lastState  string
	lastStatus string
	terminal   map[layout.ID]bool
}

func startStatusEnv(t *testing.T, chunkDelay time.Duration, attachMCP bool) *gatewayenv.Env {
	t.Helper()
	env, err := gatewayenv.Start(gatewayenv.Options{
		Respond:   scripted.StatusResponder(scripted.StatusOptions{ChunkDelay: chunkDelay}),
		AttachMCP: attachMCP,
		RetryBase: 8 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("start isolated gateway env: %v", err)
	}
	t.Cleanup(func() { _ = env.Close() })
	return env
}

func newStatusDriver(t *testing.T, env *gatewayenv.Env) *statusDriver {
	t.Helper()
	api := env.NewAPI()
	m, err := NewClientModel(api, env.SessionID)
	if err != nil {
		t.Fatalf("NewClientModel: %v", err)
	}
	t.Cleanup(m.CloseClient)
	d := &statusDriver{
		t:          t,
		m:          m,
		api:        api,
		env:        env,
		msgs:       make(chan tea.Msg, 1024),
		lastState:  "",
		lastStatus: "",
		terminal:   make(map[layout.ID]bool),
	}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 45})
	d.observe()
	d.run(m.waitClientEvent())
	return d
}

func (d *statusDriver) run(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	go func() {
		msg := cmd()
		if msg == nil {
			return
		}
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, sub := range batch {
				d.run(sub)
			}
			return
		}
		d.msgs <- msg
	}()
}

func (d *statusDriver) observe() {
	m := d.m
	if m.agentState != d.lastState {
		d.states = append(d.states, m.agentState)
		d.lastState = m.agentState
	}
	if m.status != d.lastStatus {
		d.statuses = append(d.statuses, m.status)
		d.lastStatus = m.status
	}
	if m.overlay != "" {
		d.overlays = append(d.overlays, m.overlay)
	}
	checkPane := func(id layout.ID, p *Pane) {
		if p == nil || p.Kind == "chat" {
			return
		}
		if p.Status == PaneCompleted || p.Status == PaneFailed || p.Status == PaneCancelled {
			d.terminal[id] = true
			return
		}
		if p.Status == PaneRunning && d.terminal[id] {
			d.t.Fatalf("completed tool pane %q reverted to RUNNING", id)
		}
	}
	for id, pane := range m.panes.Panes {
		checkPane(id, pane)
	}
	for i := range m.panes.Queue {
		pane := &m.panes.Queue[i].Pane
		checkPane(pane.ID, pane)
	}
}

func (d *statusDriver) apply(msg tea.Msg) {
	if msg == nil {
		return
	}
	_, cmd := d.m.Update(msg)
	d.observe()
	d.run(cmd)
}

func (d *statusDriver) pump(timeout time.Duration, until func() bool) {
	d.t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		d.observe()
		if until == nil || until() {
			return
		}
		select {
		case msg := <-d.msgs:
			d.apply(msg)
		case <-ticker.C:
		case <-timer.C:
			d.t.Fatalf("timed out waiting for status scenario condition: state=%s status=%q turnActive=%v queue=%d panes=%d blocks=%+v states=%v statuses=%v",
				d.m.agentState, d.m.status, d.m.turnActive, len(d.m.clientQueue), len(d.m.panes.Panes), chatBlocks(d.m), d.states, d.statuses)
		}
	}
}

func (d *statusDriver) drain(quiet time.Duration) {
	d.t.Helper()
	idle := time.NewTimer(quiet)
	defer idle.Stop()
	for {
		select {
		case msg := <-d.msgs:
			d.apply(msg)
			if !idle.Stop() {
				select {
				case <-idle.C:
				default:
				}
			}
			idle.Reset(quiet)
		case <-idle.C:
			return
		}
	}
}

func (d *statusDriver) submit(text string) {
	d.t.Helper()
	cmd := d.m.handleInput(text)
	if cmd == nil {
		d.t.Fatalf("submit %q produced no command; status=%q", text, d.m.status)
	}
	d.observe()
	d.run(cmd)
}

func (d *statusDriver) snapshotRefresh() {
	d.t.Helper()
	d.m.applyClientSnapshotMust(d.api, d.env.SessionID)
	d.observe()
}

func (d *statusDriver) waitChatContains(text string, timeout time.Duration) {
	d.t.Helper()
	d.pump(timeout, func() bool {
		return strings.Contains(chatAssistantText(d.m), text)
	})
}

func chatAssistantText(m *Model) string {
	var b strings.Builder
	for _, block := range chatBlocks(m) {
		if block.Kind == "message" && block.Role == "assistant" {
			b.WriteString(block.Content)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func markerBlocks(m *Model, marker string) []int {
	var out []int
	for i, block := range chatBlocks(m) {
		if block.Kind == "message" && block.Role == "assistant" && strings.Contains(block.Content, marker) {
			out = append(out, i)
		}
	}
	return out
}

func normalizeRendered(s string) string {
	return strings.Join(strings.Fields(ansi.Strip(s)), " ")
}

func assertNoFailureStates(t *testing.T, d *statusDriver, label string) {
	t.Helper()
	for _, state := range d.states {
		if state == "FAILED" || state == "ERROR" {
			t.Fatalf("%s observed failure state %q: states=%v statuses=%v", label, state, d.states, d.statuses)
		}
	}
}

func TestIsolatedStatusFlashLifecycle(t *testing.T) {
	env := startStatusEnv(t, 8*time.Millisecond, true)
	d := newStatusDriver(t, env)

	const firstPrompt = scripted.PromptStatusRun
	const secondPrompt = scripted.PromptTransientError
	d.submit(firstPrompt)

	// Wait for slow streamed text while the turn is active.
	d.waitChatContains("Starting the slow status scenario.", 10*time.Second)
	if !d.m.turnActive {
		t.Fatalf("turn inactive during streamed text; state=%s status=%q", d.m.agentState, d.m.status)
	}
	beforeState := d.m.agentState
	if beforeState != "STREAMING" {
		t.Fatalf("expected STREAMING agent state during slow stream, got %q (states=%v)", beforeState, d.states)
	}
	beforeBlocks := len(chatBlocks(d.m))

	// A full snapshot refresh in the middle of streaming must preserve the
	// active detailed state and the partial assistant text, without an overlay.
	d.snapshotRefresh()
	if d.m.agentState != "STREAMING" {
		t.Fatalf("snapshot refresh changed streaming state to %q (states=%v)", d.m.agentState, d.states)
	}
	if len(chatBlocks(d.m)) < beforeBlocks {
		t.Fatalf("snapshot refresh lost chat blocks: before=%d after=%d", beforeBlocks, len(chatBlocks(d.m)))
	}
	if users := chatRoleBlocks(d.m, "user"); len(users) != 1 || users[0].Content != firstPrompt {
		t.Fatalf("user chat altered by streaming snapshot refresh: %+v", users)
	}
	if !strings.Contains(chatAssistantText(d.m), "Starting the slow status scenario.") {
		t.Fatalf("snapshot refresh lost partial assistant text: %+v", chatBlocks(d.m))
	}

	// Queue a follow-up during the active turn; this drives the gateway's
	// normal queue/snapshot refresh path while the scripted provider streams
	// and executes real tools.
	d.submit(secondPrompt)
	d.pump(5*time.Second, func() bool {
		return len(d.m.clientQueue) > 0
	})
	if users := chatRoleBlocks(d.m, "user"); len(users) != 1 {
		t.Fatalf("queued prompt should not render as a scheduled user block yet: %+v", users)
	}

	// Exercise every real harmless tool round. load_tool reloads the MCP
	// integration status during the turn.
	d.waitChatContains("File and MCP load completed.", 10*time.Second)
	if !d.m.turnActive {
		t.Fatalf("first turn ended before MCP status refresh check")
	}
	d.snapshotRefresh()
	foundLoaded := false
	for _, status := range d.m.mcpStatuses {
		if status.Name == "statusdemo" {
			foundLoaded = true
			if status.State != "loaded" || status.ToolCount != 1 {
				t.Fatalf("MCP status should show loaded integration with one tool: %+v", status)
			}
		}
	}
	if !foundLoaded {
		t.Fatalf("MCP status refresh during load_tool did not expose statusdemo: %+v", d.m.mcpStatuses)
	}
	if d.m.overlay != "" || len(d.overlays) != 0 {
		t.Fatalf("background MCP refresh opened unsolicited overlay: overlay=%q history=%v", d.m.overlay, d.overlays)
	}
	if users := chatRoleBlocks(d.m, "user"); len(users) != 1 || users[0].Content != firstPrompt {
		t.Fatalf("MCP snapshot refresh altered user chat: %+v", users)
	}

	// Finish the first turn and let the queued transient-error follow-up retry
	// and complete.
	d.pump(15*time.Second, func() bool {
		text := chatAssistantText(d.m)
		return strings.Contains(text, "Status scenario turn 1 complete.") &&
			strings.Contains(text, "The provider retry succeeded and the turn completed.") &&
			!d.m.turnActive
	})
	d.drain(120 * time.Millisecond)

	assertNoFailureStates(t, d, "normal/transient lifecycle")
	if len(d.overlays) != 0 || d.m.overlay != "" {
		t.Fatalf("unsolicited overlays appeared during lifecycle: overlay=%q history=%v", d.m.overlay, d.overlays)
	}

	// Provider calls verify all tool rounds and the retry attempt happened.
	calls := env.Provider.Calls()
	toolRounds := map[int]bool{}
	transientAttempts := map[int]bool{}
	for _, call := range calls {
		if call.Turn == 1 {
			toolRounds[call.ToolResults] = true
		}
		if call.Turn == 2 && call.ToolResults == 0 {
			transientAttempts[call.Attempt] = true
		}
	}
	for _, results := range []int{0, 3, 5, 7} {
		if !toolRounds[results] {
			t.Fatalf("missing provider tool round with %d tool results: %+v", results, calls)
		}
	}
	if !transientAttempts[1] || !transientAttempts[2] {
		t.Fatalf("queued transient prompt did not retry: %+v", calls)
	}

	// Chat: user prompts preserved once each, assistant text separated by tool
	// rounds, and the provisional transient partial response removed on reset.
	users := chatRoleBlocks(d.m, "user")
	if len(users) != 2 || users[0].Content != firstPrompt || users[1].Content != secondPrompt {
		t.Fatalf("unexpected user blocks: %+v", users)
	}
	assistants := chatRoleBlocks(d.m, "assistant")
	if len(assistants) != 5 {
		t.Fatalf("expected 5 assistant blocks (4 tool-round blocks + recovered retry), got %d: %+v", len(assistants), assistants)
	}
	markers := []string{
		"Starting the slow status scenario.",
		"First tool round completed.",
		"File and MCP load completed.",
		"All real tool rounds completed.",
		"Recovered after the transient provider error.",
	}
	seenBlock := map[int]bool{}
	for _, marker := range markers {
		indices := markerBlocks(d.m, marker)
		if len(indices) != 1 {
			t.Fatalf("marker %q appeared in %d blocks: %+v", marker, len(indices), assistants)
		}
		if seenBlock[indices[0]] {
			t.Fatalf("assistant markers merged into one block: %+v", assistants)
		}
		seenBlock[indices[0]] = true
	}
	allAssistant := chatAssistantText(d.m)
	if strings.Contains(allAssistant, "Streaming before the transient provider error") ||
		strings.Contains(allAssistant, "provider connection drops here") {
		t.Fatalf("provisional transient response was not reset: %q", allAssistant)
	}
	for _, marker := range markers {
		if strings.Count(allAssistant, marker) != 1 {
			t.Fatalf("marker %q count=%d in assistant text %q", marker, strings.Count(allAssistant, marker), allAssistant)
		}
	}

	// All completed real tool panes remain completed and never reverted.
	expectedPanes := []layout.ID{
		"call-1-echo-a",
		"call-1-echo-b",
		"call-1-read-notes",
		"call-1-write-note",
		"call-1-read-note",
		"call-1-mcp-echo",
	}
	for _, id := range expectedPanes {
		pane := d.m.panes.Panes[id]
		if pane == nil {
			t.Fatalf("missing tool pane %s: panes=%v queue=%d", id, paneIDs(d.m.panes.Panes), len(d.m.panes.Queue))
		}
		if pane.Status != PaneCompleted {
			t.Fatalf("tool pane %s status=%v, want Completed", id, pane.Status)
		}
	}
	for id, pane := range d.m.panes.Panes {
		if id != ChatPaneID && pane.Status == PaneRunning {
			t.Fatalf("tool pane %s still RUNNING after completion: panes=%v", id, paneIDs(d.m.panes.Panes))
		}
	}
	if pane := d.m.panes.Panes["call-1-mcp-echo"]; pane == nil || !strings.Contains(pane.Content, "mcp echo turn 1") {
		t.Fatalf("real MCP tool pane missing output: %+v", pane)
	}
	if pane := d.m.panes.Panes["call-1-read-note"]; pane == nil || !strings.Contains(pane.Content, "written by the isolated scripted status harness") {
		t.Fatalf("written file read pane missing content: %+v", pane)
	}

	// Final MCP status after EndTurn is idle again, still without an overlay.
	d.snapshotRefresh()
	for _, status := range d.m.mcpStatuses {
		if status.Name == "statusdemo" && status.State != "idle" {
			t.Fatalf("MCP status should be idle after EndTurn: %+v", status)
		}
	}
	if d.m.overlay != "" || len(d.overlays) != 0 {
		t.Fatalf("final snapshot refresh opened overlay: overlay=%q history=%v", d.m.overlay, d.overlays)
	}

	// Rendered chat contains prompts and key responses at a generous height.
	chat := d.m.panes.Panes[ChatPaneID]
	rendered := normalizeRendered(renderPaneAt(chat, 120, 120, true, time.Now(), 0))
	for _, want := range []string{
		firstPrompt,
		secondPrompt,
		"Starting the slow status scenario.",
		"First tool round completed.",
		"Status scenario turn 1 complete.",
		"Recovered after the transient provider error.",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("rendered chat missing %q:\n%s", want, rendered)
		}
	}
	if strings.Contains(rendered, "Streaming before the transient provider error") {
		t.Fatalf("rendered chat retained provisional transient text:\n%s", rendered)
	}

	// A peer TUI attaching to the same session restores completed tool panes
	// from paged history and does not duplicate chat or reopen overlays.
	peer, err := NewClientModel(env.NewAPI(), env.SessionID)
	if err != nil {
		t.Fatalf("peer NewClientModel: %v", err)
	}
	defer peer.CloseClient()
	peer.Update(tea.WindowSizeMsg{Width: 120, Height: 45})
	if peer.overlay != "" {
		t.Fatalf("peer attach opened unsolicited overlay: %q", peer.overlay)
	}
	peerUsers := chatRoleBlocks(peer, "user")
	if len(peerUsers) != 2 || peerUsers[0].Content != firstPrompt || peerUsers[1].Content != secondPrompt {
		t.Fatalf("peer restored wrong user blocks: %+v", peerUsers)
	}
	peerText := chatAssistantText(peer)
	for _, marker := range markers {
		if strings.Count(peerText, marker) != 1 {
			t.Fatalf("peer restored assistant marker %q count=%d: %q", marker, strings.Count(peerText, marker), peerText)
		}
	}
	for _, id := range expectedPanes {
		pane := peer.panes.Panes[id]
		if pane == nil || pane.Status != PaneCompleted {
			t.Fatalf("peer restored tool pane %s as %+v, want Completed", id, pane)
		}
	}
	for id, pane := range peer.panes.Panes {
		if id != ChatPaneID && pane.Status == PaneRunning {
			t.Fatalf("peer restored tool pane %s as RUNNING: %v", id, paneIDs(peer.panes.Panes))
		}
	}
}

func TestSnapshotRestoreDoesNotReplayPersistedUnpublishedDelta(t *testing.T) {
	const turnKey = "history-turn-2"
	records := []client.HistoryRecord{
		{ID: "history-turn-1", Type: "user_message", Content: "earlier question"},
		{Type: "assistant_delta", TurnID: "history-turn-1", Content: "earlier answer"},
		{Type: "turn_completed", TurnID: "history-turn-1"},
		{ID: turnKey, Type: "user_message", Content: "current question"},
		{Type: "assistant_delta", TurnID: turnKey, Content: "prior tool round"},
		{Type: "tool_calls", TurnID: turnKey},
		{Type: "assistant_delta", TurnID: turnKey, Content: "pre-compaction"},
		{Type: "compaction", TurnID: turnKey},
		{Type: "assistant_delta", TurnID: turnKey, Content: "visible "},
		{Type: "assistant_delta", TurnID: turnKey, Content: "prefix"},
		{Type: "assistant_delta", TurnID: turnKey, Content: " pending delta"},
	}
	snapshot := client.Snapshot{
		ActiveTurnID:     "gateway-turn-2",
		ExecutionState:   gateway.ExecutionRunning,
		ActiveStreamText: "visible prefix",
		Sequence:         12,
		Messages:         []client.Message{{Role: "assistant", Content: "visible prefix"}},
	}

	trimmed := trimHistoryToSnapshotStream(records, snapshot)
	m := New(nil)
	m.restoreClientHistoryRecords(m.panes.Panes[ChatPaneID], trimmed)
	m.handleEvent(agent.Event{Type: agent.EventTextDelta, Text: " pending delta"})

	text := chatAssistantText(m)
	if strings.Count(text, "pending delta") != 1 {
		t.Fatalf("snapshot replay duplicated a persisted delta: %q", text)
	}
	if !strings.Contains(text, "earlier answer") || !strings.Contains(text, "visible prefix") {
		t.Fatalf("snapshot replay dropped committed assistant text: %q", text)
	}
}

func paneIDs(panes map[layout.ID]*Pane) []layout.ID {
	out := make([]layout.ID, 0, len(panes))
	for id := range panes {
		out = append(out, id)
	}
	return out
}

func TestIsolatedTransientProviderErrorRecoversWithoutFailure(t *testing.T) {
	env := startStatusEnv(t, 8*time.Millisecond, false)
	d := newStatusDriver(t, env)

	d.submit(scripted.PromptTransientError)
	d.waitChatContains("Streaming before the transient provider error.", 5*time.Second)
	d.pump(5*time.Second, func() bool {
		return d.m.agentState == "WAITING" || strings.Contains(chatAssistantText(d.m), "Recovered after the transient provider error.")
	})
	if !d.m.turnActive {
		t.Fatalf("turn ended unexpectedly during transient retry: state=%s status=%q", d.m.agentState, d.m.status)
	}
	d.snapshotRefresh()
	// Snapshot refresh during retry must preserve the active state, not force
	// THINKING or FAILED.
	if d.m.agentState != "WAITING" && d.m.agentState != "THINKING" && d.m.agentState != "STREAMING" {
		t.Fatalf("snapshot refresh during retry set state=%q (states=%v)", d.m.agentState, d.states)
	}

	d.pump(15*time.Second, func() bool {
		return strings.Contains(chatAssistantText(d.m), "The provider retry succeeded and the turn completed.") && !d.m.turnActive
	})
	d.drain(100 * time.Millisecond)

	assertNoFailureStates(t, d, "transient retry")
	if len(d.overlays) != 0 || d.m.overlay != "" {
		t.Fatalf("transient recovery opened overlay: overlay=%q history=%v", d.m.overlay, d.overlays)
	}
	assistants := chatRoleBlocks(d.m, "assistant")
	if len(assistants) != 1 || !strings.Contains(assistants[0].Content, "Recovered after the transient provider error.") {
		t.Fatalf("expected only the recovered assistant block, got %+v", assistants)
	}
	if strings.Contains(chatAssistantText(d.m), "Streaming before the transient provider error.") {
		t.Fatalf("provisional response not reset after retry: %+v", assistants)
	}
	users := chatRoleBlocks(d.m, "user")
	if len(users) != 1 || users[0].Content != scripted.PromptTransientError {
		t.Fatalf("unexpected user blocks: %+v", users)
	}
	attempts := 0
	for _, call := range env.Provider.Calls() {
		if call.Turn == 1 && call.ToolResults == 0 {
			attempts++
		}
	}
	if attempts != 2 {
		t.Fatalf("expected exactly 2 provider attempts for transient error, got %d: %+v", attempts, env.Provider.Calls())
	}
	rendered := normalizeRendered(d.m.View())
	if !strings.Contains(rendered, scripted.PromptTransientError) || !strings.Contains(rendered, "Recovered after the transient provider error.") {
		t.Fatalf("rendered TUI missing transient recovery chat:\n%s", rendered)
	}
	if strings.Contains(rendered, "Streaming before the transient provider error.") {
		t.Fatalf("rendered TUI retained provisional transient text:\n%s", rendered)
	}
}

func TestIsolatedCancellationAndRecovery(t *testing.T) {
	env := startStatusEnv(t, 8*time.Millisecond, false)
	d := newStatusDriver(t, env)

	d.submit(scripted.PromptCancellation)
	d.waitChatContains("Streaming the cancellation scenario slowly.", 5*time.Second)
	if !d.m.turnActive {
		t.Fatalf("cancellation scenario ended before cancel; state=%s status=%q", d.m.agentState, d.m.status)
	}
	d.submit("/cancel")
	d.pump(8*time.Second, func() bool {
		return d.m.agentState == "CANCELLED" && !d.m.turnActive
	})
	d.drain(120 * time.Millisecond)
	if d.m.status != "turn cancelled" {
		t.Fatalf("cancelled turn status=%q, want turn cancelled (statuses=%v)", d.m.status, d.statuses)
	}
	beforeState := d.m.agentState
	beforeStatus := d.m.status
	for i := 0; i < 3; i++ {
		d.snapshotRefresh()
		if d.m.agentState != beforeState || d.m.status != beforeStatus {
			t.Fatalf("snapshot refresh destabilized cancelled state: state=%s status=%q", d.m.agentState, d.m.status)
		}
	}
	assertNoFailureStates(t, d, "cancellation")
	if len(d.overlays) != 0 || d.m.overlay != "" {
		t.Fatalf("cancellation opened overlay: overlay=%q history=%v", d.m.overlay, d.overlays)
	}
	// Give the paused queue a new turn and verify recovery completes normally.
	d.submit("/queue resume")
	d.pump(5*time.Second, func() bool {
		return !d.m.clientQueuePaused
	})
	d.submit(scripted.PromptTransientError)
	d.pump(15*time.Second, func() bool {
		return strings.Contains(chatAssistantText(d.m), "The provider retry succeeded and the turn completed.") && !d.m.turnActive
	})
	d.drain(100 * time.Millisecond)
	assertNoFailureStates(t, d, "cancellation recovery")
	users := chatRoleBlocks(d.m, "user")
	if len(users) != 2 || users[0].Content != scripted.PromptCancellation || users[1].Content != scripted.PromptTransientError {
		t.Fatalf("unexpected chat after cancel recovery: %+v", users)
	}
	if !strings.Contains(chatAssistantText(d.m), "Streaming the cancellation scenario slowly.") {
		t.Fatalf("cancelled partial stream lost from chat: %+v", chatBlocks(d.m))
	}
	if strings.Contains(chatAssistantText(d.m), "Streaming before the transient provider error.") {
		t.Fatalf("provisional transient response not reset on recovery: %+v", chatBlocks(d.m))
	}
}

func TestIsolatedProviderFailureEndsStableAndActionable(t *testing.T) {
	env := startStatusEnv(t, 8*time.Millisecond, false)
	d := newStatusDriver(t, env)

	d.submit(scripted.PromptFailure)
	d.pump(10*time.Second, func() bool {
		return d.m.agentState == "FAILED" && !d.m.turnActive
	})
	d.drain(120 * time.Millisecond)
	if d.m.agentState != "FAILED" {
		t.Fatalf("provider failure did not end FAILED: state=%q status=%q states=%v", d.m.agentState, d.m.status, d.states)
	}
	failureStatus := d.m.status
	for _, want := range []string{"HTTP 401", "simulated provider failure", "invalid credentials", "API key"} {
		if !strings.Contains(failureStatus, want) {
			t.Fatalf("failure status not actionable, missing %q: %q", want, failureStatus)
		}
	}
	if !strings.Contains(chatAssistantText(d.m), "Streaming before the simulated provider failure.") {
		t.Fatalf("partial failure stream not preserved in chat: %+v", chatBlocks(d.m))
	}

	// Repeated snapshot refreshes and rendered views must keep the failure
	// state stable and actionable with no ERROR/THINKING oscillation.
	for i := 0; i < 4; i++ {
		d.snapshotRefresh()
		if d.m.agentState != "FAILED" || d.m.status != failureStatus {
			t.Fatalf("snapshot refresh #%d destabilized failure state: state=%s status=%q", i, d.m.agentState, d.m.status)
		}
		view := ansi.Strip(d.m.View())
		if !strings.Contains(view, "invalid credentials") && !strings.Contains(view, "simulated provider failure") {
			t.Fatalf("rendered failure view missing actionable error:\n%s", view)
		}
		if strings.Contains(view, "ERROR") && strings.Contains(view, "THINKING") {
			t.Fatalf("rendered failure view oscillated error/thinking:\n%s", view)
		}
	}
	states := append([]string(nil), d.states...)
	failures := 0
	seenFailed := false
	for _, state := range states {
		if state == "FAILED" {
			failures++
			seenFailed = true
			continue
		}
		if seenFailed && (state == "THINKING" || state == "ERROR" || state == "WAITING") {
			t.Fatalf("state oscillated after failure: %v", states)
		}
	}
	if failures != 1 {
		t.Fatalf("expected a single stable FAILED state transition, got %d: %v", failures, states)
	}
	if len(d.overlays) != 0 || d.m.overlay != "" {
		t.Fatalf("provider failure opened overlay: overlay=%q history=%v", d.m.overlay, d.overlays)
	}

	// Queue resume then a new prompt recovers normally from the paused queue.
	d.submit("/queue resume")
	d.pump(5*time.Second, func() bool {
		return !d.m.clientQueuePaused
	})
	d.submit(scripted.PromptTransientError)
	d.pump(15*time.Second, func() bool {
		return strings.Contains(chatAssistantText(d.m), "The provider retry succeeded and the turn completed.") && !d.m.turnActive
	})
	d.drain(100 * time.Millisecond)
	if d.m.agentState == "FAILED" {
		t.Fatalf("state remained FAILED after recovery turn: status=%q", d.m.status)
	}
	users := chatRoleBlocks(d.m, "user")
	if len(users) != 2 || users[0].Content != scripted.PromptFailure || users[1].Content != scripted.PromptTransientError {
		t.Fatalf("unexpected users after failure recovery: %+v", users)
	}
}

func TestQueuedToolsGainCapacityWhenEarlierToolsFinish(t *testing.T) {
	m := New(nil)
	m.width, m.height = 80, 24
	m.panes.Width, m.panes.Height = 80, 24
	m.panes.Max = 2 // chat + one visible tool pane
	start := func(id string) *agent.ToolCall {
		call := &agent.ToolCall{ID: id, Name: "echo", Arguments: []byte(`{"message":"queued"}`)}
		m.handleEvent(agent.Event{Type: agent.EventToolStarted, Call: call, ToolName: "echo"})
		return call
	}
	finish := func(call *agent.ToolCall, output string) {
		m.handleEvent(agent.Event{Type: agent.EventToolCompleted, Call: call, ToolName: "echo", Output: output})
	}

	first := start("call-capacity-1")
	second := start("call-capacity-2")
	third := start("call-capacity-3")
	if panes := m.panes.Panes; panes[layout.ID("call-capacity-1")] == nil || panes[layout.ID("call-capacity-1")].Status != PaneRunning {
		t.Fatalf("first running tool pane should be visible: %+v", panes[layout.ID("call-capacity-1")])
	}
	if len(m.panes.Queue) != 2 {
		t.Fatalf("expected two queued running tool panes, queue=%d panes=%v", len(m.panes.Queue), paneIDs(m.panes.Panes))
	}
	if m.status != "tool pane queued: echo" {
		t.Fatalf("queued tool status=%q", m.status)
	}

	// Completing the visible tool frees capacity for the first queued tool,
	// which must become visible and keep RUNNING.
	finish(first, "first ok")
	if pane := m.panes.Panes[layout.ID("call-capacity-1")]; pane != nil && pane.Status == PaneRunning {
		t.Fatalf("completed tool pane reverted to running: %+v", pane)
	}
	secondPane := m.panes.Panes[layout.ID("call-capacity-2")]
	if secondPane == nil || secondPane.Status != PaneRunning {
		t.Fatalf("queued tool did not gain capacity and become running: panes=%v queue=%d", paneIDs(m.panes.Panes), len(m.panes.Queue))
	}
	if len(m.panes.Queue) != 1 || m.panes.Queue[0].Pane.ID != layout.ID("call-capacity-3") {
		t.Fatalf("expected third tool still queued, queue=%+v", m.panes.Queue)
	}

	finish(second, "second ok")
	thirdPane := m.panes.Panes[layout.ID("call-capacity-3")]
	if thirdPane == nil || thirdPane.Status != PaneRunning {
		t.Fatalf("second queued tool did not gain capacity: panes=%v queue=%d", paneIDs(m.panes.Panes), len(m.panes.Queue))
	}
	if len(m.panes.Queue) != 0 {
		t.Fatalf("queue should be empty after capacity drained: %+v", m.panes.Queue)
	}
	finish(third, "third ok")
	thirdPane = m.panes.Panes[layout.ID("call-capacity-3")]
	if thirdPane == nil || thirdPane.Status != PaneCompleted || !strings.Contains(thirdPane.Content, "third ok") {
		t.Fatalf("last tool did not complete after gaining capacity: %+v", thirdPane)
	}
}
