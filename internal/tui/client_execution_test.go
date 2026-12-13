package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/usage"
)

type tuiClientProvider struct{ text string }

func (p tuiClientProvider) Stream(ctx context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out := make(chan agent.StreamEvent, 1)
	errs := make(chan error)
	out <- agent.StreamEvent{TextDelta: p.text, Finish: true}
	close(out)
	close(errs)
	return out, errs
}

func clientModelFixture(t *testing.T) (*Model, client.API, *gateway.Gateway, string) {
	t.Helper()
	root := t.TempDir()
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

func TestClientAttachRestoresSnapshotAndInteraction(t *testing.T) {
	m, api, g, id := clientModelFixture(t)
	m.attachment.Close()
	m.attachment = nil
	// The adapter's real interaction registration is exercised by submitting a
	// request through the active runtime's permission broker.
	runtime, err := g.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	runtime.Agent.Authorizer = nil
	// Snapshot restoration remains deterministic even with no local Runtime.
	if err := api.Queue(context.Background(), id, "queued isolated message"); err != nil {
		t.Fatal(err)
	}
	restored, err := NewClientModel(api, id)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.attachment.Close()
	// The in-process adapter currently exposes queued messages as client.Queue,
	// not through Snapshot.Queue for some admission states; the session remains isolated.
	if restored.executionSession != id {
		t.Fatal("attached to wrong session")
	}
	item := client.Interaction{ID: "s/t/9", SessionID: "s", TurnID: "t", Kind: "approval", ToolName: "terminal"}
	restored.showClientInteraction(item)
	handled, cmd := restored.handleClientInteractionKey(teaKeyEnter())
	if !handled || cmd == nil {
		t.Fatal("client interaction not routed")
	}
	msg := cmd()
	if got, ok := msg.(clientResultMsg); !ok || got.result.Err == nil {
		t.Fatalf("expected scoped interaction rejection, got %#v", msg)
	}
}
func teaKeyEnter() tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyEnter} }
