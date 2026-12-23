package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/mcp"
	"github.com/featheragent/featheragent/internal/permissions"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/subagents"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type task10ScriptedProvider struct {
	mu        sync.Mutex
	requests  []agent.Request
	steps     [][]agent.StreamEvent
	active    int
	maxActive int
	started   chan int
	gate      chan struct{}
}

func (p *task10ScriptedProvider) Stream(_ context.Context, request agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.mu.Lock()
	p.requests = append(p.requests, request)
	index := len(p.requests) - 1
	p.active++
	if p.active > p.maxActive {
		p.maxActive = p.active
	}
	if p.started != nil {
		p.started <- index
	}
	p.mu.Unlock()
	if p.gate != nil {
		<-p.gate
	}
	defer func() { p.mu.Lock(); p.active--; p.mu.Unlock() }()
	out := make(chan agent.StreamEvent, len(p.steps[index]))
	errs := make(chan error, 1)
	for _, step := range p.steps[index] {
		out <- step
	}
	close(out)
	close(errs)
	return out, errs
}

func (p *task10ScriptedProvider) request(index int) agent.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.requests[index]
}

type task10WriteTool struct {
	executions int
}

func (t *task10WriteTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{Name: "write_file", Description: "write a file", Parameters: json.RawMessage(`{"type":"object"}`)}
}

func (t *task10WriteTool) Execute(context.Context, json.RawMessage) (string, error) {
	t.executions++
	return "file written", nil
}

// TestApprovalWorkflowExecutesOrBlocksToolEndToEnd drives a real runtime and
// tool through the TUI approval overlay, including session persistence.
func TestApprovalWorkflowExecutesOrBlocksToolEndToEnd(t *testing.T) {
	for _, test := range []struct {
		name      string
		key       tea.KeyMsg
		executed  int
		completed bool
	}{
		{name: "approve", key: tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}}, executed: 1, completed: true},
		{name: "deny", key: tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}}, executed: 0, completed: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := sessions.NewStore(t.TempDir())
			metadata, err := store.Create(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			call := &agent.ToolCall{ID: "call-1", Name: "write_file", Arguments: json.RawMessage(`{"path":"note.txt","content":"hi"}`)}
			provider := &task10ScriptedProvider{steps: [][]agent.StreamEvent{
				{{ToolCall: call}, {Finish: true}},
				{{TextDelta: "finished"}, {Finish: true}},
			}}
			tool := &task10WriteTool{}
			registry, err := agent.NewRegistry(tool)
			if err != nil {
				t.Fatal(err)
			}
			manager := permissions.New(permissions.ModeManual)
			manager.SetPrompter(manager.Broker())
			runtime := &sessions.Runtime{
				Agent:   agent.Runtime{Provider: provider, Registry: registry, Authorizer: manager, Model: "mock"},
				Store:   store,
				Session: metadata,
			}
			model := New(runtime)
			if cmd := model.startTurn("write it"); cmd == nil {
				t.Fatal("turn did not start")
			}
			eventsDone := make(chan []agent.Event, 1)
			go func() {
				var collected []agent.Event
				for event := range model.turnEvents {
					collected = append(collected, event)
				}
				eventsDone <- collected
			}()
			waitForApproval(t, model)
			if !strings.Contains(model.overlay, "write_file") || !strings.Contains(model.overlay, "manual mode") {
				t.Fatalf("approval overlay = %q", model.overlay)
			}
			model.Update(test.key)
			events := <-eventsDone
			for _, event := range events {
				model.handleEvent(event)
			}
			result := <-model.turnResult
			updated, _ := model.Update(resultMsg{result: result})
			model = updated.(*Model)
			if tool.executions != test.executed {
				t.Fatalf("tool executions = %d, want %d", tool.executions, test.executed)
			}
			if result.Err != nil || result.Text != "finished" || model.status != "ready" {
				t.Fatalf("result = %+v status = %q", result, model.status)
			}
			session, err := store.Load(metadata.ID)
			if err != nil {
				t.Fatal(err)
			}
			types := make([]string, 0, len(session.Records))
			toolOutput := ""
			for _, record := range session.Records {
				types = append(types, record.Type)
				if record.Type == "tool_result" {
					toolOutput = record.Output
				}
			}
			if !strings.Contains(strings.Join(types, ","), "turn_completed") {
				t.Fatalf("turn was not persisted as complete: %v", types)
			}
			if !strings.Contains(strings.Join(types, ","), "tool_result") {
				t.Fatalf("tool result was not persisted: %v", types)
			}
			if test.executed == 0 && !strings.Contains(toolOutput, "permission denied") {
				t.Fatalf("denied tool output = %q", toolOutput)
			}
			if test.executed == 1 && !strings.Contains(toolOutput, "file written") {
				t.Fatalf("approved tool output = %q", toolOutput)
			}
		})
	}
}

// TestQueuedMessageStartsRealRuntimeTurn verifies the queue hands the message
// to a real session runtime and persists both the queued turn and its reply.
func TestQueuedMessageStartsRealRuntimeTurn(t *testing.T) {
	store := sessions.NewStore(t.TempDir())
	metadata, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	provider := &task10ScriptedProvider{steps: [][]agent.StreamEvent{
		{{TextDelta: "queued answer"}, {Finish: true}},
	}}
	runtime := &sessions.Runtime{Agent: agent.Runtime{Provider: provider, Model: "mock"}, Store: store, Session: metadata}
	model := New(runtime)
	model.turnActive = true
	model.handleInput("queued request")
	if len(model.queued) != 1 || model.queued[0] != "queued request" {
		t.Fatalf("queued messages = %v", model.queued)
	}
	updated, _ := model.Update(resultMsg{result: agent.Result{Text: "previous answer"}})
	model = updated.(*Model)
	if len(model.queued) != 0 || !model.turnActive {
		t.Fatalf("queued turn state = %v active %v", model.queued, model.turnActive)
	}
	for event := range model.turnEvents {
		model.handleEvent(event)
	}
	result := <-model.turnResult
	updated, _ = model.Update(resultMsg{result: result})
	model = updated.(*Model)
	if result.Err != nil || result.Text != "queued answer" {
		t.Fatalf("queued result = %+v", result)
	}
	request := provider.request(0)
	if len(request.Messages) == 0 || request.Messages[len(request.Messages)-1].Content != "queued request" {
		t.Fatalf("runtime request messages = %+v", request.Messages)
	}
	session, err := store.Load(metadata.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(session.Messages) != 2 || session.Messages[0].Content != "queued request" || session.Messages[1].Content != "queued answer" {
		t.Fatalf("persisted queued messages = %+v", session.Messages)
	}
}

type mailboxTestProvider struct {
	mu           sync.Mutex
	calls        int
	active       int
	maxActive    int
	requests     []agent.Request
	firstStarted chan struct{}
	release      chan struct{}
}

func (p *mailboxTestProvider) Stream(ctx context.Context, req agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.mu.Lock()
	p.calls++
	n := p.calls
	p.active++
	if p.active > p.maxActive {
		p.maxActive = p.active
	}
	p.requests = append(p.requests, req)
	p.mu.Unlock()
	out := make(chan agent.StreamEvent, 2)
	errs := make(chan error, 1)
	go func() {
		defer close(out)
		defer close(errs)
		defer func() { p.mu.Lock(); p.active--; p.mu.Unlock() }()
		if n == 1 && p.release != nil {
			close(p.firstStarted)
			select {
			case <-p.release:
			case <-ctx.Done():
				errs <- ctx.Err()
				return
			}
		}
		out <- agent.StreamEvent{TextDelta: fmt.Sprintf("answer-%d", n)}
		out <- agent.StreamEvent{Finish: true}
	}()
	return out, errs
}
func (p *mailboxTestProvider) stats() (int, int, []agent.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls, p.maxActive, append([]agent.Request(nil), p.requests...)
}

func mailboxFixture(t *testing.T, provider agent.Provider, session string) (*Model, *subagents.Manager) {
	t.Helper()
	store := sessions.NewStore(t.TempDir())
	meta, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if session != "" {
		meta.ID = session
		if err := store.Append(meta.ID, sessions.Record{Type: "session_started", Content: meta.WorkingDir}); err != nil {
			t.Fatal(err)
		}
	}
	manager := subagents.NewManager(subagents.Options{SessionID: session})
	rt := &sessions.Runtime{Agent: agent.Runtime{Provider: provider, Mailbox: manager}, Store: store, Session: meta, Subagents: manager}
	model := New(rt)
	return model, manager
}
func completeModelTurn(t *testing.T, m *Model) {
	t.Helper()
	for e := range m.turnEvents {
		m.handleEvent(e)
	}
	r := <-m.turnResult
	if r.Err != nil && r.Err != context.Canceled {
		t.Fatalf("turn: %v", r.Err)
	}
}

func TestSubagentReportAutomaticallyResumesIdleParent(t *testing.T) {
	p := &mailboxTestProvider{}
	m, manager := mailboxFixture(t, p, "")
	defer manager.Close()
	manager.QueueParentMessage("report one")
	m.Update(parentMessagesReadyMsg{session: m.sessionID()})
	if !m.turnActive {
		t.Fatal("idle parent did not resume")
	}
	completeModelTurn(t, m)
	calls, _, reqs := p.stats()
	if calls != 1 {
		t.Fatalf("model calls=%d", calls)
	}
	found := false
	for _, x := range reqs[0].Messages {
		if x.Content == "report one" {
			found = true
		}
	}
	if !found {
		t.Fatalf("report absent: %+v", reqs[0].Messages)
	}
}
func TestSimultaneousSubagentReportsDeliveredOnce(t *testing.T) {
	p := &mailboxTestProvider{}
	m, manager := mailboxFixture(t, p, "")
	defer manager.Close()
	manager.QueueParentMessage("report one")
	manager.QueueParentMessage("report two")
	m.Update(parentMessagesReadyMsg{session: m.sessionID()})
	completeModelTurn(t, m)
	calls, _, reqs := p.stats()
	if calls != 1 {
		t.Fatalf("calls=%d", calls)
	}
	body := fmt.Sprint(reqs[0].Messages)
	for _, r := range []string{"report one", "report two"} {
		if strings.Count(body, r) != 1 {
			t.Fatalf("%q delivered %d times: %s", r, strings.Count(body, r), body)
		}
	}
}
func TestSubagentReportDuringGenerationHasNoConcurrentRound(t *testing.T) {
	p := &mailboxTestProvider{firstStarted: make(chan struct{}), release: make(chan struct{})}
	m, manager := mailboxFixture(t, p, "")
	defer manager.Close()
	m.startTurn("prompt")
	<-p.firstStarted
	manager.QueueParentMessage("during generation")
	close(p.release)
	// Wait for original turn to complete; result handler should schedule a continuation.
	completeModelTurn(t, m)
	deadline := time.Now().Add(3 * time.Second)
	for m.turnActive && time.Now().Before(deadline) {
		completeModelTurn(t, m)
	}
	calls, maxActive, reqs := p.stats()
	if calls < 2 || maxActive != 1 {
		t.Fatalf("calls=%d max concurrent=%d", calls, maxActive)
	}
	if !strings.Contains(fmt.Sprint(reqs[1].Messages), "during generation") {
		t.Fatalf("report missing: %+v", reqs[1].Messages)
	}
}
func TestSessionRebindDiscardsPreviousSubagentReports(t *testing.T) {
	p := &mailboxTestProvider{}
	m, manager := mailboxFixture(t, p, "")
	defer manager.Close()
	manager.QueueParentMessage("old report")
	store := m.runtime.Store
	meta, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m.rebindRuntime(&sessions.Runtime{Agent: agent.Runtime{Provider: p, Mailbox: manager}, Store: store, Session: meta, Subagents: manager})
	if manager.HasMessages() {
		t.Fatal("old report remains after switch")
	}
	if _, cmd := m.Update(parentMessagesReadyMsg{session: "stale-session"}); cmd != nil {
		t.Fatal("stale wake restarted session")
	}
	calls, _, _ := p.stats()
	if calls != 0 {
		t.Fatalf("old report triggered calls: %d", calls)
	}
}
func TestCancellationDoesNotRestartForPendingSubagentReport(t *testing.T) {
	p := &mailboxTestProvider{firstStarted: make(chan struct{}), release: make(chan struct{})}
	m, manager := mailboxFixture(t, p, "")
	defer manager.Close()
	m.startTurn("prompt")
	<-p.firstStarted
	manager.QueueParentMessage("pending report")
	m.turnCancel()
	close(p.release)
	completeModelTurn(t, m)
	deadline := time.Now().Add(2 * time.Second)
	for m.turnActive && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	calls, _, _ := p.stats()
	if calls != 1 {
		t.Fatalf("cancelled turn restarted; calls=%d", calls)
	}
}

// task10MCPSession starts an in-memory MCP server exposing one echo tool.
func task10MCPSession(t *testing.T) (*sdk.ClientSession, func()) {
	t.Helper()
	ctx := context.Background()
	server := sdk.NewServer(&sdk.Implementation{Name: "mock", Version: "1.0"}, nil)
	sdk.AddTool(server, &sdk.Tool{Name: "echo", Description: "Echo a message"}, func(ctx context.Context, req *sdk.CallToolRequest, args struct {
		Message string `json:"message"`
	}) (*sdk.CallToolResult, any, error) {
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "Hi " + args.Message}}}, nil, nil
	})
	serverTransport, clientTransport := sdk.NewInMemoryTransports()
	go func() { _, _ = server.Connect(ctx, serverTransport, nil) }()
	client := sdk.NewClient(&sdk.Implementation{Name: "client", Version: "1.0"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("connect mock MCP client: %v", err)
	}
	return session, func() { _ = session.Close() }
}

// TestMCPOverlayToggleUnloadsDynamicTools covers the enable/load/disable
// lifecycle through the /mcp command and the dynamic tool registry.
func TestMCPOverlayToggleUnloadsDynamicTools(t *testing.T) {
	session, done := task10MCPSession(t)
	defer done()
	registry, err := agent.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	definition := config.Integration{Description: "Mock", Transport: "http", URL: "https://mock.invalid"}
	manager := mcp.NewManager(map[string]config.Integration{"mock": definition}, registry, mcp.ManagerOptions{
		Registry: registry,
		Connect: func(context.Context, config.Integration) (*sdk.ClientSession, error) {
			return session, nil
		},
	})
	t.Cleanup(manager.Close)
	runtime := &sessions.Runtime{
		Agent:   agent.Runtime{MCP: manager, Registry: registry},
		Store:   sessions.NewStore(t.TempDir()),
		Session: sessions.Metadata{WorkingDir: t.TempDir()},
	}
	model := New(runtime)
	model.handleInput("/mcp")
	if !strings.Contains(model.overlay, "mock") || !strings.Contains(model.overlay, "idle") {
		t.Fatalf("/mcp overlay = %q", model.overlay)
	}
	if _, err := manager.Load(context.Background(), "mock"); err != nil {
		t.Fatal(err)
	}
	if _, ok := registry.Get("mcp__mock__echo"); !ok {
		t.Fatal("dynamic MCP tool was not registered")
	}
	model.handleInput("/mcp disable mock")
	if manager.IsEnabled("mock") {
		t.Fatal("integration stayed enabled after /mcp disable")
	}
	if _, ok := registry.Get("mcp__mock__echo"); ok {
		t.Fatal("dynamic MCP tool survived disabling the integration")
	}
	if !strings.Contains(model.overlay, "disabled") {
		t.Fatalf("/mcp overlay after disable = %q", model.overlay)
	}
	model.handleInput("/mcp enable mock")
	if !manager.IsEnabled("mock") || !strings.Contains(model.overlay, "idle") {
		t.Fatalf("integration did not re-enable: %q", model.overlay)
	}
}

// TestEventDrivenPaneCapacityQueueAndResize drives capacity through the real
// tool event path, then admits a queued pane and reflows on resize.
// TestSyncSubagentsAttachesMissedSpawnAndFinalizesDroppedCompletion covers
// recovery when live subagent events are missed by a full event channel.
func TestSyncSubagentsAttachesMissedSpawnAndFinalizesDroppedCompletion(t *testing.T) {
	manager := subagents.NewManager(subagents.Options{
		Profiles:      map[string]subagents.Profile{"worker": {Description: "worker"}},
		MaxConcurrent: 1,
		Factory: func(subagents.Profile, string) (subagents.WorkerDeps, error) {
			return subagents.WorkerDeps{Runtime: agent.Runtime{Provider: blockingProvider{}}}, nil
		},
	})
	t.Cleanup(func() { _ = manager.Close() })
	worker, err := manager.Delegate("worker", "recover me", "context")
	if err != nil {
		t.Fatal(err)
	}
	model := New(&sessions.Runtime{Subagents: manager})
	model.subagents = manager
	if cmds := model.syncSubagents(); len(cmds) == 0 {
		t.Fatal("missed spawn event did not attach the nested client")
	}
	if model.nested[worker.ID] == nil || model.panes.Panes[model.nestedPane[worker.ID]] == nil {
		t.Fatal("nested client or subagent pane was not created")
	}
	worker.Cancel()
	select {
	case <-worker.DoneChan():
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not stop")
	}
	model.syncSubagents()
	if pane := model.panes.Panes[model.nestedPane[worker.ID]]; pane == nil || pane.Status != PaneCancelled {
		t.Fatalf("dropped cancellation did not finalize the pane: %+v", pane)
	}
	if child := model.nested[worker.ID]; child == nil || child.status != "subagent cancelled" {
		t.Fatalf("nested client status = %+v", child)
	}
}

func TestEventDrivenPaneCapacityQueueAndResize(t *testing.T) {
	model := New(nil)
	model.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	for i := 0; i < DefaultMaxPanes-1; i++ {
		model.handleEvent(agent.Event{
			Type: agent.EventToolStarted, ToolName: "read_file",
			Call: &agent.ToolCall{ID: fmt.Sprintf("call-%d", i), Name: "read_file", Arguments: json.RawMessage(`{"path":"a"}`)},
		})
	}
	if len(model.panes.Panes) != DefaultMaxPanes || len(model.panes.Queue) != 0 {
		t.Fatalf("panes=%d queue=%d", len(model.panes.Panes), len(model.panes.Queue))
	}
	extra := &agent.ToolCall{ID: "call-extra", Name: "read_file", Arguments: json.RawMessage(`{"path":"b"}`)}
	model.handleEvent(agent.Event{Type: agent.EventToolStarted, ToolName: "read_file", Call: extra})
	if len(model.panes.Queue) != 1 || model.panes.Panes["call-extra"] != nil {
		t.Fatalf("ninth pane was not queued: queue=%d", len(model.panes.Queue))
	}
	first := &agent.ToolCall{ID: "call-0", Name: "read_file", Arguments: json.RawMessage(`{"path":"a"}`)}
	model.handleEvent(agent.Event{Type: agent.EventToolCompleted, ToolName: "read_file", Call: first, Output: "done"})
	if len(model.panes.Queue) != 0 || model.panes.Panes["call-extra"] == nil {
		t.Fatalf("queued pane was not admitted on completion: queue=%d", len(model.panes.Queue))
	}
	model.Update(tea.WindowSizeMsg{Width: 72, Height: 24})
	if len(model.panes.Panes) > DefaultMaxPanes {
		t.Fatalf("resize exceeded pane capacity: %d", len(model.panes.Panes))
	}
	if !model.panes.Tree.Contains(ChatPaneID, model.panes.Width, model.panes.Height) {
		t.Fatal("chat pane left the layout after resize")
	}
}
