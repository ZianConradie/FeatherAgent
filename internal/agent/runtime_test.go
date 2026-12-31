package agent

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

type scriptedProvider struct {
	mu       sync.Mutex
	requests []Request
	steps    [][]StreamEvent
	order    *[]string
}

func (p *scriptedProvider) Stream(ctx context.Context, req Request) (<-chan StreamEvent, <-chan error) {
	p.mu.Lock()
	p.requests = append(p.requests, req)
	idx := len(p.requests) - 1
	p.mu.Unlock()
	out := make(chan StreamEvent, len(p.steps[idx]))
	errs := make(chan error)
	for _, e := range p.steps[idx] {
		out <- e
	}
	close(out)
	close(errs)
	return out, errs
}

type testTool struct {
	name  string
	order *[]string
}

func (t testTool) Spec() ToolSpec {
	return ToolSpec{Name: t.name, Parameters: json.RawMessage(`{"type":"object"}`)}
}
func (t testTool) Execute(_ context.Context, _ json.RawMessage) (string, error) {
	*t.order = append(*t.order, t.name)
	return "ran " + t.name, nil
}

func TestRuntimeSequentialCallsAndMultiround(t *testing.T) {
	order := []string{}
	call := func(id, name string) *ToolCall {
		return &ToolCall{ID: id, Name: name, Arguments: json.RawMessage(`{}`)}
	}
	provider := &scriptedProvider{order: &order, steps: [][]StreamEvent{
		{
			{Activity: "GENERATING TOOL CALL", ToolName: "first", ByteCount: 2},
			{Activity: "GENERATING TOOL CALL", ToolName: "second", ByteCount: 2},
			{ToolCall: call("1", "first")},
			{ToolCall: call("2", "second")},
			{Finish: true},
		},
		{{TextDelta: "done"}, {Finish: true}},
	}}
	registry, err := NewRegistry(testTool{"first", &order}, testTool{"second", &order})
	if err != nil {
		t.Fatal(err)
	}
	r := Runtime{Provider: provider, Registry: registry, Model: "mock"}
	events, result := r.Run(context.Background(), "go")
	var types []EventType
	var activities []StreamEvent
	for e := range events {
		types = append(types, e.Type)
		if e.Type == EventProviderActivity {
			activities = append(activities, StreamEvent{
				Activity:  e.Activity,
				ToolName:  e.ToolName,
				ByteCount: e.ByteCount,
			})
		}
	}
	got := <-result
	if got.Err != nil || got.Text != "done" {
		t.Fatalf("result = %+v", got)
	}
	if !reflect.DeepEqual(order, []string{"first", "second"}) {
		t.Fatalf("execution order = %v", order)
	}
	provider.mu.Lock()
	defer provider.mu.Unlock()
	if len(provider.requests) != 2 || len(provider.requests[1].Messages) != 4 {
		t.Fatalf("second request did not contain both results: %+v", provider.requests)
	}
	if types[len(types)-1] != EventCompleted {
		t.Fatalf("last event = %v", types[len(types)-1])
	}
	expectedActivities := []StreamEvent{
		{Activity: "THINKING"},
		{Activity: "GENERATING TOOL CALL", ToolName: "first", ByteCount: 2},
		{Activity: "GENERATING TOOL CALL", ToolName: "second", ByteCount: 2},
		{Activity: "THINKING"},
		{Activity: "THINKING"},
		{Activity: "STREAMING"},
		{Activity: "THINKING"},
	}
	if !reflect.DeepEqual(activities, expectedActivities) {
		t.Fatalf("provider activities = %+v", activities)
	}
	if len(types) < 8 || !reflect.DeepEqual(types[:8], []EventType{
		EventStarted, EventContextSnapshot,
		EventProviderActivity, EventProviderActivity,
		EventProviderActivity, EventProviderActivity,
		EventToolCalls, EventToolStarted,
	}) {
		t.Fatalf("tool-call event ordering = %v", types)
	}
}

func TestRuntimeEmitsFinalContextSnapshot(t *testing.T) {
	provider := &scriptedProvider{steps: [][]StreamEvent{{{TextDelta: "answer"}, {Finish: true}}}}
	registry, err := NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	events, results := (&Runtime{Provider: provider, Registry: registry}).Run(context.Background(), "question")
	var finalSnapshot []Message
	for event := range events {
		if event.Type == EventContextSnapshot {
			finalSnapshot = event.Messages
		}
	}
	if result := <-results; result.Err != nil {
		t.Fatal(result.Err)
	}
	if len(finalSnapshot) != 2 || finalSnapshot[1].Role != "assistant" || finalSnapshot[1].Content != "answer" {
		t.Fatalf("final snapshot = %+v", finalSnapshot)
	}
}

func TestRuntimeCancellationUnblocksWithoutConsumer(t *testing.T) {
	provider := &blockingProvider{started: make(chan struct{})}
	registry, err := NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	r := Runtime{Provider: provider, Registry: registry}
	ctx, cancel := context.WithCancel(context.Background())
	events, result := r.Run(ctx, "stop")
	<-events // Accept the start event; leave later delivery stalled.
	<-provider.started
	cancel()
	select {
	case got := <-result:
		if !errors.Is(got.Err, context.Canceled) {
			t.Fatalf("err = %v", got.Err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancel did not unblock runtime")
	}
	var cancelled bool
	for event := range events {
		cancelled = cancelled || event.Type == EventCancelled
	}
	if !cancelled {
		t.Fatal("cancellation event was not delivered")
	}
}

func TestRuntimeCancellationStopsSequentialToolBatch(t *testing.T) {
	order := []string{}
	started := make(chan struct{})
	call := func(id, name string) *ToolCall {
		return &ToolCall{ID: id, Name: name, Arguments: json.RawMessage(`{}`)}
	}
	provider := &scriptedProvider{steps: [][]StreamEvent{{{ToolCall: call("1", "blocking")}, {ToolCall: call("2", "later")}, {Finish: true}}}}
	registry, err := NewRegistry(waitingTool{started: started, order: &order}, testTool{"later", &order})
	if err != nil {
		t.Fatal(err)
	}
	r := Runtime{Provider: provider, Registry: registry}
	ctx, cancel := context.WithCancel(context.Background())
	events, result := r.Run(ctx, "cancel during tool")
	cancelOnToolStart := make(chan struct{})
	go func() {
		defer close(cancelOnToolStart)
		for event := range events {
			if event.Type == EventToolStarted {
				cancel()
			}
		}
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("blocking tool did not start")
	}
	<-cancelOnToolStart
	got := <-result
	if !errors.Is(got.Err, context.Canceled) {
		t.Fatalf("result error = %v", got.Err)
	}
	if !reflect.DeepEqual(order, []string{"blocking"}) {
		t.Fatalf("executed tools = %v", order)
	}
}

type waitingTool struct {
	started chan struct{}
	order   *[]string
}

func (t waitingTool) Spec() ToolSpec {
	return ToolSpec{Name: "blocking", Parameters: json.RawMessage(`{"type":"object"}`)}
}
func (t waitingTool) Execute(ctx context.Context, _ json.RawMessage) (string, error) {
	*t.order = append(*t.order, "blocking")
	close(t.started)
	<-ctx.Done()
	return "", ctx.Err()
}

func TestRuntimeToolFailureReturnsResultForRecovery(t *testing.T) {
	call := &ToolCall{ID: "bad-call", Name: "broken", Arguments: json.RawMessage(`{}`)}
	provider := &scriptedProvider{steps: [][]StreamEvent{
		{{ToolCall: call}, {Finish: true}},
		{{TextDelta: "recovered"}, {Finish: true}},
	}}
	registry, err := NewRegistry(failingTool{})
	if err != nil {
		t.Fatal(err)
	}
	r := Runtime{Provider: provider, Registry: registry}
	events, result := r.Run(context.Background(), "run")
	var failed bool
	for event := range events {
		failed = failed || event.Type == EventToolFailed
	}
	got := <-result
	if got.Err != nil || got.Text != "recovered" || !failed {
		t.Fatalf("result=%+v tool_failed=%v", got, failed)
	}
	provider.mu.Lock()
	defer provider.mu.Unlock()
	messages := provider.requests[1].Messages
	if len(messages) != 3 || messages[2].ToolCallID != "bad-call" || messages[2].Content != "tool error: expected failure" {
		t.Fatalf("recovery messages = %+v", messages)
	}
}

type failingTool struct{}

func (failingTool) Spec() ToolSpec {
	return ToolSpec{Name: "broken", Parameters: json.RawMessage(`{"type":"object"}`)}
}
func (failingTool) Execute(context.Context, json.RawMessage) (string, error) {
	return "", errors.New("expected failure")
}

func TestControlLoopRejectsBusyAndCancels(t *testing.T) {
	provider := &blockingProvider{started: make(chan struct{})}
	registry, err := NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	controls := make(chan Control)
	loop := (&Runtime{Provider: provider, Registry: registry}).ControlLoop(context.Background(), controls)
	controls <- Control{Type: ControlSubmit, Input: "first"}
	got := make(chan Event, 8)
	go func() {
		for event := range loop {
			got <- event
		}
		close(got)
	}()
	<-provider.started
	controls <- Control{Type: ControlSubmit, Input: "second"}
	hasStarted, hasBusy := false, false
	deadline := time.After(time.Second)
	for !hasStarted || !hasBusy {
		select {
		case event := <-got:
			hasStarted = hasStarted || event.Type == EventStarted
			hasBusy = hasBusy || errors.Is(event.Err, ErrBusy)
		case <-deadline:
			t.Fatalf("start/busy events missing: started=%v busy=%v", hasStarted, hasBusy)
		}
	}
	controls <- Control{Type: ControlCancel}
	cancelled := false
	deadline = time.After(time.Second)
	for !cancelled {
		select {
		case event := <-got:
			cancelled = event.Type == EventCancelled
		case <-deadline:
			t.Fatal("cancel event not received")
		}
	}
	close(controls)
	for range got {
	}
}

type blockingProvider struct{ started chan struct{} }

func (p *blockingProvider) Stream(ctx context.Context, _ Request) (<-chan StreamEvent, <-chan error) {
	close(p.started)
	out := make(chan StreamEvent)
	errs := make(chan error)
	go func() {
		<-ctx.Done()
		close(out)
		close(errs)
	}()
	return out, errs
}

func TestRuntimeLoadsNestedInstructionsBeforeExecutingScopedTool(t *testing.T) {
	order := []string{}
	call := func(id string) *ToolCall {
		return &ToolCall{ID: id, Name: "edit", Arguments: json.RawMessage(`{"path":"src/file.go"}`)}
	}
	provider := &scriptedProvider{steps: [][]StreamEvent{
		{{ToolCall: call("first")}, {Finish: true}},
		{{ToolCall: call("second")}, {Finish: true}},
		{{TextDelta: "done"}, {Finish: true}},
	}}
	registry, err := NewRegistry(testTool{"edit", &order})
	if err != nil {
		t.Fatal(err)
	}
	root := "# Active repository instructions\nroot rules"
	nested := "# Active repository instructions\nroot rules\nnested rules"
	activeNested := false
	refresh := func(paths ...string) (string, []string, bool, error) {
		for _, path := range paths {
			if strings.HasPrefix(path, "src") {
				changed := !activeNested
				activeNested = true
				return nested, []string{"AGENTS.md", "src/FEATHER.md"}, changed, nil
			}
		}
		if activeNested {
			return nested, []string{"AGENTS.md", "src/FEATHER.md"}, false, nil
		}
		return root, []string{"AGENTS.md"}, false, nil
	}
	runtime := Runtime{Provider: provider, Registry: registry, SystemPrompt: "base", RefreshInstructions: refresh}
	events, result := runtime.Run(context.Background(), "change src/file.go")
	for range events {
	}
	if got := <-result; got.Err != nil || got.Text != "done" {
		t.Fatalf("result %+v", got)
	}
	if !reflect.DeepEqual(order, []string{"edit"}) {
		t.Fatalf("tool ran before nested instructions were provided: %v", order)
	}
	provider.mu.Lock()
	defer provider.mu.Unlock()
	if len(provider.requests) != 3 {
		t.Fatalf("provider calls %d", len(provider.requests))
	}
	found := false
	for _, message := range provider.requests[1].Messages {
		if message.Role == "system" && strings.Contains(message.Content, "nested rules") {
			found = true
		}
	}
	if !found {
		t.Fatalf("nested instructions missing from retry request: %+v", provider.requests[1].Messages)
	}
}

func TestInstructionPathExtractionOnlyUsesPathFields(t *testing.T) {
	got := instructionPaths(json.RawMessage(`{"path":"src/a.go","content":"secret/not-a-path","cwd":"pkg","files":["a","b"],"nested":{"directory":"docs"}}`))
	want := []string{"a", "b", "docs", "pkg", "src/a.go"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("paths = %#v", got)
	}
}

type ephemeralImageTool struct{}

func (ephemeralImageTool) Spec() ToolSpec {
	return ToolSpec{Name: "computer_use", Parameters: json.RawMessage(`{"type":"object"}`)}
}
func (ephemeralImageTool) Execute(context.Context, json.RawMessage) (string, error) {
	return "unused", nil
}
func (ephemeralImageTool) ExecuteWithImage(context.Context, json.RawMessage) (string, *ImageContent, error) {
	return `{"ok":true}`, &ImageContent{MIMEType: "image/jpeg", Data: []byte{1, 2, 3}}, nil
}

func TestRuntimePassesScreenshotToNextModelRoundEphemerally(t *testing.T) {
	provider := &scriptedProvider{steps: [][]StreamEvent{{{ToolCall: &ToolCall{ID: "shot", Name: "computer_use", Arguments: json.RawMessage(`{"action":"screenshot"}`)}}, {Finish: true}}, {{TextDelta: "seen"}, {Finish: true}}}}
	registry, err := NewRegistry(ephemeralImageTool{})
	if err != nil {
		t.Fatal(err)
	}
	runtime := Runtime{Provider: provider, Registry: registry, Model: "mock"}
	events, result := runtime.Run(context.Background(), "inspect desktop")
	for range events {
	}
	if got := <-result; got.Err != nil || got.Text != "seen" {
		t.Fatalf("result=%+v", got)
	}
	provider.mu.Lock()
	defer provider.mu.Unlock()
	if len(provider.requests) != 2 {
		t.Fatalf("requests=%d", len(provider.requests))
	}
	found := false
	for _, message := range provider.requests[1].Messages {
		if len(message.Images) == 1 {
			found = true
			if message.Images[0].MIMEType != "image/jpeg" {
				t.Fatalf("image=%+v", message.Images[0])
			}
		}
	}
	if !found {
		t.Fatal("screenshot was not delivered to the following provider request")
	}
}

type indexedImageTool struct {
	images map[string]ImageContent
	calls  []string
}

func (t *indexedImageTool) Spec() ToolSpec {
	return ToolSpec{Name: "computer_use", Parameters: json.RawMessage(`{"type":"object"}`)}
}
func (t *indexedImageTool) Execute(_ context.Context, raw json.RawMessage) (string, error) {
	text, _, err := t.ExecuteWithImage(context.Background(), raw)
	return text, err
}
func (t *indexedImageTool) ExecuteWithImage(_ context.Context, raw json.RawMessage) (string, *ImageContent, error) {
	var args struct {
		Display string `json:"display"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return "", nil, err
	}
	t.calls = append(t.calls, args.Display)
	image, ok := t.images[args.Display]
	if !ok {
		return "", nil, errors.New("unknown fixture display")
	}
	return `{"ok":true,"display":"` + args.Display + `"}`, &image, nil
}

func TestRuntimePassesMultipleScreenshotCallsInOneRoundToModel(t *testing.T) {
	first := ImageContent{MIMEType: "image/jpeg", Data: []byte("first-display-jpeg")}
	second := ImageContent{MIMEType: "image/png", Data: []byte("second-display-png")}
	tool := &indexedImageTool{images: map[string]ImageContent{"left": first, "right": second}}
	provider := &scriptedProvider{steps: [][]StreamEvent{
		{
			{ToolCall: &ToolCall{ID: "shot-left", Name: "computer_use", Arguments: json.RawMessage(`{"action":"screenshot","display":"left"}`)}},
			{ToolCall: &ToolCall{ID: "shot-right", Name: "computer_use", Arguments: json.RawMessage(`{"action":"screenshot","display":"right"}`)}},
			{Finish: true},
		},
		{{TextDelta: "inspected both"}, {Finish: true}},
	}}
	registry, err := NewRegistry(tool)
	if err != nil {
		t.Fatal(err)
	}
	runtime := Runtime{Provider: provider, Registry: registry, Model: "mock"}
	events, result := runtime.Run(context.Background(), "inspect both displays")
	var snapshots [][]Message
	for event := range events {
		if event.Type == EventContextSnapshot {
			snapshots = append(snapshots, event.Messages)
		}
	}
	if got := <-result; got.Err != nil || got.Text != "inspected both" {
		t.Fatalf("result=%+v", got)
	}
	if !reflect.DeepEqual(tool.calls, []string{"left", "right"}) {
		t.Fatalf("tool calls=%v, want left then right", tool.calls)
	}
	provider.mu.Lock()
	defer provider.mu.Unlock()
	if len(provider.requests) != 2 {
		t.Fatalf("provider requests=%d, want 2", len(provider.requests))
	}
	// The context snapshot emitted immediately before the follow-up round must
	// still carry both screenshots; trimming happens only after delivery.
	if len(snapshots) < 3 {
		t.Fatalf("context snapshots=%d, want initial, follow-up, and final", len(snapshots))
	}
	countImages := func(messages []Message) int {
		total := 0
		for _, message := range messages {
			total += len(message.Images)
		}
		return total
	}
	if got := countImages(snapshots[1]); got != 2 {
		t.Fatalf("follow-up context snapshot images=%d, want 2: %+v", got, snapshots[1])
	}
	if got := countImages(snapshots[len(snapshots)-1]); got != 0 {
		t.Fatalf("final context snapshot retained images=%d, want turn-local cleanup", got)
	}

	messages := provider.requests[1].Messages
	var toolTexts []string
	var imageMessages []Message
	for _, message := range messages {
		if message.Role == "tool" {
			toolTexts = append(toolTexts, message.Content)
		}
		if len(message.Images) > 0 {
			imageMessages = append(imageMessages, message)
		}
	}
	wantToolTexts := []string{`{"ok":true,"display":"left"}`, `{"ok":true,"display":"right"}`}
	if !reflect.DeepEqual(toolTexts, wantToolTexts) {
		t.Fatalf("tool result text=%v, want %v", toolTexts, wantToolTexts)
	}
	if len(imageMessages) != 2 {
		t.Fatalf("follow-up image messages=%d, want 2: %+v", len(imageMessages), messages)
	}
	for i, want := range []ImageContent{first, second} {
		message := imageMessages[i]
		if message.Role != "user" || len(message.Images) != 1 || !reflect.DeepEqual(message.Images[0], want) {
			t.Fatalf("image message %d=%+v, want role user with %+v", i, message, want)
		}
	}
	if !strings.Contains(imageMessages[0].Content, "Desktop screenshot attached") || !strings.Contains(imageMessages[1].Content, "Desktop screenshot attached") {
		t.Fatalf("image messages missing untrusted-desktop guidance: %+v", imageMessages)
	}
}
