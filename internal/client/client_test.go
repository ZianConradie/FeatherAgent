package client

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/interaction"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/usage"
)

type fakeAPI struct {
	subscribe func(context.Context, string, uint64) (*Subscription, error)
	history   func(context.Context, string) ([]HistoryRecord, error)
	respond   func(context.Context, string, string, string, []string) error
}

func (f fakeAPI) Create(context.Context, string) (Session, error)        { return Session{}, nil }
func (f fakeAPI) Resume(context.Context, string) (Session, error)        { return Session{}, nil }
func (f fakeAPI) List(context.Context) ([]Session, error)                { return nil, nil }
func (f fakeAPI) Close(context.Context, string) error                    { return nil }
func (f fakeAPI) Start(context.Context, string, string) (Turn, error)    { return Turn{}, nil }
func (f fakeAPI) Cancel(context.Context, string) error                   { return nil }
func (f fakeAPI) EmergencyStopComputerUse(context.Context, string) error { return nil }
func (f fakeAPI) Queue(context.Context, string, string) error            { return nil }
func (f fakeAPI) PauseQueue(context.Context, string) error               { return nil }
func (f fakeAPI) ResumeQueue(context.Context, string) error              { return nil }
func (f fakeAPI) ClearQueue(context.Context, string) error               { return nil }
func (f fakeAPI) Steer(context.Context, string, string) error            { return nil }
func (f fakeAPI) Subscribe(c context.Context, s string, n uint64) (*Subscription, error) {
	return f.subscribe(c, s, n)
}
func (f fakeAPI) PendingInteractions(context.Context, string) ([]Interaction, error) { return nil, nil }
func (f fakeAPI) RespondInteraction(c context.Context, s, t, i string, a []string) error {
	return f.respond(c, s, t, i, a)
}
func (f fakeAPI) History(c context.Context, s string) ([]HistoryRecord, error) {
	return f.history(c, s)
}
func (f fakeAPI) Config(context.Context, string, gateway.ConfigScope) (Config, error) {
	return Config{}, nil
}
func (f fakeAPI) UpdateConfig(context.Context, string, ConfigUpdate) error { return nil }
func (f fakeAPI) Usage(context.Context, string) ([]Usage, error)           { return nil, nil }
func (f fakeAPI) ListSkills(context.Context, string) ([]Skill, error)      { return nil, nil }
func (f fakeAPI) ReadSkill(context.Context, string, string, string) (SkillContent, error) {
	return SkillContent{}, nil
}
func (f fakeAPI) InvokeSkill(context.Context, string, string, string) (Turn, error) {
	return Turn{}, nil
}
func (f fakeAPI) Compact(context.Context, string) (Compaction, error) { return Compaction{}, nil }

func TestCopySnapshotPreservesMessagesAndInteractionQuestions(t *testing.T) {
	s := gateway.Snapshot{Session: sessions.Metadata{ID: "s"}, ActiveStreamText: "published prefix", Configuration: &gateway.ConfigView{Context: config.Context{WindowTokens: 42}}, Messages: []agent.Message{{Role: "assistant", Content: "hello", ToolCalls: []agent.ToolCall{{ID: "c", Name: "read", Arguments: json.RawMessage(`{"path":"x"}`)}}}}, Interactions: []gateway.Interaction{{ID: "i", Questions: []interaction.Question{{Question: "pick", Choices: []string{"a", "b"}}}}}}
	out := copySnapshot(s)
	if out.ActiveStreamText != "published prefix" {
		t.Fatalf("active stream prefix was not copied: %q", out.ActiveStreamText)
	}
	if len(out.Messages) != 1 || len(out.Messages[0].ToolCalls) != 1 || out.Messages[0].ToolCalls[0].Arguments != `{"path":"x"}` {
		t.Fatalf("message conversion lost tool calls: %+v", out.Messages)
	}
	if out.Configuration == nil || out.Configuration.Context.WindowTokens != 42 {
		t.Fatalf("snapshot config missing: %+v", out.Configuration)
	}
	if len(out.Interactions) != 1 || len(out.Interactions[0].Questions) != 1 || len(out.Interactions[0].Questions[0].Options) != 2 {
		t.Fatalf("interaction conversion incomplete: %+v", out.Interactions)
	}
}
func TestConvertEventsCancellationDoesNotLeakSender(t *testing.T) {
	in := make(chan gateway.Event)
	ctx, cancel := context.WithCancel(context.Background())
	out := convertEvents(in, ctx.Done())
	cancel()
	select {
	case _, ok := <-out:
		if ok {
			t.Fatal("unexpected event")
		}
	case <-time.After(time.Second):
		t.Fatal("conversion goroutine leaked")
	}
}
func TestGatewayAdapterHistoryPreservesCalls(t *testing.T) {
	root := t.TempDir()
	store := sessions.NewStore(root)
	m, e := store.Create(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	if e = store.Append(m.ID, sessions.Record{Type: "assistant", Calls: []agent.ToolCall{{ID: "c", Name: "tool", Arguments: json.RawMessage(`{"x":1}`)}}}); e != nil {
		t.Fatal(e)
	}
	if e = store.Append(m.ID, sessions.Record{Type: "tool_result", ToolCallID: "c", ToolName: "tool", Output: "done"}); e != nil {
		t.Fatal(e)
	}
	a := &GatewayAdapter{Store: store}
	h, e := a.History(context.Background(), m.ID)
	if e != nil {
		t.Fatal(e)
	}
	if len(h) != 2 || len(h[0].Calls) != 1 || h[0].Calls[0].Arguments != `{"x":1}` || len(h[0].ToolResults) != 1 || h[0].ToolResults[0].Output != "done" {
		t.Fatalf("history calls lost: %+v", h)
	}
}

func TestGatewayAdapterQueueControlsRespectContext(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	g, err := gateway.New(gateway.Options{Store: sessions.NewStore(root + "/sessions")})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Shutdown()
	s, err := g.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := NewGatewayAdapter(g, sessions.NewStore(root+"/sessions"))
	for _, op := range []func(context.Context, string) error{a.PauseQueue, a.ResumeQueue, a.ClearQueue} {
		if err := op(ctx, s.Session.ID); err != nil {
			t.Fatal(err)
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := a.PauseQueue(canceled, s.Session.ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("PauseQueue context error=%v", err)
	}
	if err := a.ResumeQueue(canceled, s.Session.ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("ResumeQueue context error=%v", err)
	}
	if err := a.ClearQueue(canceled, s.Session.ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("ClearQueue context error=%v", err)
	}
}

func TestClientQueueSnapshotAndEventDTO(t *testing.T) {
	source := gateway.Snapshot{Session: sessions.Metadata{ID: "session"}, Queue: gateway.QueueState{Paused: true, Messages: []gateway.QueuedMessage{{ID: "m1", Text: "hello", Order: 7}}}}
	got := copySnapshot(source)
	if !got.Queue.Paused || len(got.Queue.Messages) != 1 || got.Queue.Messages[0].Order != 7 || got.Queue.Messages[0].ID != "m1" {
		t.Fatalf("queue snapshot=%+v", got.Queue)
	}
	ev := gateway.Event{SessionID: "session", Sequence: 3, Queue: &gateway.QueueUpdate{Action: "scheduled", MessageID: "m1", TurnID: "turn-1", State: source.Queue}}
	converted := <-convertEvents(channelOf(ev), make(chan struct{}))
	if converted.Queue == nil || converted.Queue.TurnID != "turn-1" || converted.Queue.MessageID != "m1" {
		t.Fatalf("queue event=%+v", converted)
	}
}
func channelOf(e gateway.Event) <-chan gateway.Event {
	ch := make(chan gateway.Event, 1)
	ch <- e
	close(ch)
	return ch
}

func TestCloneIntegrationMapDeepCopiesCredentialFields(t *testing.T) {
	enabled := true
	source := map[string]config.Integration{"mcp": {Args: []string{"one"}, Env: map[string]string{"A": "env:TOKEN"}, Headers: map[string]string{"Authorization": "env:AUTH"}, Enabled: &enabled}}
	cloned := cloneIntegrationMap(source)
	x := cloned["mcp"]
	x.Args[0] = "changed"
	x.Env["A"] = "changed"
	x.Headers["Authorization"] = "changed"
	*x.Enabled = false
	cloned["mcp"] = x
	original := source["mcp"]
	if original.Args[0] != "one" || original.Env["A"] != "env:TOKEN" || original.Headers["Authorization"] != "env:AUTH" || !*original.Enabled {
		t.Fatalf("nested config copy aliases source: %+v", original)
	}
}

func TestGatewayAdapterSkillOperations(t *testing.T) {
	root := t.TempDir()
	project := t.TempDir()
	g, err := gateway.New(gateway.Options{Store: sessions.NewStore(root + "/sessions")})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Shutdown()
	s, err := g.Create(context.Background(), project)
	if err != nil {
		t.Fatal(err)
	}
	skillDir := project + "/.featheragent/skills/adapter-check"
	if err = os.MkdirAll(skillDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(skillDir+"/SKILL.md", []byte("---\nname: adapter-check\ndescription: adapter test\n---\nUse this skill."), 0600); err != nil {
		t.Fatal(err)
	}
	a := NewGatewayAdapter(g, nil)
	list, err := a.ListSkills(context.Background(), s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range list {
		if item.Name == "adapter-check" {
			found = true
		}
	}
	if !found {
		t.Fatalf("skill missing through client API: %+v", list)
	}
	doc, err := a.ReadSkill(context.Background(), s.Session.ID, "adapter-check", "SKILL.md")
	if err != nil || !strings.Contains(doc.Content, "Use this skill") {
		t.Fatalf("read=%+v err=%v", doc, err)
	}
	turn, err := a.InvokeSkill(context.Background(), s.Session.ID, "adapter-check", "run")
	if err != nil {
		t.Fatal(err)
	}
	for range turn.Events {
	}
	select {
	case result := <-turn.Result:
		if result.Err != nil {
			t.Fatal(result.Err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("skill turn timed out")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.ListSkills(canceled, s.Session.ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled list error=%v", err)
	}
}

type clientCompactor struct{}

func (clientCompactor) Compact(context.Context, agent.CompactionRequest) (agent.CompactionResult, error) {
	return agent.CompactionResult{}, nil
}
func TestGatewayAdapterCompactRespectsContextAndExposesEvents(t *testing.T) {
	root := t.TempDir()
	g, err := gateway.New(gateway.Options{Store: sessions.NewStore(root + "/sessions")})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Shutdown()
	s, err := g.Create(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := g.Get(s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	runtime.Agent.Compactor = clientCompactor{}
	a := NewGatewayAdapter(g, nil)
	h, err := a.Compact(context.Background(), s.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	gotStarted, gotCompleted := false, false
	for event := range h.Events {
		gotStarted = gotStarted || event.Type == agent.EventStarted
		gotCompleted = gotCompleted || event.Type == agent.EventCompleted
	}
	result := <-h.Result
	if result.Err != nil || !gotStarted || !gotCompleted {
		t.Fatalf("result=%+v started=%v completed=%v", result, gotStarted, gotCompleted)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.Compact(canceled, s.Session.ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled compact=%v", err)
	}
}

func TestClientAttachmentSwitchDetachAndReattachKeepsGatewayRuntime(t *testing.T) {
	root := t.TempDir()
	store := sessions.NewStore(root + "/sessions")
	g, err := gateway.New(gateway.Options{Store: store, UsageStore: usage.NewStore(root + "/usage.jsonl")})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Shutdown()
	ctx := context.Background()
	api := NewGatewayAdapter(g, store)
	a, err := api.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b, err := api.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runtimeA, err := g.Get(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	clientA, err := api.Subscribe(ctx, a.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	clientB, err := api.Subscribe(ctx, a.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if clientA.Snapshot.Session.ID != a.ID || clientB.Snapshot.Session.ID != a.ID {
		t.Fatal("initial attachment snapshot does not match session")
	}
	// Switching is detach followed by attach: it must not close/cancel session A.
	clientA.Close()
	clientA.Close()
	select {
	case <-clientA.Done():
	case <-time.After(time.Second):
		t.Fatal("detach did not complete")
	}
	if _, err = g.Get(a.ID); err != nil {
		t.Fatalf("detach destroyed live runtime: %v", err)
	}
	switched, err := api.Subscribe(ctx, b.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	switched.Close()
	if _, err = g.Get(b.ID); err != nil {
		t.Fatalf("detaching switched session destroyed runtime: %v", err)
	}
	// Client B remains independently attached while A reattaches from a snapshot.
	reattached, err := api.Subscribe(ctx, a.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if reattached.Snapshot.Session.ID != a.ID || reattached.Snapshot.Sequence != 0 {
		t.Fatalf("reattach snapshot=%+v", reattached.Snapshot)
	}
	if got, err := g.Get(a.ID); err != nil || got != runtimeA {
		t.Fatalf("reattach changed runtime: %p != %p err=%v", got, runtimeA, err)
	}
	reattached.Close()
	clientB.Close()
}

func TestAttachingPersistedSessionResumesAndGatewayShutdownOwnsCleanup(t *testing.T) {
	root := t.TempDir()
	store := sessions.NewStore(root + "/sessions")
	meta, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	g, err := gateway.New(gateway.Options{Store: store, UsageStore: usage.NewStore(root + "/usage.jsonl")})
	if err != nil {
		t.Fatal(err)
	}
	api := NewGatewayAdapter(g, store)
	ctx := context.Background()
	session, err := api.Resume(ctx, meta.ID)
	if err != nil || session.ID != meta.ID {
		t.Fatalf("resume=%+v err=%v", session, err)
	}
	sub, err := api.Subscribe(ctx, meta.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if sub.Snapshot.Session.ID != meta.ID {
		t.Fatalf("snapshot=%+v", sub.Snapshot.Session)
	}
	sub.Close()
	if _, err = g.Get(meta.ID); err != nil {
		t.Fatalf("detach removed resumed runtime: %v", err)
	}
	if err = g.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if _, err = g.Get(meta.ID); !errors.Is(err, gateway.ErrClosed) {
		t.Fatalf("Get after gateway shutdown=%v", err)
	}
}

func TestHistoryAssociatesToolResultsWithTurnIdentity(t *testing.T) {
	root := t.TempDir()
	store := sessions.NewStore(root + "/sessions")
	meta, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	call := agent.ToolCall{ID: "call-one", Name: "read_file"}
	for _, r := range []sessions.Record{{Type: "user_message", Content: "first"}, {Type: "tool_calls", Calls: []agent.ToolCall{call}}, {Type: "tool_result", Call: &call, ToolCallID: call.ID, ToolName: call.Name, Output: "first output"}, {Type: "user_message", Content: "second"}, {Type: "tool_calls", Calls: []agent.ToolCall{call}}, {Type: "tool_result", Call: &call, ToolCallID: call.ID, ToolName: call.Name, Output: "second output"}} {
		if err := store.Append(meta.ID, r); err != nil {
			t.Fatal(err)
		}
	}
	h, err := (&GatewayAdapter{Store: store}).History(context.Background(), meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, record := range h {
		for _, result := range record.ToolResults {
			got[result.Output] = result.TurnID
		}
	}
	if got["first output"] == "" || got["second output"] == "" || got["first output"] == got["second output"] {
		t.Fatalf("turn mapping=%v", got)
	}
	owners := map[string]int{}
	for _, record := range h {
		for _, result := range record.ToolResults {
			owners[result.Output]++
		}
	}
	if owners["first output"] != 1 || owners["second output"] != 1 {
		t.Fatalf("tool results attached to unrelated records: %#v", owners)
	}
}

func TestGatewayResumeReusesLiveRuntimeAndCloseIsExplicit(t *testing.T) {
	root := t.TempDir()
	store := sessions.NewStore(root + "/sessions")
	g, err := gateway.New(gateway.Options{Store: store})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	first, err := g.Create(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	attached, err := g.Resume(ctx, first.Session.ID)
	if err != nil || attached != first {
		t.Fatalf("live resume runtime=%p first=%p err=%v", attached, first, err)
	}
	sub, err := g.Subscribe(first.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	sub.Close()
	if got, err := g.Get(first.Session.ID); err != nil || got != first {
		t.Fatalf("unsubscribe closed runtime: %p err=%v", got, err)
	}
	if err := g.CloseSession(first.Session.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Get(first.Session.ID); !errors.Is(err, gateway.ErrNotFound) {
		t.Fatalf("Get after explicit close=%v", err)
	}
	if err := g.Shutdown(); err != nil {
		t.Fatal(err)
	}
}
