package compaction

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
)

type compactionProvider struct {
	text    string
	err     error
	block   bool
	request agent.Request
}

func (p *compactionProvider) Stream(ctx context.Context, request agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.request = request
	out := make(chan agent.StreamEvent, 2)
	errs := make(chan error, 1)
	if p.block {
		go func() {
			<-ctx.Done()
			close(out)
			errs <- ctx.Err()
			close(errs)
		}()
		return out, errs
	}
	if p.err != nil {
		close(out)
		errs <- p.err
		close(errs)
		return out, errs
	}
	out <- agent.StreamEvent{TextDelta: p.text}
	out <- agent.StreamEvent{Finish: true}
	close(out)
	close(errs)
	return out, errs
}

func message(role, content string) agent.Message {
	return agent.Message{Role: role, Content: content}
}

func TestCompactionKeepsSystemPrefixRecentTurnsAndPairings(t *testing.T) {
	call := agent.ToolCall{ID: "c1", Name: "read_file", Arguments: json.RawMessage(`{"path":"main.go"}`)}
	messages := []agent.Message{
		message("system", "system prompt"),
		message("user", "old requirement"),
		message("assistant", "reading"),
		{Role: "assistant", ToolCalls: []agent.ToolCall{call}},
		{Role: "tool", ToolCallID: "c1", Content: "file contents"},
		message("user", "newer requirement"),
		message("assistant", "newer answer"),
		message("user", "latest"),
		message("assistant", "latest answer"),
	}
	provider := &compactionProvider{text: "summary of decisions"}
	compactor := &Compactor{Provider: provider, Model: "compact", Effort: "low", MaxOutputTokens: 50}
	result, err := compactor.Compact(context.Background(), agent.CompactionRequest{SystemPrompt: "system prompt", Messages: messages, KeepRecent: 3, MaxOutputTokens: 100})
	if err != nil {
		t.Fatal(err)
	}
	if result.Removed != 4 || result.Summary != "summary of decisions" {
		t.Fatalf("result = %+v", result)
	}
	if len(result.Context) != 6 || result.Context[0].Content != "system prompt" || !strings.Contains(result.Context[1].Content, "summary of decisions") {
		t.Fatalf("compacted context = %+v", result.Context)
	}
	if result.Context[2].Content != "newer requirement" || result.Context[5].Content != "latest answer" {
		t.Fatalf("recent context was not retained: %+v", result.Context)
	}
	if len(messages) != 9 || messages[1].Content != "old requirement" {
		t.Fatal("compaction mutated the original messages")
	}
	if provider.request.MaxOutputTokens != 50 || !strings.Contains(provider.request.Messages[1].Content, "old requirement") {
		t.Fatalf("compaction request = %+v", provider.request)
	}
}

func TestCompactionNoOpAndFailurePreserveContext(t *testing.T) {
	messages := []agent.Message{message("user", "one"), message("assistant", "two"), message("user", "three")}
	provider := &compactionProvider{text: "unused"}
	compactor := &Compactor{Provider: provider}
	result, err := compactor.Compact(context.Background(), agent.CompactionRequest{Messages: messages, KeepRecent: 8})
	if err != nil || result.Removed != 0 || len(result.Context) != 3 {
		t.Fatalf("no-op result=%+v err=%v", result, err)
	}
	if provider.request.Model != "" || provider.request.Messages != nil {
		t.Fatal("provider was called for an unnecessary compaction")
	}

	failing := &Compactor{Provider: &compactionProvider{err: errors.New("provider down")}}
	if _, err := failing.Compact(context.Background(), agent.CompactionRequest{Messages: messages, KeepRecent: 1}); err == nil {
		t.Fatal("provider failure was not returned")
	}
	if len(messages) != 3 || messages[0].Content != "one" {
		t.Fatal("failed compaction mutated messages")
	}

	empty := &Compactor{Provider: &compactionProvider{text: "  "}}
	if _, err := empty.Compact(context.Background(), agent.CompactionRequest{Messages: messages, KeepRecent: 1}); err == nil {
		t.Fatal("empty summary was accepted")
	}
}

func TestCompactionCancellationIsReportedWithoutMutation(t *testing.T) {
	messages := []agent.Message{message("user", "old"), message("assistant", "old"), message("user", "new")}
	compactor := &Compactor{Provider: &compactionProvider{block: true}}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := compactor.Compact(ctx, agent.CompactionRequest{Messages: messages, KeepRecent: 1}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancel error = %v", err)
	}
	if len(messages) != 3 || messages[0].Content != "old" {
		t.Fatal("cancelled compaction mutated messages")
	}
}

func TestEnsurePairingsNeverSplitsCallFromResult(t *testing.T) {
	messages := []agent.Message{
		message("user", "do it"),
		{Role: "assistant", ToolCalls: []agent.ToolCall{{ID: "c1", Name: "write_file"}}},
		{Role: "tool", ToolCallID: "c1", Content: "written"},
		message("assistant", "done"),
	}
	if cut := ensurePairings(messages, 2); cut != 1 {
		t.Fatalf("cut = %d, want 1", cut)
	}
}
