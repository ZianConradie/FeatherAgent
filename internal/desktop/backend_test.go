package desktop

import (
	"context"
	"encoding/json"
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/permissions"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/tools"
	"github.com/featheragent/featheragent/internal/transport"
	"github.com/featheragent/featheragent/internal/tui"
	"github.com/featheragent/featheragent/internal/usage"
	"net"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fastProvider struct{}

func (fastProvider) Stream(_ context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out := make(chan agent.StreamEvent, 2)
	errs := make(chan error)
	out <- agent.StreamEvent{TextDelta: "hello from real gateway provider"}
	out <- agent.StreamEvent{Finish: true}
	close(out)
	close(errs)
	return out, errs
}
func setupBackend(t *testing.T) (*Backend, *gateway.Gateway, func()) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "config"))
	store := sessions.NewStore(filepath.Join(root, "sessions"))
	gw, e := gateway.New(gateway.Options{Store: store, UsageStore: usage.NewStore(filepath.Join(root, "usage"))})
	if e != nil {
		t.Fatal(e)
	}
	srv, e := transport.NewServer(client.NewGatewayAdapter(gw, store), strings.Repeat("x", 64))
	if e != nil {
		t.Fatal(e)
	}
	ln, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	hs := httptest.NewUnstartedServer(srv.Handler())
	hs.Listener = ln
	hs.Start()
	b := NewBackendWithAPI(transport.NewNetworkClient(hs.URL, strings.Repeat("x", 64)))
	return b, gw, func() { b.Close(); hs.Close(); _ = gw.Shutdown() }
}
func TestBackendCreateStreamAndResume(t *testing.T) {
	b, gw, done := setupBackend(t)
	defer done()
	s, e := b.NewSession(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	rt, e := gw.Get(s.ID)
	if e != nil {
		t.Fatal(e)
	}
	rt.Agent.Provider = fastProvider{}
	if e = b.Send("hello"); e != nil {
		t.Fatal(e)
	}
	deadline := time.After(3 * time.Second)
	for {
		h, e := b.api.History(context.Background(), s.ID)
		if e == nil && len(h) > 0 {
			found := false
			for _, r := range h {
				if strings.Contains(r.Content, "hello from real gateway provider") {
					found = true
				}
			}
			if found {
				break
			}
		}
		select {
		case <-deadline:
			t.Fatal("streamed response was not persisted")
		case <-time.After(20 * time.Millisecond):
		}
	}
	state, e := b.OpenSession(s.ID)
	if e != nil {
		t.Fatal(e)
	}
	if state.Session.ID != s.ID || len(state.History) == 0 {
		t.Fatalf("recovery state %+v", state)
	}
	sessions, e := b.Sessions()
	if e != nil || len(sessions) != 1 {
		t.Fatalf("sessions %v %v", sessions, e)
	}
}

func TestNewSessionResolvesRelativeDirectoryAgainstDesktopProcess(t *testing.T) {
	b, _, done := setupBackend(t)
	defer done()

	workingDir, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	session, err := b.NewSession(".")
	if err != nil {
		t.Fatal(err)
	}
	if session.WorkingDir != workingDir {
		t.Fatalf("session working directory = %q, want desktop process directory %q", session.WorkingDir, workingDir)
	}
}
func TestBackendSwitchingSessions(t *testing.T) {
	b, _, done := setupBackend(t)
	defer done()
	a, e := b.NewSession(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	c, e := b.api.Create(context.Background(), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	if _, e = b.OpenSession(a.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = b.OpenSession(c.ID); e != nil {
		t.Fatal(e)
	}
	if b.active != c.ID {
		t.Fatal("active session was not switched")
	}
}
func TestDesktopAndTUIAttachToSameGatewaySession(t *testing.T) {
	b, gw, done := setupBackend(t)
	defer done()
	s, err := b.NewSession(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Independent GUI and TUI network clients attach to the same gateway-owned session.
	api := b.api.(*transport.NetworkClient)
	peer := transport.NewNetworkClient(api.BaseURL, strings.Repeat("x", 64))
	tuiModel, err := tui.NewClientModel(peer, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer tuiModel.CloseClient()
	tuiSub, err := peer.Subscribe(context.Background(), s.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer tuiSub.Close()
	guiState, err := b.OpenSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if tuiSub.Snapshot.Session.ID != guiState.Session.ID {
		t.Fatalf("attachment mismatch")
	}
	rt, _ := gw.Get(s.ID)
	rt.Agent.Provider = fastProvider{}
	if err = b.Send("both clients"); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(3 * time.Second)
	seen := false
	for !seen {
		select {
		case ev := <-tuiSub.Events:
			if strings.Contains(ev.Event.Text, "hello from real gateway provider") {
				seen = true
			}
		case <-deadline:
			t.Fatal("attached TUI network client missed gateway event")
		}
	}
}

type clarificationProvider struct{}

func (clarificationProvider) Stream(_ context.Context, r agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out := make(chan agent.StreamEvent, 2)
	errs := make(chan error)
	sawAnswer := false
	for _, m := range r.Messages {
		if m.Role == "tool" && strings.Contains(m.Content, "answers:") {
			sawAnswer = true
		}
	}
	if sawAnswer {
		out <- agent.StreamEvent{TextDelta: "clarification complete"}
		out <- agent.StreamEvent{Finish: true}
	} else {
		call := agent.ToolCall{ID: "ask1", Name: "ask_user", Arguments: json.RawMessage(`{"questions":[{"question":"Choose","choices":["yes","no"]}]}`)}
		out <- agent.StreamEvent{ToolCall: &call}
		out <- agent.StreamEvent{Finish: true}
	}
	close(out)
	close(errs)
	return out, errs
}

type desktopApprovalTool struct{}

func (desktopApprovalTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{Name: "desktop_approve", Parameters: json.RawMessage(`{"type":"object"}`)}
}
func (desktopApprovalTool) Execute(context.Context, json.RawMessage) (string, error) {
	return "approval complete", nil
}

type approvalProvider struct{}

func (approvalProvider) Stream(_ context.Context, r agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out := make(chan agent.StreamEvent, 2)
	errs := make(chan error)
	done := false
	for _, m := range r.Messages {
		if m.Role == "tool" {
			done = true
		}
	}
	if done {
		out <- agent.StreamEvent{TextDelta: "approval complete"}
		out <- agent.StreamEvent{Finish: true}
	} else {
		call := agent.ToolCall{ID: "approve1", Name: "desktop_approve", Arguments: json.RawMessage(`{}`)}
		out <- agent.StreamEvent{ToolCall: &call}
		out <- agent.StreamEvent{Finish: true}
	}
	close(out)
	close(errs)
	return out, errs
}

func waitPending(t *testing.T, b *Backend, id string) []client.Interaction {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		xs, e := b.api.PendingInteractions(ctx, id)
		if e == nil && len(xs) > 0 {
			return xs
		}
		select {
		case <-ctx.Done():
			t.Fatal("pending interaction not published")
		case <-tick.C:
		}
	}
}
func waitHistoryText(t *testing.T, b *Backend, id, want string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		h, e := b.api.History(ctx, id)
		if e == nil {
			for _, x := range h {
				if strings.Contains(x.Content, want) {
					return
				}
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("result %q not persisted", want)
		case <-tick.C:
		}
	}
}
func waitPendingGone(t *testing.T, b *Backend, id, interactionID string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		xs, e := b.api.PendingInteractions(ctx, id)
		found := false
		if e == nil {
			for _, x := range xs {
				if x.ID == interactionID {
					found = true
				}
			}
		}
		if e == nil && !found {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("interaction remained pending")
		case <-tick.C:
		}
	}
}
func TestNetworkClarificationAndPermissionContinueThroughDesktop(t *testing.T) {
	b, gw, done := setupBackend(t)
	defer done()
	clar, err := b.NewSession(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rt, _ := gw.Get(clar.ID)
	rt.Agent.Provider = clarificationProvider{}
	rt.Agent.Registry, err = agent.NewRegistry(&tools.AskUserTool{Broker: rt.Clarifications})
	if err != nil {
		t.Fatal(err)
	}
	if err = b.Send("ask"); err != nil {
		t.Fatal(err)
	}
	pending := waitPending(t, b, clar.ID)
	if string(pending[0].Kind) != string(gateway.InteractionClarification) {
		t.Fatalf("kind %s", pending[0].Kind)
	}
	other, err := b.api.Create(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.OpenSession(other.ID); err != nil {
		t.Fatal(err)
	}
	if err = b.Respond(pending[0].ID, []string{"yes"}); err == nil {
		t.Fatal("stale interaction was accepted in different session")
	}
	if _, err = b.OpenSession(clar.ID); err != nil {
		t.Fatal(err)
	}
	if err = b.Respond(pending[0].ID, []string{"yes"}); err != nil {
		t.Fatal(err)
	}
	if err = b.Respond(pending[0].ID, []string{"yes"}); err == nil {
		t.Fatal("duplicate response accepted")
	}
	waitHistoryText(t, b, clar.ID, "clarification complete")
	perm, err := b.api.Create(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.OpenSession(perm.ID); err != nil {
		t.Fatal(err)
	}
	prt, _ := gw.Get(perm.ID)
	provider := &approvalProvider{}
	prt.Agent.Provider = provider
	pm := permissions.New(permissions.ModeManual)
	pm.SetPrompter(pm.Broker())
	pm.Broker().SetPendingHandler(func(a *permissions.Approval) { _ = a })
	prt.Agent.Authorizer = pm
	prt.Agent.Registry, err = agent.NewRegistry(desktopApprovalTool{})
	if err != nil {
		t.Fatal(err)
	}
	if err = b.Send("approve"); err != nil {
		t.Fatal(err)
	}
	approval := waitPending(t, b, perm.ID)
	if string(approval[0].Kind) != string(gateway.InteractionApproval) {
		t.Fatalf("kind %s", approval[0].Kind)
	}
	if err = b.Respond(approval[0].ID, []string{"true"}); err != nil {
		t.Fatal(err)
	}
	if err = b.Respond(approval[0].ID, []string{"true"}); err == nil {
		t.Fatal("duplicate approval response accepted")
	}
	waitHistoryText(t, b, perm.ID, "approval complete")
	waitPendingGone(t, b, perm.ID, approval[0].ID)
}

func TestBackendDetachesWithoutCancellingTurn(t *testing.T) {
	b, gw, done := setupBackend(t)
	defer done()
	s, e := b.NewSession(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	rt, _ := gw.Get(s.ID)
	started := make(chan struct{})
	release := make(chan struct{})
	rt.Agent.Provider = blockingProvider{started, release}
	if e = b.Send("continue after detach"); e != nil {
		t.Fatal(e)
	}
	<-started
	b.Close()
	close(release)
	time.Sleep(50 * time.Millisecond)
	h, e := b.api.History(context.Background(), s.ID)
	if e != nil {
		t.Fatal(e)
	}
	if len(h) == 0 {
		t.Fatal("detached turn did not persist")
	}
}

type blockingProvider struct {
	started chan struct{}
	release chan struct{}
}

func (p blockingProvider) Stream(ctx context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out := make(chan agent.StreamEvent, 2)
	errs := make(chan error, 1)
	go func() {
		close(p.started)
		select {
		case <-p.release:
			out <- agent.StreamEvent{TextDelta: "finished detached"}
		case <-ctx.Done():
			errs <- ctx.Err()
		}
		close(out)
		close(errs)
	}()
	return out, errs
}

func TestNetworkClientSupportsSecondClientAndReplaysAfterDetach(t *testing.T) {
	b, gw, done := setupBackend(t)
	defer done()
	s, err := b.NewSession(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	peer := transport.NewNetworkClient(b.api.(*transport.NetworkClient).BaseURL, strings.Repeat("x", 64))

	// TUI and GUI attach independently to the same gateway-owned session.
	sub, err := peer.Subscribe(context.Background(), s.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if sub.Snapshot.Session.ID != s.ID {
		t.Fatalf("snapshot session = %q", sub.Snapshot.Session.ID)
	}
	rt, err := gw.Get(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	rt.Agent.Provider = fastProvider{}
	if err = b.Send("shared attachment"); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(3 * time.Second)
	got := false
	for !got {
		select {
		case ev := <-sub.Events:
			if ev.Event.Type == "agent.message.delta" {
				got = true
			}
		case <-deadline:
			t.Fatal("peer TUI-style subscription received no stream")
		}
	}
	// A streamed assistant delta is persisted before the turn completes, but the
	// gateway snapshot is built from the runtime history updated by the final
	// context snapshot. Wait for completion so detach/reconnect observes the
	// authoritative completed history rather than an in-flight partial turn.
	deadline = time.After(3 * time.Second)
	completed := false
	for !completed {
		select {
		case ev, ok := <-sub.Events:
			if !ok {
				t.Fatal("peer subscription closed before turn completion")
			}
			switch ev.Event.Type {
			case "agent.completed":
				completed = true
			case "agent.failed", "agent.cancelled":
				t.Fatalf("turn ended before completion: %s", ev.Event.Type)
			}
		case <-deadline:
			t.Fatal("peer subscription did not observe turn completion")
		}
	}
	b.detach() // detach GUI while gateway work/runtime remains owned by gateway.
	reconnected, err := peer.Subscribe(context.Background(), s.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer reconnected.Close()
	if reconnected.Snapshot.Session.ID != s.ID {
		t.Fatalf("reconnect snapshot: %+v", reconnected.Snapshot.Session)
	}
	state, err := b.OpenSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, msg := range state.Snapshot.Messages {
		if strings.Contains(msg.Content, "hello from real gateway provider") {
			found = true
		}
	}
	if !found {
		t.Fatalf("reattached snapshot did not restore persisted assistant history: %+v", state.Snapshot.Messages)
	}
}

func TestNetworkCancelAndSessionSwitchLeaveOtherSessionAttached(t *testing.T) {
	b, gw, done := setupBackend(t)
	defer done()
	a, err := b.NewSession(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c, err := b.api.Create(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rt, _ := gw.Get(a.ID)
	started := make(chan struct{})
	release := make(chan struct{})
	rt.Agent.Provider = blockingProvider{started, release}
	if err = b.Send("cancel me"); err != nil {
		t.Fatal(err)
	}
	<-started
	if err = b.Cancel(); err != nil {
		t.Fatal(err)
	}
	if _, err = b.OpenSession(c.ID); err != nil {
		t.Fatal(err)
	}
	close(release)
	if b.active != c.ID {
		t.Fatalf("active=%s want %s", b.active, c.ID)
	}
}

func TestNetworkApprovalInteractionRespondsThroughDesktopBackend(t *testing.T) {
	b, gw, done := setupBackend(t)
	defer done()
	s, err := b.NewSession(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rt, _ := gw.Get(s.ID)
	provider := &toolRequestProvider{}
	rt.Agent.Provider = provider
	pm := permissions.New(permissions.ModeManual)
	pm.SetPrompter(pm.Broker())
	pm.Broker().SetPendingHandler(func(a *permissions.Approval) { _ = a })
	rt.Agent.Authorizer = pm
	order := []string{}
	rt.Agent.Registry, err = agent.NewRegistry(approvalTool{&order})
	if err != nil {
		t.Fatal(err)
	}
	if err = b.Send("please use tool"); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(3 * time.Second)
	var pending []client.Interaction
	for len(pending) == 0 {
		pending, err = b.api.PendingInteractions(context.Background(), s.ID)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-deadline:
			t.Fatal("approval interaction never appeared")
		case <-time.After(10 * time.Millisecond):
		}
	}
	if err = b.Respond(pending[0].ID, []string{"true"}); err != nil {
		t.Fatal(err)
	}
}

type toolRequestProvider struct{}

func (*toolRequestProvider) Stream(_ context.Context, r agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out := make(chan agent.StreamEvent, 2)
	errs := make(chan error)
	go func() {
		defer close(out)
		defer close(errs)
		if len(r.Tools) > 0 {
			out <- agent.StreamEvent{ToolCall: &agent.ToolCall{ID: "call-1", Name: r.Tools[0].Name, Arguments: []byte(`{}`)}}
		}
		out <- agent.StreamEvent{Finish: true}
	}()
	return out, errs
}

type approvalTool struct{ order *[]string }

func (a approvalTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{Name: "test_approval", Parameters: []byte(`{"type":"object"}`)}
}
func (a approvalTool) Execute(context.Context, json.RawMessage) (string, error) {
	*a.order = append(*a.order, "executed")
	return "ok", nil
}

func TestOpenPreviouslyUnloadedSessionOverNetwork(t *testing.T) {
	root := t.TempDir()
	store := sessions.NewStore(filepath.Join(root, "sessions"))
	meta, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Append(meta.ID, sessions.Record{Type: "user_message", Content: "persisted prompt"}); err != nil {
		t.Fatal(err)
	}
	g, err := gateway.New(gateway.Options{Store: store, UsageStore: usage.NewStore(filepath.Join(root, "usage"))})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Shutdown()
	token := strings.Repeat("z", 64)
	srv, err := transport.NewServer(client.NewGatewayAdapter(g, store), token)
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(srv.Handler())
	defer hs.Close()
	b := NewBackendWithAPI(transport.NewNetworkClient(hs.URL, token))
	defer b.Close()
	state, err := b.OpenSession(meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	if state.Session.ID != meta.ID || len(state.History) == 0 || state.Snapshot.Session.ID != meta.ID {
		t.Fatalf("unloaded persisted session did not recover: %#v", state)
	}
}
