package tui

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/transport"
	"github.com/featheragent/featheragent/internal/tui/layout"
	"github.com/featheragent/featheragent/internal/usage"
)

// networkTUIHarness boots the real gateway, HTTP transport and client TUI
// against the deterministic mock provider, mirroring the interactive harness.
type networkTUIHarness struct {
	t       *testing.T
	m       *Model
	api     client.API
	gateway *gateway.Gateway
	id      string
	msgs    chan tea.Msg
}

func newNetworkTUIHarness(t *testing.T) *networkTUIHarness {
	t.Helper()
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "config"))
	store := sessions.NewStore(filepath.Join(root, "sessions"))
	g, err := gateway.New(gateway.Options{
		Store:       store,
		UsageStore:  usage.NewStore(filepath.Join(root, "usage.jsonl")),
		Live:        false,
		Interactive: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = g.Shutdown() })
	rt, err := g.Create(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	token, err := transport.GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	handler, err := transport.NewServer(client.NewGatewayAdapter(g, store), token)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(handler.Handler())
	t.Cleanup(srv.Close)
	api := transport.NewNetworkClient(srv.URL, token)
	m, err := NewClientModel(api, rt.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.CloseClient)
	h := &networkTUIHarness{t: t, m: m, api: api, gateway: g, id: rt.Session.ID, msgs: make(chan tea.Msg, 128)}
	h.run(m.waitClientEvent())
	return h
}

// run executes a Tea command and feeds batch members back through the same
// channel, mirroring bubbletea's command driver without requiring a TTY.
func (h *networkTUIHarness) run(cmd tea.Cmd) {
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
				h.run(sub)
			}
			return
		}
		h.msgs <- msg
	}()
}

func (h *networkTUIHarness) send(prompt string) {
	h.t.Helper()
	cmd := h.m.handleInput(prompt)
	if cmd == nil {
		h.t.Fatalf("prompt %q did not produce a command", prompt)
	}
	h.run(cmd)
	deadline := time.After(5 * time.Second)
	for !h.m.turnActive && !h.m.clientTurnStarted {
		select {
		case msg := <-h.msgs:
			_, next := h.m.Update(msg)
			h.run(next)
		case <-deadline:
			h.t.Fatalf("prompt %q did not start; blocks=%+v", prompt, chatBlocks(h.m))
		}
	}
	for h.m.turnActive {
		select {
		case msg := <-h.msgs:
			_, next := h.m.Update(msg)
			h.run(next)
		case <-deadline:
			h.t.Fatalf("prompt %q timed out; blocks=%+v", prompt, chatBlocks(h.m))
		}
	}
	// Drain trailing result/refresh/queue messages before asserting state.
	idle := time.After(300 * time.Millisecond)
drain:
	for {
		select {
		case msg := <-h.msgs:
			_, next := h.m.Update(msg)
			h.run(next)
		case <-idle:
			break drain
		}
	}
}

func renderedLines(view, want string) int {
	count := 0
	for _, line := range strings.Split(ansi.Strip(view), "\n") {
		if strings.Contains(line, want) {
			count++
		}
	}
	return count
}

func chatRoleBlocks(m *Model, role string) []ChatBlock {
	var out []ChatBlock
	for _, b := range chatBlocks(m) {
		if b.Kind == "message" && b.Role == role {
			out = append(out, b)
		}
	}
	return out
}

func TestClientRenderedChatAcrossQueueTurnsWithToolCall(t *testing.T) {
	h := newNetworkTUIHarness(t)
	h.m.Update(tea.WindowSizeMsg{Width: 100, Height: 36})

	h.send("First question")
	h.send("Run the harmless demo tool")

	users := chatRoleBlocks(h.m, "user")
	if len(users) != 2 {
		t.Fatalf("expected two user blocks, got %d: %+v", len(users), chatBlocks(h.m))
	}
	if users[0].Content != "First question" || users[1].Content != "Run the harmless demo tool" {
		t.Fatalf("unexpected user blocks: %+v", users)
	}
	assistants := chatRoleBlocks(h.m, "assistant")
	if len(assistants) != 2 {
		t.Fatalf("expected two assistant blocks, got %d: %+v", len(assistants), chatBlocks(h.m))
	}
	for _, block := range assistants {
		if block.Content != "FeatherAgent mock run complete." {
			t.Fatalf("assistant block merged or altered: %q", block.Content)
		}
	}
	view := h.m.View()
	if renderedLines(view, "First question") != 1 || renderedLines(view, "Run the harmless demo tool") != 1 {
		t.Fatalf("rendered output missing user prompts:\n%s", ansi.Strip(view))
	}
	if renderedLines(view, "FeatherAgent mock run complete.") != 2 {
		t.Fatalf("rendered output did not keep assistant responses separate:\n%s", ansi.Strip(view))
	}
	if strings.Contains(ansi.Strip(view), "complete.FeatherAgent") {
		t.Fatalf("assistant responses concatenated in rendered output:\n%s", ansi.Strip(view))
	}
	pane := h.m.panes.Panes[layout.ID("demo-1")]
	if pane == nil || pane.Status != PaneCompleted {
		t.Fatalf("demo tool pane not completed: %+v", pane)
	}
}

func TestAssistantTextAroundToolCallsStaysSeparate(t *testing.T) {
	m := New(nil)
	m.width, m.height = 100, 30
	call := &agent.ToolCall{ID: "call-1", Name: "echo", Arguments: []byte(`{}`)}
	m.handleEvent(agent.Event{Type: agent.EventTextDelta, Text: "before tool"})
	m.handleEvent(agent.Event{Type: agent.EventToolCalls, Calls: []agent.ToolCall{*call}})
	m.handleEvent(agent.Event{Type: agent.EventToolStarted, Call: call, ToolName: "echo"})
	m.handleEvent(agent.Event{Type: agent.EventToolCompleted, Call: call, Output: "ok"})
	m.handleEvent(agent.Event{Type: agent.EventTextDelta, Text: "after tool"})
	assertAssistantBlocks := func(label string) {
		t.Helper()
		blocks := chatRoleBlocks(m, "assistant")
		if len(blocks) != 2 || blocks[0].Content != "before tool" || blocks[1].Content != "after tool" {
			t.Fatalf("%s: assistant blocks = %+v", label, blocks)
		}
	}
	assertAssistantBlocks("streamed")

	p := m.panes.Panes[ChatPaneID]
	p.Blocks = nil
	records := []sessions.Record{
		{Type: "user_message", Content: "run tool"},
		{Type: "assistant_delta", Content: "before tool"},
		{Type: "tool_calls", Calls: []agent.ToolCall{*call}},
		{Type: "tool_started", Call: call, ToolName: "echo"},
		{Type: "tool_result", Call: call, ToolName: "echo", Output: "ok"},
		{Type: "assistant_delta", Content: "after tool"},
		{Type: "turn_completed"},
	}
	restoreChatRecords(p, records)
	assertAssistantBlocks("restored")
}

func TestClientRenderedChatKeepsIdenticalTurnsSeparate(t *testing.T) {
	h := newNetworkTUIHarness(t)
	h.m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})

	// Identical prompts and identical assistant responses across distinct turns
	// are legitimate and must not be collapsed by text-based deduplication.
	h.send("repeat this")
	h.send("repeat this")

	users := chatRoleBlocks(h.m, "user")
	if len(users) != 2 || users[0].Content != "repeat this" || users[1].Content != "repeat this" {
		t.Fatalf("identical user prompts collapsed: %+v", users)
	}
	assistants := chatRoleBlocks(h.m, "assistant")
	if len(assistants) != 2 {
		t.Fatalf("expected two assistant blocks, got %d: %+v", len(assistants), chatBlocks(h.m))
	}
	for _, block := range assistants {
		if block.Content != "FeatherAgent mock run complete." {
			t.Fatalf("identical assistant responses collapsed: %q", block.Content)
		}
	}
	view := h.m.View()
	if renderedLines(view, "repeat this") != 2 {
		t.Fatalf("rendered output collapsed identical prompts:\n%s", ansi.Strip(view))
	}
	if renderedLines(view, "FeatherAgent mock run complete.") != 2 {
		t.Fatalf("rendered output collapsed identical responses:\n%s", ansi.Strip(view))
	}

	// Snapshot refresh/reattach rebuilds from authoritative records and must
	// preserve both identical turns.
	h.m.applyClientSnapshotMust(h.api, h.id)
	if len(chatRoleBlocks(h.m, "user")) != 2 || len(chatRoleBlocks(h.m, "assistant")) != 2 {
		t.Fatalf("snapshot restore dropped identical turns: %+v", chatBlocks(h.m))
	}
	peer, err := NewClientModel(h.api, h.id)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.CloseClient()
	peer.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	if len(chatRoleBlocks(peer, "user")) != 2 || len(chatRoleBlocks(peer, "assistant")) != 2 {
		t.Fatalf("reattached client dropped identical turns: %+v", chatBlocks(peer))
	}
	peerView := ansi.Strip(peer.View())
	if renderedLines(peerView, "repeat this") != 2 || renderedLines(peerView, "FeatherAgent mock run complete.") != 2 {
		t.Fatalf("reattached rendered output collapsed identical turns:\n%s", peerView)
	}
}
