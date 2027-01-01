package gateway

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/sessions"
)

// This test deliberately overlaps client-side redaction with serialization of
// the same runtime event. Under -race, shallow-copied nested ToolCalls exposed
// a race in redactEvent modifying the shared Arguments slice.
func TestRedactEventCopiesNestedToolCallArguments(t *testing.T) {
	secret := "configured-secret-value"
	raw := json.RawMessage(`{"token":"` + secret + `","nested":{"value":"` + secret + `"}}`)
	calls := []agent.ToolCall{{ID: "call", Name: "tool", Arguments: raw}}
	event := agent.Event{Type: agent.EventContextSnapshot, Messages: []agent.Message{{Role: "assistant", ToolCalls: calls}}}
	rd := newRedactor(secret)
	// Exercise deterministic concurrent readers/writers repeatedly; input must
	// remain byte-identical while all returned public views are redacted.
	const n = 64
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			public := redactEvent(event, rd)
			if strings.Contains(string(public.Messages[0].ToolCalls[0].Arguments), secret) {
				t.Errorf("secret leaked")
			}
			_ = json.Valid(public.Messages[0].ToolCalls[0].Arguments)
		}()
	}
	close(start)
	wg.Wait()
	if string(event.Messages[0].ToolCalls[0].Arguments) != string(raw) {
		t.Fatalf("runtime event mutated: %s", event.Messages[0].ToolCalls[0].Arguments)
	}
	if string(event.Messages[0].ToolCalls[0].Arguments) != `{"token":"configured-secret-value","nested":{"value":"configured-secret-value"}}` {
		t.Fatal("test input unexpectedly changed")
	}
	public := redactEvent(event, rd)
	public.Messages[0].ToolCalls[0].Arguments[0] = ' '
	if string(event.Messages[0].ToolCalls[0].Arguments) != string(raw) {
		t.Fatal("public copy shares nested argument storage with runtime input")
	}
}

func TestRedactInteractionArguments(t *testing.T) {
	const secret = "configured-secret-value"
	rd := newRedactor(secret)
	safe := `{"path":"notes/fixture.txt","content":"synthetic"}`
	if got := redactInteraction(Interaction{Arguments: safe}, rd).Arguments; got != safe {
		t.Fatalf("safe arguments changed: got %q want %q", got, safe)
	}
	changed := []struct {
		name string
		in   string
		leak []string
	}{
		{"configured-secret", `{"command":"echo ` + secret + `"}`, []string{secret}},
		{"credential-pattern", `{"command":"curl -H 'Authorization: Bearer pattern-token-123' --data api_key=literal-key"}`, []string{"pattern-token-123", "literal-key"}},
		{"sensitive-json-keys", `{"api_key":"json-key-value","token":"json-token-value","nested":{"password":"json-password-value"}}`, []string{"json-key-value", "json-token-value", "json-password-value"}},
		{"plain-text", `export API_KEY=` + secret + ` token=plain-token-value`, []string{secret, "plain-token-value"}},
	}
	for _, tc := range changed {
		got := redactInteraction(Interaction{Arguments: tc.in}, rd).Arguments
		if got == tc.in {
			t.Fatalf("%s: arguments were not redacted: %q", tc.name, got)
		}
		if !strings.Contains(got, "[REDACTED]") {
			t.Fatalf("%s: redaction marker missing: %q", tc.name, got)
		}
		for _, leak := range tc.leak {
			if strings.Contains(got, leak) {
				t.Fatalf("%s: credential %q leaked in %q", tc.name, leak, got)
			}
		}
		if tc.name != "plain-text" && !json.Valid([]byte(got)) {
			t.Fatalf("%s: JSON arguments became invalid: %q", tc.name, got)
		}
	}
}

func TestRedactEventCopiesToolCallSliceWithoutMutatingRuntimeEvent(t *testing.T) {
	const secret = "configured-secret-value"
	raw := json.RawMessage(`{"path":"notes/approved.txt","token":"` + secret + `","max_tokens":4096}`)
	calls := []agent.ToolCall{{ID: "call", Name: "write_file", Arguments: raw}}
	event := agent.Event{Type: agent.EventToolCalls, Calls: calls}
	public := redactEvent(event, newRedactor(secret))
	if strings.Contains(string(public.Calls[0].Arguments), secret) {
		t.Fatalf("public calls leaked secret: %s", public.Calls[0].Arguments)
	}
	if string(event.Calls[0].Arguments) != string(raw) || string(calls[0].Arguments) != string(raw) {
		t.Fatal("redaction mutated runtime tool-call slice")
	}
	if !strings.Contains(string(public.Calls[0].Arguments), "notes/approved.txt") || !strings.Contains(string(public.Calls[0].Arguments), `"max_tokens":4096`) {
		t.Fatalf("essential approval fields were concealed: %s", public.Calls[0].Arguments)
	}
	public.Calls[0].Arguments[0] = ' '
	if string(event.Calls[0].Arguments) != string(raw) {
		t.Fatal("public tool-call arguments share storage with runtime event")
	}
}

func TestRedactSessionRecordRedactsPersistedApprovalEvidence(t *testing.T) {
	const secret = "PersistedCredential-8k2mQ"
	const patternSecret = "pattern-token-123"
	call := agent.ToolCall{ID: "call", Name: "write_file", Arguments: json.RawMessage(`{"path":"secrets.txt","content":"Authorization: Bearer ` + patternSecret + ` api_key=` + secret + `","max_tokens":4096}`)}
	rec := sessions.Record{
		Type: "tool_result", Content: "started using " + secret, ToolName: "write_file",
		Call: &call, Calls: []agent.ToolCall{call}, ToolCallID: "call",
		Output: "created secrets.txt " + secret, ModelOutput: "token=" + secret, Error: "password=" + secret,
		Data: json.RawMessage(`{"api_key":"json-key-value","max_tokens":4096}`), WorkerTask: "write using " + secret,
		Context: []agent.Message{{Role: "assistant", Content: "echo " + secret, ToolCalls: []agent.ToolCall{call}}},
	}
	sanitized := redactSessionRecord(rec, newRedactor(secret))
	encoded, err := json.Marshal(sanitized)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{secret, patternSecret, "json-key-value"} {
		if strings.Contains(string(encoded), leak) {
			t.Fatalf("persisted record leaked %q: %s", leak, encoded)
		}
	}
	for _, essential := range []string{"secrets.txt", `"max_tokens":4096`, "[REDACTED]"} {
		if !strings.Contains(string(encoded), essential) {
			t.Fatalf("persisted record lost essential field %q: %s", essential, encoded)
		}
	}
	if !strings.Contains(string(rec.Output), secret) || !strings.Contains(string(rec.Call.Arguments), secret) {
		t.Fatal("record redaction mutated the live record input")
	}
	// Safe JSON arguments keep their original key order and formatting.
	safeRaw := `{"path":"notes/approved.txt","max_tokens":4096}`
	safe := redactSessionRecord(sessions.Record{Calls: []agent.ToolCall{{Name: "write_file", Arguments: json.RawMessage(safeRaw)}}}, newRedactor(secret))
	if string(safe.Calls[0].Arguments) != safeRaw {
		t.Fatalf("safe persisted arguments changed: got %s want %s", safe.Calls[0].Arguments, safeRaw)
	}
}

type redactionPersistenceProvider struct {
	mu    sync.Mutex
	round int
	call  agent.ToolCall
}

func (p *redactionPersistenceProvider) Stream(_ context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.mu.Lock()
	p.round++
	round := p.round
	p.mu.Unlock()
	out := make(chan agent.StreamEvent, 2)
	errs := make(chan error)
	if round == 1 {
		call := p.call
		out <- agent.StreamEvent{ToolCall: &call}
		out <- agent.StreamEvent{Finish: true}
	} else {
		out <- agent.StreamEvent{TextDelta: "turn finished"}
		out <- agent.StreamEvent{Finish: true}
	}
	close(out)
	close(errs)
	return out, errs
}

func TestGatewayTurnPersistsRedactedArgumentsAndLogs(t *testing.T) {
	const secret = "PersistedGatewayCredential-5r7x"

	t.Setenv("PERSIST_REDACT_TEST_KEY", secret)
	g, dir := testGateway(t)
	if err := os.MkdirAll(filepath.Join(dir, ".featheragent"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".featheragent", "config.yaml"), []byte("providers:\n  test:\n    base_url: https://example.invalid/v1\n    api_key_env: PERSIST_REDACT_TEST_KEY\n"), 0600); err != nil {
		t.Fatal(err)
	}
	session, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	registry, err := agent.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	session.Agent.Provider = &redactionPersistenceProvider{call: agent.ToolCall{ID: "call-redact", Name: "write_file", Arguments: json.RawMessage(`{"path":"notes/approved.txt","content":"api_key=` + secret + `","max_tokens":4096}`)}}
	session.Agent.Registry = registry
	session.Agent.Model = "test"
	handle, err := g.Start(context.Background(), session.Session.ID, "write the file", nil)
	if err != nil {
		t.Fatal(err)
	}
	for range handle.Events {
	}
	select {
	case <-handle.Result:
	case <-time.After(3 * time.Second):
		t.Fatal("redaction persistence turn timed out")
	}

	loaded, err := g.store.Load(session.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	recordsJSON, err := json.Marshal(loaded.Records)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(recordsJSON), secret) {
		t.Fatalf("persisted session records leaked secret: %s", recordsJSON)
	}
	if !strings.Contains(string(recordsJSON), "notes/approved.txt") || !strings.Contains(string(recordsJSON), `max_tokens`) {
		t.Fatalf("persisted session records lost essential approval fields: %s", recordsJSON)
	}
	if !strings.Contains(string(recordsJSON), "[REDACTED]") {
		t.Fatalf("persisted session records missing redaction marker: %s", recordsJSON)
	}
	root := filepath.Dir(g.store.Root)
	checked := 0
	if err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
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
		if strings.Contains(string(data), secret) {
			t.Fatalf("persisted file %s leaked secret", path)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("redaction persistence check inspected no files")
	}
}
