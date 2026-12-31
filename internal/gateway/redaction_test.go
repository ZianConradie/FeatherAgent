package gateway

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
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
