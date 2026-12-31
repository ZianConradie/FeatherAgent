package openai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
)

func TestStreamSendsConfiguredReasoningEffort(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if body["reasoning_effort"] != "high" {
			t.Errorf("reasoning_effort = %#v", body["reasoning_effort"])
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
	}))
	defer server.Close()
	client := &Client{Endpoint: server.URL, HTTP: server.Client()}
	events, errs := client.Stream(context.Background(), agent.Request{Model: "mock", Effort: "high"})
	for range events {
	}
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestStreamAssemblesTextAndFragmentedToolCalls(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test" {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "text/event-stream")
		chunks := []string{
			`{"choices":[{"index":0,"delta":{"content":"hello "},"finish_reason":null}]}`,
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_","type":"function","function":{"name":"say","arguments":"{\"x\":"}}]},"finish_reason":null}]}`,
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"1","function":{"name":"_hi","arguments":"1}"}}]},"finish_reason":null}]}`,
			`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			`{"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":4}}`,
		}
		for _, chunk := range chunks {
			_, _ = fmt.Fprintf(w, "data: %s\r\n\r\n", chunk)
		}
		_, _ = fmt.Fprint(w, "data: [DONE]\r\n\r\n")
	}))
	defer server.Close()
	client := &Client{Endpoint: server.URL, APIKey: "test", HTTP: server.Client()}
	events, errs := client.Stream(context.Background(), agent.Request{Model: "mock"})
	var got []agent.StreamEvent
	for event := range events {
		got = append(got, event)
	}
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != 6 ||
		got[0].TextDelta != "hello " ||
		got[1].Activity != "GENERATING TOOL CALL" ||
		got[1].ToolName != "say" ||
		got[1].ByteCount != 5 ||
		got[1].ToolCall != nil ||
		got[2].Activity != "GENERATING TOOL CALL" ||
		got[2].ToolName != "say_hi" ||
		got[2].ByteCount != 7 ||
		got[2].ToolCall != nil ||
		got[3].ToolCall == nil ||
		got[3].ToolCall.ID != "call_1" ||
		got[3].ToolCall.Name != "say_hi" ||
		string(got[3].ToolCall.Arguments) != `{"x":1}` ||
		got[4].Usage == nil ||
		got[4].Usage.InputTokens != 3 ||
		!got[5].Finish {
		t.Fatalf("events = %+v", got)
	}
}

func TestStreamSerializesToolHistoryAsOpenAIShape(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var got struct {
			Messages []map[string]any `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
			return
		}
		assistant := got.Messages[1]
		calls := assistant["tool_calls"].([]any)
		call := calls[0].(map[string]any)
		if call["type"] != "function" || call["id"] != "id-1" {
			t.Errorf("tool call = %#v", call)
		}
		function := call["function"].(map[string]any)
		if function["arguments"] != `{"q":1}` {
			t.Errorf("arguments = %#v", function["arguments"])
		}
		toolMessage := got.Messages[2]
		if toolMessage["role"] != "tool" || toolMessage["tool_call_id"] != "id-1" {
			t.Errorf("tool message = %#v", toolMessage)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
	}))
	defer server.Close()
	client := &Client{Endpoint: server.URL, HTTP: server.Client()}
	messages := []agent.Message{
		{Role: "user", Content: "question"},
		{Role: "assistant", ToolCalls: []agent.ToolCall{{ID: "id-1", Name: "search", Arguments: json.RawMessage(`{"q":1}`)}}},
		{Role: "tool", ToolCallID: "id-1", Content: "result"},
	}
	events, errs := client.Stream(context.Background(), agent.Request{Messages: messages})
	for range events {
	}
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestInterruptedToolArgumentsAreNeverEmitted(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"partial","type":"function","function":{"name":"work","arguments":"{\"x\":"}}]},"finish_reason":null}]}`+"\n\n")
	}))
	defer server.Close()
	client := &Client{Endpoint: server.URL, HTTP: server.Client()}
	events, errs := client.Stream(context.Background(), agent.Request{})
	for event := range events {
		if event.ToolCall != nil {
			t.Fatalf("partial tool call emitted: %+v", event.ToolCall)
		}
	}
	var got error
	for err := range errs {
		if err != nil {
			got = err
		}
	}
	if got == nil {
		t.Fatal("expected incomplete stream error")
	}
}

func TestStreamParsesUsageDetailsAndMaxOutput(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if body["max_tokens"] != float64(321) {
			t.Errorf("max_tokens = %#v", body["max_tokens"])
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":null}]}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":50,\"prompt_tokens_details\":{\"cached_tokens\":40},\"completion_tokens_details\":{\"reasoning_tokens\":10}}}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()
	client := &Client{Endpoint: server.URL, HTTP: server.Client()}
	events, errs := client.Stream(context.Background(), agent.Request{Model: "mock", MaxOutputTokens: 321})
	var usage *agent.Usage
	for event := range events {
		if event.Usage != nil {
			usage = event.Usage
		}
	}
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if usage == nil || usage.InputTokens != 100 || usage.OutputTokens != 50 || usage.CachedTokens != 40 || usage.ReasoningTokens != 10 || !usage.CachedKnown || !usage.ReasoningKnown || !usage.Reported {
		t.Fatalf("usage = %+v", usage)
	}
}

func TestStreamRateLimitReturnsRetryGuidance(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "3")
		http.Error(w, "slow down", http.StatusTooManyRequests)
	}))
	defer server.Close()
	client := &Client{Endpoint: server.URL, HTTP: server.Client()}
	events, errs := client.Stream(context.Background(), agent.Request{Model: "mock"})
	for range events {
	}
	var got error
	for err := range errs {
		got = err
	}
	var retryable *agent.RetryableError
	if !errors.As(got, &retryable) || retryable.RetryAfter != 3*time.Second {
		t.Fatalf("retry error = %#v", got)
	}
}

func TestStreamInvalidCredentialsAreActionable(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "invalid key", http.StatusUnauthorized)
	}))
	defer server.Close()
	client := &Client{Endpoint: server.URL, HTTP: server.Client()}
	events, errs := client.Stream(context.Background(), agent.Request{Model: "mock"})
	for range events {
	}
	var got error
	for err := range errs {
		got = err
	}
	if got == nil || !strings.Contains(got.Error(), "invalid provider credentials") || !strings.Contains(got.Error(), "API key") {
		t.Fatalf("credential error = %v", got)
	}
}

func TestStreamRejectsLengthFinish(t *testing.T) {
	checkStreamError(t, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"length\"}]}\n\n")
}

func TestStreamRejectsOversizedLine(t *testing.T) {
	checkStreamError(t, "data: "+strings.Repeat("x", maxLine)+"\n\n")
}

func TestStreamRejectsOversizedResponse(t *testing.T) {
	checkStreamError(t, "data: "+strings.Repeat("x", maxResponse+64)+"\n\n")
}

func checkStreamError(t *testing.T, body string) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, body)
	}))
	defer server.Close()
	client := &Client{Endpoint: server.URL, HTTP: server.Client()}
	events, errs := client.Stream(context.Background(), agent.Request{Model: "mock"})
	for range events {
	}
	found := false
	for err := range errs {
		found = found || err != nil
	}
	if !found {
		t.Fatal("expected provider stream error")
	}
}

func TestStreamPropagatesHTTPError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "invalid key", http.StatusUnauthorized)
	}))
	defer server.Close()
	client := &Client{Endpoint: server.URL, HTTP: server.Client()}
	events, errs := client.Stream(context.Background(), agent.Request{Model: "mock"})
	for range events {
	}
	var got error
	for err := range errs {
		got = err
	}
	if got == nil || !strings.Contains(got.Error(), "HTTP 401") || !strings.Contains(got.Error(), "invalid key") {
		t.Fatalf("provider error = %v", got)
	}
}

func TestStreamRejectsMalformedToolArguments(t *testing.T) {
	checkStreamError(t, "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call-1\",\"type\":\"function\",\"function\":{\"name\":\"search\",\"arguments\":\"{\\\"q\\\":\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n")
}

func TestStreamCancellationClosesChannels(t *testing.T) {
	started := make(chan struct{})
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		close(started)
		<-req.Context().Done()
		return nil, req.Context().Err()
	})
	ctx, cancel := context.WithCancel(context.Background())
	client := &Client{Endpoint: "http://provider.test", HTTP: &http.Client{Transport: transport}}
	events, errs := client.Stream(ctx, agent.Request{Model: "mock"})
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("request did not start")
	}
	cancel()
	done := make(chan error, 1)
	go func() {
		for range events {
		}
		for err := range errs {
			if err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("canceled stream error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled stream did not close channels")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestStreamRejectsPrematureEOF(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"},\"finish_reason\":null}] }\n\n")
	}))
	defer server.Close()
	c := &Client{Endpoint: server.URL, HTTP: server.Client()}
	events, errs := c.Stream(context.Background(), agent.Request{Model: "mock"})
	for range events {
	}
	found := false
	for err := range errs {
		found = found || err != nil
	}
	if !found {
		t.Fatal("expected premature EOF error")
	}
}

func TestStreamExposesReasoningDeltaAndSummary(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"private exposed\",\"reasoning_summary\":\"summary text\"},\"finish_reason\":null}]}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	c := &Client{Endpoint: srv.URL, APIKey: "test", HTTP: srv.Client()}
	events, errs := c.Stream(context.Background(), agent.Request{Model: "mock"})
	var got []agent.StreamEvent
	for e := range events {
		got = append(got, e)
	}
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
	if len(got) < 2 || got[0].ReasoningDelta != "private exposed" || got[1].ReasoningSummary != "summary text" {
		t.Fatalf("reasoning events=%+v", got)
	}
}

func TestStreamRejectsInvalidPrompt(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"error":{"code":"invalid_prompt","message":"rejected"}}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	client := &Client{Endpoint: server.URL, HTTP: server.Client()}
	events, errs := client.Stream(context.Background(), agent.Request{})

	for event := range events {
		if event.Finish || event.ToolCall != nil {
			t.Fatal("rejected response treated as successful")
		}
	}

	var got error
	for err := range errs {
		got = err
	}

	if got == nil || !strings.Contains(got.Error(), "invalid_prompt") {
		t.Fatalf("expected invalid_prompt error, got %v", got)
	}

	var retryable *agent.RetryableError
	if errors.As(got, &retryable) {
		t.Fatal("policy rejection must not be retryable")
	}
}

func TestWireMessagesDeliverImagesOnlyToMultimodalProvider(t *testing.T) {
	message := agent.Message{Role: "user", Content: "inspect this", Images: []agent.ImageContent{{MIMEType: "image/jpeg", Data: []byte{1, 2, 3}}}}
	wire := wireMessages([]agent.Message{message})
	parts, ok := wire[0].Content.([]wireContentPart)
	if !ok || len(parts) != 2 || parts[1].ImageURL == nil || !strings.HasPrefix(parts[1].ImageURL.URL, "data:image/jpeg;base64,") {
		t.Fatalf("wire image content = %#v", wire[0].Content)
	}
	persisted, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(persisted), "AQID") {
		t.Fatalf("image bytes were persisted: %s", persisted)
	}
}

func wireImageParts(t *testing.T, content any) []wireContentPart {
	t.Helper()
	parts, ok := content.([]wireContentPart)
	if !ok {
		t.Fatalf("content type = %T (%#v), want []wireContentPart", content, content)
	}
	return parts
}

func assertWireImageURL(t *testing.T, got wireContentPart, mime string, data []byte) {
	t.Helper()
	if got.Type != "image_url" || got.ImageURL == nil {
		t.Fatalf("part = %#v, want image_url", got)
	}
	want := "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
	if got.ImageURL.URL != want || got.ImageURL.Detail != "high" {
		t.Fatalf("image_url = %#v, want URL %q detail high", got.ImageURL, want)
	}
}

func TestWireMessagesMultipleImagesPreserveOrderAndText(t *testing.T) {
	first := []byte("first-jpeg-bytes")
	second := []byte("second-png-bytes")
	message := agent.Message{Role: "user", Content: "compare these", Images: []agent.ImageContent{
		{MIMEType: "image/jpeg", Data: first},
		{MIMEType: "image/png", Data: second},
	}}
	wire := wireMessages([]agent.Message{message})
	parts := wireImageParts(t, wire[0].Content)
	if len(parts) != 3 || parts[0].Type != "text" || parts[0].Text != "compare these" {
		t.Fatalf("parts = %#v, want leading text followed by two images", parts)
	}
	assertWireImageURL(t, parts[1], "image/jpeg", first)
	assertWireImageURL(t, parts[2], "image/png", second)
}

func TestWireMessagesConsecutiveScreenshotRoundsStaySeparate(t *testing.T) {
	first := []byte("round-one")
	second := []byte("round-two")
	wire := wireMessages([]agent.Message{
		{Role: "user", Content: "first round", Images: []agent.ImageContent{{MIMEType: "image/jpeg", Data: first}}},
		{Role: "user", Content: "second round", Images: []agent.ImageContent{{MIMEType: "image/png", Data: second}}},
	})
	if len(wire) != 2 {
		t.Fatalf("wire messages = %d, want 2", len(wire))
	}
	firstParts := wireImageParts(t, wire[0].Content)
	if len(firstParts) != 2 || firstParts[0].Text != "first round" {
		t.Fatalf("first message parts = %#v", firstParts)
	}
	assertWireImageURL(t, firstParts[1], "image/jpeg", first)
	secondParts := wireImageParts(t, wire[1].Content)
	if len(secondParts) != 2 || secondParts[0].Text != "second round" {
		t.Fatalf("second message parts = %#v", secondParts)
	}
	assertWireImageURL(t, secondParts[1], "image/png", second)
}

func TestWireMessagesSkipInvalidImagesWhenValidImageExists(t *testing.T) {
	valid := []byte("valid-image")
	message := agent.Message{Role: "user", Content: "keep text", Images: []agent.ImageContent{
		{},
		{MIMEType: "image/gif", Data: []byte("gif")},
		{MIMEType: "image/png", Data: nil},
		{MIMEType: "image/jpeg", Data: valid},
	}}
	wire := wireMessages([]agent.Message{message})
	parts := wireImageParts(t, wire[0].Content)
	if len(parts) != 2 || parts[0].Type != "text" || parts[0].Text != "keep text" {
		t.Fatalf("parts = %#v, want text plus only valid image", parts)
	}
	assertWireImageURL(t, parts[1], "image/jpeg", valid)
}

func TestWireMessagesInvalidOnlyImagesFallBackToText(t *testing.T) {
	message := agent.Message{Role: "user", Content: "still visible", Images: []agent.ImageContent{
		{MIMEType: "image/gif", Data: []byte("gif")},
		{MIMEType: "image/jpeg", Data: nil},
	}}
	wire := wireMessages([]agent.Message{message})
	content, ok := wire[0].Content.(string)
	if !ok || content != "still visible" {
		t.Fatalf("wire content = %T %#v, want plain text fallback", wire[0].Content, wire[0].Content)
	}
	encoded, err := json.Marshal(wire[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), `"content":[]`) || strings.Contains(string(encoded), "image_url") {
		t.Fatalf("invalid-only images produced a structured content array: %s", encoded)
	}

	empty := agent.Message{Role: "user", Images: []agent.ImageContent{{MIMEType: "image/webp", Data: []byte("webp")}}}
	emptyWire := wireMessages([]agent.Message{empty})
	if content, ok := emptyWire[0].Content.(string); !ok || content != "" {
		t.Fatalf("empty text fallback content = %T %#v, want empty string", emptyWire[0].Content, emptyWire[0].Content)
	}
	emptyEncoded, err := json.Marshal(emptyWire[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(emptyEncoded), "[]") {
		t.Fatalf("empty invalid-only images produced array content: %s", emptyEncoded)
	}
}

func TestWireMessagesPreservesToolCallAndToolResultShapes(t *testing.T) {
	call := agent.ToolCall{ID: "call-1", Name: "computer_use", Arguments: json.RawMessage(`{"action":"screenshot"}`)}
	wire := wireMessages([]agent.Message{
		{Role: "assistant", Content: "taking a screenshot", ToolCalls: []agent.ToolCall{call}},
		{Role: "tool", ToolCallID: call.ID, Content: `{"ok":true}`},
	})
	if len(wire) != 2 {
		t.Fatalf("wire messages = %d, want 2", len(wire))
	}
	if wire[0].Role != "assistant" || wire[0].Content != "taking a screenshot" || len(wire[0].ToolCalls) != 1 {
		t.Fatalf("tool-call message = %#v", wire[0])
	}
	if wire[0].ToolCalls[0].ID != call.ID || wire[0].ToolCalls[0].Type != "function" || wire[0].ToolCalls[0].Function.Name != call.Name || wire[0].ToolCalls[0].Function.Arguments != string(call.Arguments) {
		t.Fatalf("tool call = %#v", wire[0].ToolCalls[0])
	}
	if wire[1].Role != "tool" || wire[1].ToolCallID != call.ID || wire[1].Content != `{"ok":true}` || len(wire[1].ToolCalls) != 0 {
		t.Fatalf("tool-result message = %#v", wire[1])
	}
	withoutText := wireMessages([]agent.Message{{Role: "assistant", ToolCalls: []agent.ToolCall{call}}})
	if withoutText[0].Content != "" || len(withoutText[0].ToolCalls) != 1 {
		t.Fatalf("tool-call-only message = %#v", withoutText[0])
	}
}
