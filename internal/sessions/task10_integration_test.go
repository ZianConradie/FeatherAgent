package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
)

// task10StepsProvider replays one scripted stream per provider round.
type task10StepsProvider struct {
	mu       sync.Mutex
	requests []agent.Request
	steps    [][]agent.StreamEvent
}

func (p *task10StepsProvider) Stream(_ context.Context, request agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.mu.Lock()
	p.requests = append(p.requests, request)
	index := len(p.requests) - 1
	p.mu.Unlock()
	out := make(chan agent.StreamEvent, len(p.steps[index]))
	errs := make(chan error, 1)
	for _, step := range p.steps[index] {
		out <- step
	}
	close(out)
	close(errs)
	return out, errs
}

func (p *task10StepsProvider) request(index int) agent.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.requests[index]
}

// task10CancelProvider emits one delta and then waits for cancellation.
type task10CancelProvider struct{ started chan struct{} }

func (p *task10CancelProvider) Stream(ctx context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out := make(chan agent.StreamEvent, 2)
	errs := make(chan error, 1)
	go func() {
		defer close(out)
		defer close(errs)
		out <- agent.StreamEvent{TextDelta: "partial answer"}
		close(p.started)
		<-ctx.Done()
		errs <- ctx.Err()
	}()
	return out, errs
}

// task10SteeringProvider blocks the first round until guidance is queued, then
// returns a tool call so the runtime drains steering before the second round.
type task10SteeringProvider struct {
	mu            sync.Mutex
	requests      []agent.Request
	firstRecorded chan struct{}
	release       chan struct{}
}

func (p *task10SteeringProvider) Stream(_ context.Context, request agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.mu.Lock()
	p.requests = append(p.requests, request)
	round := len(p.requests)
	p.mu.Unlock()
	out := make(chan agent.StreamEvent, 4)
	errs := make(chan error, 1)
	if round == 1 {
		close(p.firstRecorded)
		<-p.release
		out <- agent.StreamEvent{ToolCall: &agent.ToolCall{ID: "call-1", Name: "noop", Arguments: json.RawMessage(`{}`)}, Finish: true}
	} else {
		out <- agent.StreamEvent{TextDelta: "done"}
		out <- agent.StreamEvent{Finish: true}
	}
	close(out)
	close(errs)
	return out, errs
}

func (p *task10SteeringProvider) request(index int) agent.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.requests[index]
}

type task10NoopTool struct{}

func (task10NoopTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{Name: "noop", Description: "noop", Parameters: json.RawMessage(`{"type":"object"}`)}
}

func (task10NoopTool) Execute(context.Context, json.RawMessage) (string, error) { return "ok", nil }

func task10RecordTypes(records []Record) []string {
	types := make([]string, 0, len(records))
	for _, record := range records {
		types = append(types, record.Type)
	}
	return types
}

func task10Contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func TestStreamedTurnPersistsAndResumes(t *testing.T) {
	store := NewStore(t.TempDir())
	metadata, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	provider := &task10StepsProvider{steps: [][]agent.StreamEvent{
		{{TextDelta: "hello "}, {TextDelta: "world"}, {Finish: true}},
	}}
	runtime := &Runtime{Agent: agent.Runtime{Provider: provider, Model: "mock"}, Store: store, Session: metadata}

	events, results := runtime.Run(context.Background(), "greet me")
	var streamed strings.Builder
	for event := range events {
		if event.Type == agent.EventTextDelta {
			streamed.WriteString(event.Text)
		}
	}
	result := <-results
	if result.Err != nil || result.Text != "hello world" || streamed.String() != "hello world" {
		t.Fatalf("streamed result = %+v, text %q", result, streamed.String())
	}

	session, err := store.Load(metadata.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(session.Messages) != 2 || session.Messages[0].Content != "greet me" || session.Messages[1].Content != "hello world" {
		t.Fatalf("persisted messages = %+v", session.Messages)
	}
	types := task10RecordTypes(session.Records)
	if !task10Contains(types, "user_message") || !task10Contains(types, "assistant_delta") || !task10Contains(types, "turn_completed") {
		t.Fatalf("record types = %v", types)
	}

	resumed, err := Resume(store, metadata.ID, runtime.Agent)
	if err != nil {
		t.Fatal(err)
	}
	if len(resumed.Agent.History) != 2 || resumed.Agent.History[1].Content != "hello world" {
		t.Fatalf("resumed history = %+v", resumed.Agent.History)
	}
}

func TestCancelledStreamPersistsPartialTurnAndResumes(t *testing.T) {
	store := NewStore(t.TempDir())
	metadata, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	provider := &task10CancelProvider{started: make(chan struct{})}
	runtime := &Runtime{Agent: agent.Runtime{Provider: provider, Model: "mock"}, Store: store, Session: metadata}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, results := runtime.Run(ctx, "stop me")
	for event := range events {
		if event.Type == agent.EventTextDelta {
			cancel()
		}
	}
	result := <-results
	if !errors.Is(result.Err, context.Canceled) {
		t.Fatalf("cancelled result = %+v", result)
	}

	session, err := store.Load(metadata.ID)
	if err != nil {
		t.Fatal(err)
	}
	types := task10RecordTypes(session.Records)
	if !task10Contains(types, "turn_cancelled") || task10Contains(types, "turn_completed") {
		t.Fatalf("cancelled record types = %v", types)
	}
	if len(session.Messages) != 2 || session.Messages[0].Content != "stop me" || session.Messages[1].Content != "partial answer" {
		t.Fatalf("cancelled messages = %+v", session.Messages)
	}

	resumed, err := Resume(store, metadata.ID, runtime.Agent)
	if err != nil {
		t.Fatal(err)
	}
	if len(resumed.Agent.History) != 2 || resumed.Agent.History[1].Content != "partial answer" {
		t.Fatalf("resumed cancelled history = %+v", resumed.Agent.History)
	}
}

func TestSteeringGuidancePersistsAndReachesTheNextRound(t *testing.T) {
	store := NewStore(t.TempDir())
	metadata, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	provider := &task10SteeringProvider{firstRecorded: make(chan struct{}), release: make(chan struct{})}
	registry, err := agent.NewRegistry(task10NoopTool{})
	if err != nil {
		t.Fatal(err)
	}
	runtime := &Runtime{Agent: agent.Runtime{Provider: provider, Registry: registry, Model: "mock"}, Store: store, Session: metadata}
	steering := make(chan string, 1)

	events, results := runtime.RunWithSteering(context.Background(), "start", steering)
	<-provider.firstRecorded
	steering <- "be concise"
	close(provider.release)
	steered := false
	for event := range events {
		if event.Type == agent.EventSteerAdded && event.Text == "be concise" {
			steered = true
		}
	}
	result := <-results
	if result.Err != nil || result.Text != "done" || !steered {
		t.Fatalf("steered result = %+v, steered=%v", result, steered)
	}

	session, err := store.Load(metadata.ID)
	if err != nil {
		t.Fatal(err)
	}
	steeringRecord := false
	for _, record := range session.Records {
		if record.Type == "steering_message" && record.Content == "be concise" {
			steeringRecord = true
		}
	}
	if !steeringRecord {
		t.Fatalf("steering guidance was not persisted: %+v", session.Records)
	}
	secondRound := provider.request(1)
	found := false
	for _, message := range secondRound.Messages {
		if strings.Contains(message.Content, "Steering guidance: be concise") {
			found = true
		}
	}
	if !found {
		t.Fatalf("second provider round missing steering guidance: %+v", secondRound.Messages)
	}
}
