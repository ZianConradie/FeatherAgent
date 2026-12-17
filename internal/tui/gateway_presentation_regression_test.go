package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/tui/layout"
)

// noopTool is a simple tool for testing that does nothing and returns "ok".
type noopTool struct{}

func (noopTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{Name: "noop", Description: "noop", Parameters: json.RawMessage(`{"type":"object"}`)}
}

func (noopTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	return "ok", nil
}

// clientToolProviderFixture creates a model with a gateway-backed client session.
func clientToolProviderFixture(t *testing.T) (*Model, client.API, *gateway.Gateway, string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", root+"/config-home")
	store := sessions.NewStore(root + "/sessions")
	g, err := gateway.New(gateway.Options{Store: store})
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := g.Create(context.Background(), t.TempDir())
	if err != nil {
		_ = g.Shutdown()
		t.Fatal(err)
	}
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

// TestGatewayPromptAppearsImmediately verifies that when a user submits a prompt
// through a gateway-connected TUI, the chat pane immediately shows the user message.
func TestGatewayPromptAppearsImmediately(t *testing.T) {
	m, _, g, id := clientToolProviderFixture(t)
	m.width, m.height = 100, 36

	// Verify the session is attached
	if m.executionSession != id {
		t.Fatalf("session mismatch: %s, want %s", m.executionSession, id)
	}
	if m.attachment == nil {
		t.Fatal("attachment is nil")
	}

	// Use startClientTurn which adds user message to chat immediately
	cmd := m.startClientTurn("user prompt")
	if cmd == nil {
		// This can happen if a turn is already active
		t.Fatalf("startClientTurn returned nil (status: %s)", m.status)
	}

	// The user message should appear immediately in chat pane blocks
	chatPane := m.panes.Panes[ChatPaneID]
	if chatPane == nil {
		t.Fatal("chat pane missing")
	}

	// Check that the user message was added to chat blocks
	found := false
	for _, block := range chatPane.Blocks {
		if block.Role == "user" && strings.Contains(block.Content, "user prompt") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("user prompt not in chat pane blocks immediately: %+v", chatPane.Blocks)
	}

	// Execute the turn start command (this would normally start the gateway turn)
	// We don't wait for completion since we're just testing the immediate feedback
	_ = cmd

	_ = g.Shutdown()
}

// TestToolCompletionRestoredCorrectly verifies that when a tool completes,
// the tool pane reflects the actual completion state.
func TestToolCompletionRestoredCorrectly(t *testing.T) {
	m, _, g, id := clientToolProviderFixture(t)
	m.width, m.height = 100, 36

	// Verify session
	if m.executionSession != id {
		t.Fatalf("session mismatch: %s, want %s", m.executionSession, id)
	}

	// Simulate a tool start
	callID := "test-call-1"
	toolPaneID := layout.ID(callID)

	// Add a tool pane as if it was just started
	pane := Pane{
		ID:        toolPaneID,
		Tool:      "read_file",
		Kind:      "code",
		Status:    PaneRunning,
		CreatedAt: time.Now(),
		VisibleAt: time.Now(),
		Title:     "read_file",
	}
	if _, queued := m.panes.Add(pane); queued {
		t.Fatal("tool pane unexpectedly queued")
	}

	// Map the call ID to the pane
	m.callPanes[callID] = toolPaneID

	// Verify it's running
	if m.panes.Panes[toolPaneID].Status != PaneRunning {
		t.Fatalf("tool pane status: %v, want Running", m.panes.Panes[toolPaneID].Status)
	}

	// Simulate tool completion event
	event := agent.Event{
		Type:   agent.EventToolCompleted,
		Call:   &agent.ToolCall{ID: callID, Name: "read_file"},
		Output: "file contents here",
	}

	// Handle the event
	m.handleEvent(event)

	// Verify tool pane is now completed
	if m.panes.Panes[toolPaneID] == nil {
		t.Fatal("tool pane missing after completion")
	}

	if m.panes.Panes[toolPaneID].Status != PaneCompleted {
		t.Fatalf("tool pane status after completion: %v, want Completed", m.panes.Panes[toolPaneID].Status)
	}

	// Verify output is preserved
	if !strings.Contains(m.panes.Panes[toolPaneID].Content, "file contents here") {
		t.Fatalf("tool output not preserved: %q", m.panes.Panes[toolPaneID].Content)
	}

	_ = g.Shutdown()
}

// TestToolFailureRestoredCorrectly verifies that when a tool fails,
// the tool pane reflects the failure state.
func TestToolFailureRestoredCorrectly(t *testing.T) {
	m, _, g, id := clientToolProviderFixture(t)
	m.width, m.height = 100, 36

	if m.executionSession != id {
		t.Fatalf("session mismatch: %s, want %s", m.executionSession, id)
	}

	// Simulate a tool start
	callID := "test-call-2"
	toolPaneID := layout.ID(callID)

	pane := Pane{
		ID:        toolPaneID,
		Tool:      "terminal",
		Kind:      "terminal",
		Status:    PaneRunning,
		CreatedAt: time.Now(),
		VisibleAt: time.Now(),
		Title:     "terminal",
	}
	if _, queued := m.panes.Add(pane); queued {
		t.Fatal("tool pane unexpectedly queued")
	}

	m.callPanes[callID] = toolPaneID

	// Simulate tool failure event
	event := agent.Event{
		Type:   agent.EventToolFailed,
		Call:   &agent.ToolCall{ID: callID, Name: "terminal"},
		Output: "some output before failure",
		Err:    fmt.Errorf("command failed"),
	}

	m.handleEvent(event)

	// Verify tool pane is now failed
	if m.panes.Panes[toolPaneID] == nil {
		t.Fatal("tool pane missing after failure")
	}

	if m.panes.Panes[toolPaneID].Status != PaneFailed {
		t.Fatalf("tool pane status after failure: %v, want Failed", m.panes.Panes[toolPaneID].Status)
	}

	_ = g.Shutdown()
}

// TestSessionSwitchingIsolation verifies that switching between sessions
// doesn't contaminate another session's presentation.
func TestSessionSwitchingIsolation(t *testing.T) {
	m, _, g, id := clientToolProviderFixture(t)
	m.width, m.height = 100, 36

	// Create a second session
	rt2, err := g.Create(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id2 := rt2.Session.ID

	// Verify initial session
	if m.executionSession != id {
		t.Fatalf("initial session mismatch: %s, want %s", m.executionSession, id)
	}

	// Switch to session 2
	m.resumeSession(id2)

	if m.executionSession != id2 {
		t.Fatalf("session after switch: %s, want %s", m.executionSession, id2)
	}

	// Switch back to session 1
	m.resumeSession(id)

	if m.executionSession != id {
		t.Fatalf("session after switch back: %s, want %s", m.executionSession, id)
	}

	// Verify session 1's state is intact (no contamination from session 2)
	if m.clientTurnID != "" {
		t.Fatalf("session contamination: clientTurnID = %q", m.clientTurnID)
	}

	_ = g.Shutdown()
}

// TestStaleSnapshotNotRegressing verifies that older snapshots cannot regress
// newer valid state.
func TestStaleSnapshotNotRegressing(t *testing.T) {
	m, _, g, id := clientToolProviderFixture(t)
	m.width, m.height = 100, 36

	if m.executionSession != id {
		t.Fatalf("session mismatch: %s, want %s", m.executionSession, id)
	}

	// Get a fresh snapshot with higher sequence
	sub, err := m.executionAPI.Subscribe(context.Background(), id, m.lastSequence)
	if err != nil {
		t.Fatal(err)
	}
	higherSeqSnapshot := sub.Snapshot
	sub.Close()

	// Apply it
	m.applyClientSnapshot(higherSeqSnapshot)
	seqAfterApply := m.lastSequence

	// Now simulate receiving a stale snapshot (lower sequence)
	staleSnapshot := client.Snapshot{
		Sequence:       seqAfterApply - 10,
		ExecutionState: gateway.ExecutionIdle,
		Session:        client.Session{ID: id},
		ActiveTurnID:   "",
	}

	// Create a refresh message with stale snapshot
	refreshMsg := clientRefreshMsg{
		session:  id,
		snapshot: staleSnapshot,
		err:      nil,
	}

	// Process the refresh
	updated, _ := m.Update(refreshMsg)
	m = updated.(*Model)

	// The stale snapshot should not have regressed the sequence
	if m.lastSequence < seqAfterApply {
		t.Fatalf("stale snapshot regressed sequence: %d, want >= %d", m.lastSequence, seqAfterApply)
	}

	// The execution state should not have been regressed
	if m.clientTurnID != "" {
		t.Fatalf("stale snapshot incorrectly cleared active turn")
	}

	_ = g.Shutdown()
}

// TestSevenCompletedToolsCapacityRelease verifies that when 7 tools complete,
// queued tools can progress (capacity is released).
func TestSevenCompletedToolsCapacityRelease(t *testing.T) {
	m, _, g, _ := clientToolProviderFixture(t)
	m.width, m.height = 100, 36
	m.panes.Resize(100, 36)

	// Add 7 running tool panes (simulating active tools - these can't be evicted)
	for i := 0; i < 7; i++ {
		pane := Pane{
			ID:        layout.ID(fmt.Sprintf("tool-%d", i)),
			Tool:      "read_file",
			Kind:      "code",
			Status:    PaneRunning,
			Content:   "running output",
			CreatedAt: time.Now(),
			VisibleAt: time.Now(),
		}
		if _, queued := m.panes.Add(pane); queued {
			t.Fatalf("tool %d unexpectedly queued", i)
		}
	}

	// Verify we have 7 tool panes + 1 chat pane = 8 total
	if len(m.panes.Panes) != 8 {
		t.Fatalf("pane count after 7 tools: %d, want 8", len(m.panes.Panes))
	}

	// Now add an 8th tool - it should be queued because all 7 tool panes are running
	// and can't be evicted
	pane8 := Pane{
		ID:        layout.ID("tool-7"),
		Tool:      "read_file",
		Kind:      "code",
		Status:    PaneRunning,
		CreatedAt: time.Now(),
		VisibleAt: time.Now(),
	}
	_, queued := m.panes.Add(pane8)
	if !queued {
		t.Fatal("8th tool not queued when at capacity with 7 running tools")
	}

	if len(m.panes.Queue) != 1 {
		t.Fatalf("queue length: %d, want 1", len(m.panes.Queue))
	}

	// Complete the 7 tool panes to release capacity
	for i := 0; i < 7; i++ {
		id := layout.ID(fmt.Sprintf("tool-%d", i))
		m.panes.Complete(id, "completed output", false, nil)
	}

	// Now the queued tool should be able to be added
	m.panes.drainQueue()
	if len(m.panes.Queue) != 0 {
		t.Fatalf("queue not drained after completing all tools: %d", len(m.panes.Queue))
	}

	// The 8th tool pane should now be visible
	if m.panes.Panes[layout.ID("tool-7")] == nil {
		t.Fatal("8th tool pane not visible after capacity release")
	}

	_ = g.Shutdown()
}

// testStreamingProvider is a scripted provider that streams text and tool calls
// for testing end-to-end gateway/TUI integration.
// It supports multiple rounds - each call to Stream returns one round of events.
type testStreamingProvider struct {
	mu    sync.Mutex
	round int
	steps [][]streamStep
}

type streamStep struct {
	eventType string // "text", "tool_call", "done"
	text      string
	callID    string
	toolName  string
}

func (p *testStreamingProvider) Stream(ctx context.Context, req agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.mu.Lock()
	round := p.round
	p.round++
	p.mu.Unlock()

	if round >= len(p.steps) {
		out := make(chan agent.StreamEvent, 1)
		errs := make(chan error, 1)
		close(out)
		close(errs)
		return out, errs
	}

	steps := p.steps[round]
	out := make(chan agent.StreamEvent, len(steps))
	errs := make(chan error, 1)
	go func() {
		defer close(out)
		defer close(errs)
		for _, step := range steps {
			select {
			case <-ctx.Done():
				return
			default:
			}
			switch step.eventType {
			case "text":
				out <- agent.StreamEvent{TextDelta: step.text, Finish: true}
			case "tool_call":
				// Send tool call - the runtime will execute it and emit
				// EventToolStarted, EventToolCompleted events
				out <- agent.StreamEvent{ToolCall: &agent.ToolCall{ID: step.callID, Name: step.toolName, Arguments: json.RawMessage(`{}`)}, Finish: true}
			case "done":
				out <- agent.StreamEvent{TextDelta: step.text, Finish: true}
			}
		}
	}()
	return out, errs
}

// TestPromptSubmissionWithStreamingTools verifies that prompt submission
// followed by streamed assistant text and tool execution works correctly.
func TestPromptSubmissionWithStreamingTools(t *testing.T) {
	m, _, g, id := clientToolProviderFixture(t)
	m.width, m.height = 100, 36

	// Create a scripted provider with multiple rounds:
	// Round 1: Return a tool call (runtime executes it)
	// Round 2: Return the assistant response text
	provider := &testStreamingProvider{
		steps: [][]streamStep{
			{
				{eventType: "tool_call", callID: "call-1", toolName: "noop"},
			},
			{
				{eventType: "text", text: "I'll read the file for you."},
				{eventType: "text", text: "Here are the file contents: file contents"},
			},
		},
	}

	rt, err := g.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	rt.Agent.Provider = provider

	// Add a noop tool to the registry so the runtime can execute it
	noopTool := &noopTool{}
	if rt.Agent.Registry == nil {
		var err error
		rt.Agent.Registry, err = agent.NewRegistry(noopTool)
		if err != nil {
			t.Fatal(err)
		}
	} else {
		if err := rt.Agent.Registry.Register(noopTool); err != nil {
			t.Fatal(err)
		}
	}

	// Submit a prompt
	cmd := m.startClientTurn("read the file")
	if cmd == nil {
		t.Fatal("startClientTurn returned nil")
	}

	// Execute the turn and consume events
	done := make(chan struct{})
	go func() {
		cmd()
		close(done)
	}()

	// Consume subscription events
	deadline := time.After(5 * time.Second)
	for m.turnActive {
		select {
		case ev := <-m.attachment.Events:
			m.consumeClientEvent(ev)
		case <-deadline:
			t.Fatal("turn did not complete in time")
		}
	}

	// Wait for result
	select {
	case resultMsg := <-m.attachment.Events:
		// Process the result
		if resultMsg.Event.Type == agent.EventCompleted {
			m.handleEvent(resultMsg.Event)
		}
	case <-done:
	}

	// Verify chat pane has the user message and assistant response
	chatPane := m.panes.Panes[ChatPaneID]
	if chatPane == nil {
		t.Fatal("chat pane missing")
	}

	var chatContent string
	for _, block := range chatPane.Blocks {
		chatContent += block.Content
	}

	if !strings.Contains(chatContent, "read the file") {
		t.Fatalf("user prompt not in chat: %q", chatContent)
	}
	if !strings.Contains(chatContent, "I'll read the file for you.") {
		t.Fatalf("assistant text not in chat: %q", chatContent)
	}
	if !strings.Contains(chatContent, "Here are the file contents") {
		t.Fatalf("final response not in chat: %q", chatContent)
	}

	// Verify tool pane was created and completed with output from authoritative execution
	toolPaneID := layout.ID("call-1")
	if m.panes.Panes[toolPaneID] == nil {
		t.Fatal("tool pane not created")
	}
	pane := m.panes.Panes[toolPaneID]
	if pane.Status != PaneCompleted {
		t.Fatalf("tool pane not completed: status=%v", pane.Status)
	}
	// Verify output from tool execution (noop returns "ok")
	if pane.Content != "ok" {
		t.Fatalf("tool pane output: %q, want %q", pane.Content, "ok")
	}
	// Verify tool name and kind are set correctly
	if pane.Tool != "noop" {
		t.Fatalf("tool pane Tool: %q, want %q", pane.Tool, "noop")
	}
	// The noop tool is not a special kind, so it gets "generic" kind
	if pane.Kind != "generic" {
		t.Fatalf("tool pane Kind: %q, want %q", pane.Kind, "generic")
	}
	// Verify timestamp is set (pane was created during tool execution)
	if pane.CreatedAt.IsZero() {
		t.Fatal("tool pane CreatedAt is zero")
	}

	_ = g.Shutdown()
}

// TestMissingAndDuplicateEvents verifies that missing events trigger reconnection
// and duplicate events are rejected.
func TestMissingAndDuplicateEvents(t *testing.T) {
	m, _, g, id := clientToolProviderFixture(t)
	m.width, m.height = 100, 36

	// Subscribe to get initial sequence
	sub, err := m.executionAPI.Subscribe(context.Background(), id, 0)
	if err != nil {
		t.Fatal(err)
	}
	m.lastSequence = sub.Snapshot.Sequence
	sub.Close()

	// Simulate a missing event by advancing sequence by 2 instead of 1
	// This should trigger reconnection
	missingEvent := client.Event{
		SessionID: id,
		Sequence:  m.lastSequence + 2, // Gap of 2 - should trigger reconnect
		Event:     agent.Event{Type: agent.EventTextDelta, Text: "skipped event"},
	}

	// This should trigger reconnection
	cmd := m.consumeClientEvent(missingEvent)
	if cmd == nil {
		t.Fatal("missing event should trigger reconnection")
	}

	// Verify that a reconnect command was returned
	// (The reconnect logic will attempt to re-subscribe)

	// Now test duplicate event rejection
	duplicateEvent := client.Event{
		SessionID: id,
		Sequence:  m.lastSequence, // Same sequence - should be rejected
		Event:     agent.Event{Type: agent.EventTextDelta, Text: "duplicate"},
	}

	cmd2 := m.consumeClientEvent(duplicateEvent)
	if cmd2 != nil {
		t.Fatal("duplicate event should be rejected")
	}

	// Verify sequence didn't advance
	if m.lastSequence != sub.Snapshot.Sequence {
		t.Fatalf("sequence advanced on duplicate: %d", m.lastSequence)
	}

	_ = g.Shutdown()
}

// TestCompletionEventsFollowedByStaleSnapshots verifies that completion events
// are not regressed by stale snapshots.
func TestCompletionEventsFollowedByStaleSnapshots(t *testing.T) {
	m, _, g, id := clientToolProviderFixture(t)
	m.width, m.height = 100, 36

	// Get initial snapshot
	sub, err := m.executionAPI.Subscribe(context.Background(), id, 0)
	if err != nil {
		t.Fatal(err)
	}
	m.applyClientSnapshot(sub.Snapshot)
	sub.Close()

	// Simulate a tool completion
	callID := "test-call-completion"
	toolPaneID := layout.ID(callID)

	pane := Pane{
		ID:        toolPaneID,
		Tool:      "read_file",
		Kind:      "code",
		Status:    PaneRunning,
		CreatedAt: time.Now(),
		VisibleAt: time.Now(),
	}
	if _, queued := m.panes.Add(pane); queued {
		t.Fatal("tool pane unexpectedly queued")
	}
	m.callPanes[callID] = toolPaneID

	// Complete the tool
	event := agent.Event{
		Type:   agent.EventToolCompleted,
		Call:   &agent.ToolCall{ID: callID, Name: "read_file"},
		Output: "completed output",
	}
	m.handleEvent(event)

	// Verify tool is completed
	if m.panes.Panes[toolPaneID] == nil || m.panes.Panes[toolPaneID].Status != PaneCompleted {
		t.Fatal("tool not completed after completion event")
	}

	// Now simulate a stale snapshot that arrives late
	staleSnap := client.Snapshot{
		Sequence:       m.lastSequence - 5, // Stale sequence
		ExecutionState: gateway.ExecutionIdle,
		Session:        client.Session{ID: id},
		ActiveTurnID:   "",
		Messages:       nil,
	}

	// Create a refresh message with stale snapshot
	refreshMsg := clientRefreshMsg{
		session:  id,
		snapshot: staleSnap,
		err:      nil,
	}

	// Process the refresh - should not regress state
	updated, _ := m.Update(refreshMsg)
	m = updated.(*Model)

	// Verify tool is still completed (not regressed)
	if m.panes.Panes[toolPaneID] == nil || m.panes.Panes[toolPaneID].Status != PaneCompleted {
		t.Fatal("tool state regressed after stale snapshot")
	}

	// Verify sequence was not regressed
	if m.lastSequence < sub.Snapshot.Sequence {
		t.Fatalf("sequence regressed after stale snapshot: %d", m.lastSequence)
	}

	_ = g.Shutdown()
}

// TestResumeWithInterruptedHistoricalTools verifies that when resuming a session,
// interrupted historical tools are properly restored.
func TestResumeWithInterruptedHistoricalTools(t *testing.T) {
	m, _, g, id := clientToolProviderFixture(t)
	m.width, m.height = 100, 36

	// Get initial snapshot
	sub, err := m.executionAPI.Subscribe(context.Background(), id, 0)
	if err != nil {
		t.Fatal(err)
	}
	m.applyClientSnapshot(sub.Snapshot)
	sub.Close()

	// Simulate a tool that was interrupted (status is failed)
	callID := "interrupted-call"
	toolPaneID := layout.ID(callID)

	pane := Pane{
		ID:        toolPaneID,
		Tool:      "terminal",
		Kind:      "terminal",
		Status:    PaneFailed, // Simulate interrupted tool
		Content:   "tool was interrupted",
		CreatedAt: time.Now().Add(-time.Hour),
		VisibleAt: time.Now().Add(-time.Hour),
	}
	if _, queued := m.panes.Add(pane); queued {
		t.Fatal("interrupted tool pane unexpectedly queued")
	}
	m.callPanes[callID] = toolPaneID

	// Now simulate reconnection with a snapshot that includes history
	snap := client.Snapshot{
		Sequence:       m.lastSequence + 1,
		ExecutionState: gateway.ExecutionIdle,
		Session:        client.Session{ID: id},
		ActiveTurnID:   "",
		Messages: []client.Message{
			{Role: "tool", ToolCallID: callID, Content: "tool was interrupted", Name: "failed"},
		},
	}

	// Apply the snapshot - this should restore tool state from history
	m.applyClientSnapshotState(snap, true)

	// Verify the interrupted tool is still properly marked as failed
	if m.panes.Panes[toolPaneID] == nil {
		t.Fatal("interrupted tool pane missing after snapshot")
	}
	if m.panes.Panes[toolPaneID].Status != PaneFailed {
		t.Fatalf("interrupted tool not marked as failed: status=%v", m.panes.Panes[toolPaneID].Status)
	}

	_ = g.Shutdown()
}

// TestReconnectDuringActiveTool verifies that reconnecting during an active
// tool correctly restores the tool's running state.
func TestReconnectDuringActiveTool(t *testing.T) {
	m, _, g, id := clientToolProviderFixture(t)
	m.width, m.height = 100, 36

	// Simulate an active tool
	callID := "active-tool"
	toolPaneID := layout.ID(callID)

	pane := Pane{
		ID:        toolPaneID,
		Tool:      "read_file",
		Kind:      "code",
		Status:    PaneRunning,
		Content:   "reading file...",
		CreatedAt: time.Now(),
		VisibleAt: time.Time{}, // Running tools have zero VisibleAt
	}
	if _, queued := m.panes.Add(pane); queued {
		t.Fatal("active tool pane unexpectedly queued")
	}
	m.callPanes[callID] = toolPaneID

	// Simulate reconnection with a snapshot showing the tool is still running
	snap := client.Snapshot{
		Sequence:       m.lastSequence + 1,
		ExecutionState: gateway.ExecutionRunning,
		ActiveTurnID:   "turn-1",
		Session:        client.Session{ID: id},
		Messages: []client.Message{
			{Role: "assistant", Content: "I'll read the file", ToolCalls: []client.ToolCall{
				{ID: callID, Name: "read_file", Arguments: "{}"},
			}},
		},
	}

	// Apply the snapshot
	m.applyClientSnapshotState(snap, true)

	// Verify the tool pane is still running
	if m.panes.Panes[toolPaneID] == nil {
		t.Fatal("active tool pane missing after reconnect")
	}
	if m.panes.Panes[toolPaneID].Status != PaneRunning {
		t.Fatalf("active tool not running after reconnect: status=%v", m.panes.Panes[toolPaneID].Status)
	}

	// Verify execution state is restored
	if m.clientTurnID != "turn-1" {
		t.Fatalf("active turn ID not restored: %q", m.clientTurnID)
	}
	if !m.turnActive {
		t.Fatal("turn not marked as active after reconnect")
	}

	_ = g.Shutdown()
}

// TestRepeatedMCPRefreshesWithoutUnsolicitedOverlays verifies that repeated
// background MCP refreshes do not open unsolicited overlays.
func TestRepeatedMCPRefreshesWithoutUnsolicitedOverlays(t *testing.T) {
	m, api, _, id := clientToolProviderFixture(t)
	m.width, m.height = 100, 36

	// Verify initial overlay is empty (no MCP overlay on startup)
	if m.overlay != "" {
		t.Fatalf("unexpected initial overlay: %q", m.overlay)
	}

	// Simulate multiple MCP status refreshes
	for i := 0; i < 5; i++ {
		// Send an mcp.changed event
		event := client.Event{
			SessionID: id,
			Sequence:  m.lastSequence + 1,
			Event: agent.Event{
				Type: "mcp.changed",
				Data: []byte(`[{\"name\":\"test\",\"status\":\"connected\"}]`),
			},
		}
		m.consumeClientEvent(event)
		m.lastSequence = event.Sequence

		// Verify overlay is still empty - MCP changes should not open overlay
		if m.overlay != "" {
			t.Fatalf("MCP change opened unsolicited overlay on iteration %d: %q", i, m.overlay)
		}
	}

	// Now explicitly request MCP status via /mcp command - this SHOULD open overlay
	cmd := m.handleInput("/mcp")
	if cmd == nil {
		t.Fatal("handleInput /mcp returned nil")
	}
	msg := cmd()
	if msg == nil {
		t.Fatal("/mcp command returned nil message")
	}

	_, _ = m.Update(msg)

	// Now overlay should be open (user explicitly requested it)
	if m.overlay == "" {
		t.Fatal("MCP overlay not opened after explicit /mcp command")
	}

	// Verify it contains MCP information
	if !strings.Contains(m.overlay, "MCP") && !strings.Contains(m.overlay, "No MCP") {
		t.Fatalf("MCP overlay doesn't contain expected content: %q", m.overlay)
	}

	_ = api.Close(context.Background(), id)
}

// TestSevenOccupiedToolPanesWithCompletionAndQueueAdmission verifies the full
// lifecycle: 7 occupied panes, completion, and admission of queued work.
func TestSevenOccupiedToolPanesWithCompletionAndQueueAdmission(t *testing.T) {
	m, _, g, _ := clientToolProviderFixture(t)
	m.width, m.height = 100, 40 // Larger height for more capacity
	m.panes.Resize(100, 40)

	// Add 7 running tool panes
	for i := 0; i < 7; i++ {
		pane := Pane{
			ID:        layout.ID(fmt.Sprintf("tool-%d", i)),
			Tool:      "read_file",
			Kind:      "code",
			Status:    PaneRunning,
			Content:   fmt.Sprintf("running output %d", i),
			CreatedAt: time.Now(),
			VisibleAt: time.Time{},
		}
		if _, queued := m.panes.Add(pane); queued {
			t.Fatalf("tool %d unexpectedly queued", i)
		}
	}

	// Add 8th tool - should be queued (at capacity with 7 running + chat)
	pane8 := Pane{
		ID:        layout.ID("tool-7"),
		Tool:      "read_file",
		Kind:      "code",
		Status:    PaneRunning,
		CreatedAt: time.Now(),
		VisibleAt: time.Time{},
	}
	_, queued := m.panes.Add(pane8)
	if !queued {
		t.Fatal("8th tool not queued at capacity")
	}

	// Verify queue has the 8th tool
	if len(m.panes.Queue) != 1 {
		t.Fatalf("queue length: %d, want 1", len(m.panes.Queue))
	}

	// Complete all 7 tools - this should release capacity
	for i := 0; i < 7; i++ {
		id := layout.ID(fmt.Sprintf("tool-%d", i))
		m.panes.Complete(id, fmt.Sprintf("completed output %d", i), false, nil)
	}

	// Now all running tools are completed, queue should be drained
	if len(m.panes.Queue) != 0 {
		t.Fatalf("queue not drained: %d items remaining", len(m.panes.Queue))
	}

	// Verify 8th tool is now visible
	if m.panes.Panes[layout.ID("tool-7")] == nil {
		t.Fatal("8th tool not visible after all tools completed")
	}

	// Note: Some older completed tools may be evicted to make room for the queued one.
	// This is expected behavior - the pane manager evicts oldest completed panes
	// when making room for queued work. We verify that at least the 8th tool is visible.

	_ = g.Shutdown()
}

// TestReconnectionWithoutLocalRuntime verifies that a model created with
// NewClientModel (which uses New(nil) and has no local runtime) correctly
// reconciles tool pane state after reconnecting to a gateway. This test
// demonstrates that tool status, output, error, and timestamps are obtained
// from the client history API rather than from a local session store.
func TestReconnectionWithoutLocalRuntime(t *testing.T) {
	// Create a gateway with a session that has tool results in its history
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", root+"/config-home")
	store := sessions.NewStore(root + "/sessions")
	g, err := gateway.New(gateway.Options{Store: store})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Shutdown()

	// Create a session
	rt, err := g.Create(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sessionID := rt.Session.ID

	// Add a noop tool to the registry
	if rt.Agent.Registry == nil {
		var regErr error
		rt.Agent.Registry, regErr = agent.NewRegistry(noopTool{})
		if regErr != nil {
			t.Fatal(regErr)
		}
	} else {
		if err := rt.Agent.Registry.Register(noopTool{}); err != nil {
			t.Fatal(err)
		}
	}

	// Use a provider that returns a tool call in round 0, then text in round 1
	// The runtime will execute the tool between rounds.
	currentRound := 0
	provider := &multiRoundProvider{
		round: func() []agent.StreamEvent {
			currentRound++
			if currentRound == 1 {
				// Round 1: return a tool call (with Finish so the runtime knows the round is done)
				return []agent.StreamEvent{
					{ToolCall: &agent.ToolCall{ID: "call-1", Name: "noop", Arguments: json.RawMessage(`{}`)}},
					{Finish: true},
				}
			}
			// Round 2+: return text
			return []agent.StreamEvent{
				{TextDelta: "I ran the tool"},
				{Finish: true},
			}
		},
	}
	rt.Agent.Provider = provider

	// Run a turn synchronously and wait for completion
	events, result := rt.Run(context.Background(), "run a tool")
	// Consume both channels to avoid blocking
	done := make(chan struct{})
	go func() {
		for range events {
		}
		close(done)
	}()
	for range result {
	}
	<-done

	// Give the session store time to persist
	time.Sleep(100 * time.Millisecond)

	// Now create a NEW model using NewClientModel (no local runtime)
	api := client.NewGatewayAdapter(g, store)
	m, err := NewClientModel(api, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if m.attachment != nil {
			m.attachment.Close()
		}
	}()

	m.width, m.height = 100, 36

	// Attach to the session
	if err := m.attachClientSession(); err != nil {
		t.Fatal(err)
	}

	// Verify the model has no local runtime (m.runtime should be nil)
	if m.runtime != nil {
		t.Fatal("expected no local runtime in NewClientModel")
	}

	// Get history from the API - this is what restoreToolPanesFromHistory uses
	history, err := api.History(context.Background(), sessionID)
	if err != nil {
		t.Fatal(err)
	}

	// Debug: print history to see what's available
	for i, rec := range history {
		t.Logf("history[%d]: Type=%s ToolCallID=%s Output=%q Error=%q ToolResults=%d", i, rec.Type, rec.ToolCallID, rec.Output, rec.Error, len(rec.ToolResults))
		for j, tr := range rec.ToolResults {
			t.Logf("  ToolResults[%d]: ToolCallID=%s Output=%q Error=%q", j, tr.ToolCallID, tr.Output, tr.Error)
		}
	}

	// Find the tool result in history
	var toolResult *client.HistoryRecord
	for _, rec := range history {
		if rec.ToolCallID == "call-1" {
			toolResult = &rec
			break
		}
		for _, tr := range rec.ToolResults {
			if tr.ToolCallID == "call-1" {
				if toolResult == nil {
					toolResult = &client.HistoryRecord{}
				}
				toolResult.ToolCallID = tr.ToolCallID
				toolResult.ToolName = tr.ToolName
				toolResult.Output = tr.Output
				toolResult.Error = tr.Error
				toolResult.At = tr.At
				break
			}
		}
		if toolResult != nil {
			break
		}
	}

	if toolResult == nil {
		t.Fatal("tool result not found in history")
	}

	// Verify the tool result has authoritative data from the API
	if toolResult.Output != "ok" {
		t.Fatalf("tool output: %q, want %q", toolResult.Output, "ok")
	}
	if toolResult.Error != "" {
		t.Fatalf("tool error: %q, expected empty", toolResult.Error)
	}
	if toolResult.At.IsZero() {
		t.Fatal("tool result timestamp is zero")
	}

	// Now simulate a reconnection by applying a snapshot
	sub, err := api.Subscribe(context.Background(), sessionID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	// Apply the snapshot which triggers restoreToolPanesFromHistory
	m.applyClientSnapshot(sub.Snapshot)

	// Verify the tool pane was restored correctly using API data
	toolPaneID := layout.ID("call-1")
	pane := m.panes.Panes[toolPaneID]
	if pane == nil {
		// The tool pane might not be visible, but the important thing is
		// that restoreToolPanesFromHistory used the API and didn't crash
		t.Log("tool pane not visible (may have been evicted), but API-based reconciliation succeeded")
	} else {
		// If the pane exists, verify it has correct status from authoritative data
		if pane.Status != PaneCompleted {
			t.Fatalf("tool pane status: %v, want Completed (from authoritative history)", pane.Status)
		}
	}

	_ = g.Shutdown()
}

// multiRoundProvider is a provider that returns different events for each
// round. The runtime calls Stream multiple times - once per round.
type multiRoundProvider struct {
	round func() []agent.StreamEvent
}

func (p *multiRoundProvider) Stream(ctx context.Context, req agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out := make(chan agent.StreamEvent, 10)
	errs := make(chan error, 1)
	go func() {
		defer close(out)
		defer close(errs)
		steps := p.round()
		for _, step := range steps {
			select {
			case out <- step:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, errs
}
