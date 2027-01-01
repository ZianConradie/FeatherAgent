package sessions

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
)

type historyProvider struct{ requests chan agent.Request }

func (p *historyProvider) Stream(_ context.Context, request agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.requests <- request
	out := make(chan agent.StreamEvent, 2)
	out <- agent.StreamEvent{TextDelta: "resumed"}
	out <- agent.StreamEvent{Finish: true}
	close(out)
	errs := make(chan error)
	close(errs)
	return out, errs
}

func TestAskSideQuestionUsesCopyAndOmitsTools(t *testing.T) {
	provider := &historyProvider{requests: make(chan agent.Request, 1)}
	runtime := &Runtime{Agent: agent.Runtime{Provider: provider, Model: "test", Effort: "low"}}
	snapshot := []agent.Message{{Role: "user", Content: "main context"}}
	stream, errorsOut := runtime.AskSideQuestion(context.Background(), snapshot, "side question")
	for stream != nil || errorsOut != nil {
		select {
		case _, ok := <-stream:
			if !ok {
				stream = nil
			}
		case err, ok := <-errorsOut:
			if ok && err != nil {
				t.Fatal(err)
			}
			if !ok {
				errorsOut = nil
			}
		}
	}
	request := <-provider.requests
	if len(snapshot) != 1 || len(request.Messages) != 2 || request.Messages[1].Content != "side question" || len(request.Tools) != 0 {
		t.Fatalf("side request changed snapshot or included tools: snapshot=%+v request=%+v", snapshot, request)
	}
}

type sessionImageTool struct{ image agent.ImageContent }

func (sessionImageTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{Name: "computer_use", Parameters: json.RawMessage(`{"type":"object"}`)}
}
func (t sessionImageTool) Execute(context.Context, json.RawMessage) (string, error) {
	return `{"ok":true,"width":32,"height":24}`, nil
}
func (t sessionImageTool) ExecuteWithImage(context.Context, json.RawMessage) (string, *agent.ImageContent, error) {
	image := t.image
	return `{"ok":true,"width":32,"height":24}`, &image, nil
}

func TestScreenshotImagesStayTurnLocalAndNeverPersist(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "sessions"))
	meta, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	imageData := []byte("FEATHER_UNIQUE_SCREENSHOT_BYTES_9f3c1a7e")
	imageB64 := base64.StdEncoding.EncodeToString(imageData)
	image := agent.ImageContent{MIMEType: "image/jpeg", Data: imageData}
	registry, err := agent.NewRegistry(sessionImageTool{image: image})
	if err != nil {
		t.Fatal(err)
	}
	provider := &task10StepsProvider{steps: [][]agent.StreamEvent{
		{
			{ToolCall: &agent.ToolCall{ID: "shot-1", Name: "computer_use", Arguments: json.RawMessage(`{"action":"screenshot"}`)}},
			{Finish: true},
		},
		{{TextDelta: "I saw the desktop"}, {Finish: true}},
	}}
	rt := &Runtime{Agent: agent.Runtime{Provider: provider, Registry: registry, Model: "test"}, Store: store, Session: meta}
	events, result := rt.Run(context.Background(), "take a screenshot")
	var eventJSON []string
	for event := range events {
		data, marshalErr := json.Marshal(event)
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		eventJSON = append(eventJSON, string(data))
	}
	if got := <-result; got.Err != nil || got.Text != "I saw the desktop" {
		t.Fatalf("result=%+v", got)
	}
	// The follow-up provider request did receive the screenshot.
	followup := provider.request(1)
	found := false
	for _, message := range followup.Messages {
		for _, gotImage := range message.Images {
			if gotImage.MIMEType == image.MIMEType && string(gotImage.Data) == string(imageData) {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("screenshot missing from follow-up provider request: %+v", followup.Messages)
	}
	for _, encoded := range eventJSON {
		if strings.Contains(encoded, imageB64) || strings.Contains(encoded, string(imageData)) {
			t.Fatalf("runtime event JSON leaked image bytes: %s", encoded)
		}
	}
	// No persisted file (session records, metadata, archives, etc.) may contain
	// either the raw marker or its base64 representation.
	root := filepath.Dir(store.Root)
	checked := 0
	err = filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		checked++
		if strings.Contains(string(data), imageB64) || strings.Contains(string(data), string(imageData)) {
			t.Fatalf("persisted file %s leaked screenshot bytes", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("persistence leak check inspected no files")
	}
	loaded, err := store.Load(meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, message := range loaded.Messages {
		if len(message.Images) != 0 {
			t.Fatalf("persisted replay message retained images: %+v", message)
		}
	}
	recordsJSON, err := json.Marshal(loaded.Records)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(recordsJSON), imageB64) || strings.Contains(string(recordsJSON), string(imageData)) {
		t.Fatalf("persisted records leaked screenshot bytes: %s", recordsJSON)
	}
	// Reattach after turn completion must start a fresh provider round without
	// reviving the previous turn's screenshot.
	nextProvider := &task10StepsProvider{steps: [][]agent.StreamEvent{{{TextDelta: "new turn"}, {Finish: true}}}}
	resumed, err := Resume(store, meta.ID, agent.Runtime{Provider: nextProvider, Model: "test"})
	if err != nil {
		t.Fatal(err)
	}
	nextEvents, nextResult := resumed.Run(context.Background(), "follow up")
	for range nextEvents {
	}
	if got := <-nextResult; got.Err != nil || got.Text != "new turn" {
		t.Fatalf("resumed result=%+v", got)
	}
	nextRequest := nextProvider.request(0)
	for _, message := range nextRequest.Messages {
		if len(message.Images) != 0 {
			t.Fatalf("reattached request revived screenshot image: %+v", message)
		}
	}
	requestJSON, err := json.Marshal(nextRequest.Messages)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(requestJSON), imageB64) || strings.Contains(string(requestJSON), string(imageData)) {
		t.Fatalf("reattached request leaked screenshot bytes: %s", requestJSON)
	}
}

func TestResumeRestoresMessagesForNextRuntimeTurn(t *testing.T) {
	store := NewStore(t.TempDir())
	metadata, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	call := agent.ToolCall{ID: "saved-call", Name: "echo", Arguments: json.RawMessage(`{"message":"saved"}`)}
	for _, record := range []Record{
		{Type: "user_message", Content: "old question"},
		{Type: "assistant_delta", Content: "old answer"},
		{Type: "tool_calls", Calls: []agent.ToolCall{call}},
		{Type: "tool_result", ToolCallID: call.ID, Output: "saved result"},
	} {
		if err := store.Append(metadata.ID, record); err != nil {
			t.Fatal(err)
		}
	}
	provider := &historyProvider{requests: make(chan agent.Request, 1)}
	resumed, err := Resume(store, metadata.ID, agent.Runtime{Provider: provider, Model: "test"})
	if err != nil {
		t.Fatal(err)
	}
	events, results := resumed.Run(context.Background(), "new question")
	for range events {
	}
	if result := <-results; result.Err != nil || result.Text != "resumed" {
		t.Fatalf("result = %+v", result)
	}
	request := <-provider.requests
	if len(request.Messages) != 4 || request.Messages[0].Content != "old question" || request.Messages[1].Content != "old answer" || len(request.Messages[1].ToolCalls) != 1 || request.Messages[2].ToolCallID != "saved-call" || request.Messages[3].Content != "new question" {
		t.Fatalf("resumed messages = %+v", request.Messages)
	}
}

func TestResumeRebindsSessionScopedTodoState(t *testing.T) {
	store := NewStore(t.TempDir())
	workDir := t.TempDir()
	first, err := store.Create(workDir)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.Create(workDir)
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte(`{"revision":2,"items":[]}`)
	if err := store.Append(first.ID, Record{Type: "todo_updated", Content: string(payload)}); err != nil {
		t.Fatal(err)
	}
	binder := &todoBinderTool{}
	registry, err := agent.NewRegistry(binder)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Resume(store, first.ID, agent.Runtime{Registry: registry}); err != nil {
		t.Fatal(err)
	}
	if binder.owner != first.ID || binder.workDir != workDir || string(binder.persisted) != string(payload) {
		t.Fatalf("first bind = owner %q workDir %q persisted %q", binder.owner, binder.workDir, binder.persisted)
	}
	binder = &todoBinderTool{}
	registry, err = agent.NewRegistry(binder)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Resume(store, second.ID, agent.Runtime{Registry: registry}); err != nil {
		t.Fatal(err)
	}
	if binder.owner != second.ID || len(binder.persisted) != 0 {
		t.Fatalf("second bind leaked state: owner %q persisted %q", binder.owner, binder.persisted)
	}
}

type todoBinderTool struct {
	workDir   string
	owner     string
	persisted []byte
}

func (t *todoBinderTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{Name: "todo", Description: "test binder", Parameters: json.RawMessage(`{"type":"object"}`)}
}

func (t *todoBinderTool) Execute(context.Context, json.RawMessage) (string, error) {
	return "", nil
}

func (t *todoBinderTool) BindSession(workDir, owner string, persisted []byte) error {
	t.workDir = workDir
	t.owner = owner
	t.persisted = append([]byte(nil), persisted...)
	return nil
}

func TestReasoningPersistedOnceOutsideModelMessages(t *testing.T) {
	store := NewStore(t.TempDir())
	meta, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := &reasoningProvider{requests: make(chan agent.Request, 1)}
	rt := &Runtime{Agent: agent.Runtime{Provider: p}, Store: store, Session: meta}
	ev, res := rt.Run(context.Background(), "question")
	for range ev {
	}
	if r := <-res; r.Err != nil {
		t.Fatal(r.Err)
	}
	session, err := store.Load(meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, r := range session.Records {
		if r.Type == "reasoning_block" {
			count++
			if r.Content != "explicit thought" {
				t.Fatalf("block persistence=%+v", r)
			}
		}
	}
	if count != 1 {
		t.Fatalf("reasoning block records=%d records=%+v", count, session.Records)
	}
	if len(session.Messages) != 2 || session.Messages[0].Content != "question" || session.Messages[1].Content != "answer" {
		t.Fatalf("reasoning leaked to context: %+v", session.Messages)
	}
}

type reasoningProvider struct{ requests chan agent.Request }

func (p *reasoningProvider) Stream(_ context.Context, req agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.requests <- req
	o := make(chan agent.StreamEvent, 4)
	o <- agent.StreamEvent{ReasoningDelta: "explicit thought"}
	o <- agent.StreamEvent{TextDelta: "answer"}
	o <- agent.StreamEvent{Finish: true}
	close(o)
	e := make(chan error)
	close(e)
	return o, e
}

func TestReasoningBlocksPersistInChronologicalOrderBeforeText(t *testing.T) {
	store := NewStore(t.TempDir())
	meta, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rt := &Runtime{Agent: agent.Runtime{Provider: interleavedReasoningProvider{}}, Store: store, Session: meta}
	events, results := rt.Run(context.Background(), "question")
	for range events {
	}
	if result := <-results; result.Err != nil {
		t.Fatal(result.Err)
	}
	session, err := store.Load(meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, record := range session.Records {
		got = append(got, record.Type+":"+record.Content)
	}
	want := []string{
		"user_message:question",
		"reasoning_block:first thought",
		"assistant_delta:answer one",
		"reasoning_block:second thought",
		"assistant_delta:answer two",
		"turn_completed:",
	}
	if len(got) != len(want) {
		t.Fatalf("records=%v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("record %d = %q, want %q (all=%v)", i, got[i], want[i], got)
		}
	}
	if len(session.Messages) != 2 || session.Messages[0].Content != "question" || session.Messages[1].Content != "answer oneanswer two" {
		t.Fatalf("reasoning leaked into model context: %+v", session.Messages)
	}
}

func TestReasoningPersistedWhenStreamFails(t *testing.T) {
	store := NewStore(t.TempDir())
	meta, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rt := &Runtime{Agent: agent.Runtime{Provider: failingReasoningProvider{}}, Store: store, Session: meta}
	events, results := rt.Run(context.Background(), "question")
	for range events {
	}
	if result := <-results; result.Err == nil {
		t.Fatal("expected provider failure")
	}
	session, err := store.Load(meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	var content string
	for _, record := range session.Records {
		if record.Type == "reasoning_block" {
			if content != "" {
				t.Fatalf("duplicate reasoning block records: %+v", session.Records)
			}
			content = record.Content
		}
	}
	if content != "kept thought" {
		t.Fatalf("accumulated reasoning lost on failure: %+v", session.Records)
	}
}

func TestReasoningPersistedWhenStreamIsCancelled(t *testing.T) {
	store := NewStore(t.TempDir())
	meta, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rt := &Runtime{Agent: agent.Runtime{Provider: cancelReasoningProvider{}}, Store: store, Session: meta}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, results := rt.Run(ctx, "question")
	for event := range events {
		if event.Type == agent.EventReasoningDelta {
			cancel()
		}
	}
	<-results
	session, err := store.Load(meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	var content string
	for _, record := range session.Records {
		if record.Type == "reasoning_block" {
			if content != "" {
				t.Fatalf("duplicate reasoning block records: %+v", session.Records)
			}
			content = record.Content
		}
	}
	if content != "cancelled thought" {
		t.Fatalf("accumulated reasoning lost on cancellation: %+v", session.Records)
	}
}

type interleavedReasoningProvider struct{}

func (interleavedReasoningProvider) Stream(context.Context, agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out := make(chan agent.StreamEvent, 8)
	out <- agent.StreamEvent{ReasoningDelta: "first thought"}
	out <- agent.StreamEvent{TextDelta: "answer one"}
	out <- agent.StreamEvent{ReasoningDelta: "second thought"}
	out <- agent.StreamEvent{TextDelta: "answer two"}
	out <- agent.StreamEvent{Finish: true}
	close(out)
	errs := make(chan error)
	close(errs)
	return out, errs
}

// failingReasoningProvider emits one reasoning delta and only then reports an
// error, so the runtime must finalize the block before failing the turn.
type failingReasoningProvider struct{}

func (failingReasoningProvider) Stream(context.Context, agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out := make(chan agent.StreamEvent)
	errs := make(chan error)
	go func() {
		out <- agent.StreamEvent{ReasoningDelta: "kept thought"}
		errs <- errors.New("stream failed")
		close(out)
		close(errs)
	}()
	return out, errs
}

type cancelReasoningProvider struct{}

func (cancelReasoningProvider) Stream(ctx context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out := make(chan agent.StreamEvent)
	errs := make(chan error)
	go func() {
		select {
		case out <- agent.StreamEvent{ReasoningDelta: "cancelled thought"}:
		case <-ctx.Done():
		}
		<-ctx.Done()
		close(out)
		close(errs)
	}()
	return out, errs
}
