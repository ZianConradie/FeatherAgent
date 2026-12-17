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

func TestProgressiveCompactionPreservesProtectedContextAndBoundsRemoval(t *testing.T) {
	call := agent.ToolCall{ID: "old-call", Name: "read_file", Arguments: json.RawMessage(`{"path":"secret.txt"}`)}
	messages := []agent.Message{
		message("system", "system prompt"),
		message("user", "ACTIVE_OBJECTIVE: refactor the sample package without changing its API."),
		message("assistant", "I will inspect the files first."),
		message("user", "CONSTRAINT: must not break existing callers."),
		message("assistant", "Understood."),
		{Role: "assistant", ToolCalls: []agent.ToolCall{call}},
		{Role: "tool", ToolCallID: "old-call", Content: "tool error: EACCES permission denied reading secret.txt"},
		message("user", "DECISION: we agreed to keep the public API stable and use an internal adapter."),
		message("assistant", "Recorded the decision."),
		message("user", strings.Repeat("older filler context ", 30)),
		message("assistant", "OLDER_UNPROTECTED_FILLER "+strings.Repeat("older assistant filler ", 30)),
		message("user", strings.Repeat("more filler context ", 30)),
		message("assistant", strings.Repeat("more assistant filler ", 30)),
		message("user", "recent user question"),
		message("assistant", "recent assistant answer"),
		message("user", "latest request"),
	}
	provider := &compactionProvider{text: "generic summary"}
	compactor := &Compactor{Provider: provider, KeepRecent: 3}
	request := agent.CompactionRequest{
		SystemPrompt:  "system prompt",
		Messages:      messages,
		KeepRecent:    3,
		ContextWindow: 300,
		CurrentTokens: 2000,
		TargetTokens:  20,
		MaxRemoved:    10,
		Preserve:      agent.DefaultPreservationRules(),
	}
	result, err := compactor.Compact(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if result.Removed <= 0 || result.Removed > request.MaxRemoved {
		t.Fatalf("removed = %d, max = %d", result.Removed, request.MaxRemoved)
	}
	if result.Context[0].Content != "system prompt" {
		t.Fatalf("system prefix lost: %+v", result.Context[0])
	}
	if !strings.Contains(result.Context[1].Content, "Conversation summary (compacted):\ngeneric summary") {
		t.Fatalf("summary missing: %+v", result.Context[1])
	}
	joined := ""
	for _, msg := range result.Context {
		joined += msg.Role + ":" + msg.Content + "\n"
	}
	for _, want := range []string{
		"ACTIVE_OBJECTIVE", "CONSTRAINT: must not break existing callers",
		"tool error: EACCES", "DECISION: we agreed", "recent user question", "latest request",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("protected context %q missing:\n%s", want, joined)
		}
	}
	// The pinned error tool result must keep its originating assistant call.
	hasCall, hasResult := false, false
	for _, msg := range result.Context {
		for _, c := range msg.ToolCalls {
			if c.ID == "old-call" {
				hasCall = true
			}
		}
		if msg.Role == "tool" && msg.ToolCallID == "old-call" {
			hasResult = true
		}
	}
	if !hasCall || !hasResult {
		t.Fatalf("protected tool pairing split: call=%v result=%v", hasCall, hasResult)
	}
	// Old unprotected filler is summarized rather than kept verbatim.
	if strings.Contains(joined, "OLDER_UNPROTECTED_FILLER") {
		t.Fatal("unprotected older filler was retained verbatim instead of progressively removed")
	}
	if len(messages) != 16 || messages[1].Content != "ACTIVE_OBJECTIVE: refactor the sample package without changing its API." {
		t.Fatal("compaction mutated the original messages")
	}
}

func TestProgressiveCompactionFoldsPreviousSummaryAcrossPasses(t *testing.T) {
	var messages []agent.Message
	messages = append(messages,
		message("system", "system prompt"),
		message("user", "ACTIVE_OBJECTIVE: ship the fix"),
	)
	for i := 0; i < 16; i++ {
		messages = append(messages, message("user", strings.Repeat("turn content ", 25)))
		messages = append(messages, message("assistant", strings.Repeat("reply content ", 25)))
	}
	provider := &compactionProvider{text: "first summary"}
	compactor := &Compactor{Provider: provider}
	first, err := compactor.Compact(context.Background(), agent.CompactionRequest{
		SystemPrompt: "system prompt", Messages: messages, KeepRecent: 3,
		ContextWindow: 400, CurrentTokens: 500, TargetTokens: 80,
		Preserve: agent.DefaultPreservationRules(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if first.Removed <= 0 {
		t.Fatal("first pass did not compact")
	}
	// Add more conversation after the first compaction and compact again.
	next := append([]agent.Message(nil), first.Context...)
	for i := 0; i < 10; i++ {
		next = append(next, message("user", strings.Repeat("new turn ", 25)), message("assistant", strings.Repeat("new reply ", 25)))
	}
	provider.text = "second summary"
	second, err := compactor.Compact(context.Background(), agent.CompactionRequest{
		SystemPrompt: "system prompt", Messages: next, KeepRecent: 3,
		ContextWindow: 400, CurrentTokens: 500, TargetTokens: 80,
		Preserve: agent.DefaultPreservationRules(),
	})
	if err != nil {
		t.Fatal(err)
	}
	summaries := 0
	for _, msg := range second.Context {
		if strings.HasPrefix(msg.Content, summaryPrefix) {
			summaries++
			if !strings.Contains(msg.Content, "second summary") {
				t.Fatalf("stale summary retained: %q", msg.Content)
			}
		}
	}
	if summaries != 1 {
		t.Fatalf("compacted summaries stacked: count=%d context=%+v", summaries, second.Context)
	}
	if strings.Contains(provider.request.Messages[1].Content, "first summary") == false {
		t.Fatal("second pass did not include the prior summary in the compacted transcript")
	}
}

func TestProgressiveCompactionLeavesContextUnchangedWhenAllRemovableMessagesAreProtected(t *testing.T) {
	messages := []agent.Message{
		message("system", "system prompt"),
		message("user", "ACTIVE_OBJECTIVE: must preserve public API constraints"),
		message("user", "CONSTRAINT: must not remove this"),
		message("assistant", "DECISION: we agreed to keep the API stable"),
		message("user", "recent question"),
		message("assistant", "recent answer"),
	}
	provider := &compactionProvider{text: "should not be called"}
	compactor := &Compactor{Provider: provider, KeepRecent: 2}
	result, err := compactor.Compact(context.Background(), agent.CompactionRequest{
		SystemPrompt: "system prompt", Messages: messages, KeepRecent: 2,
		ContextWindow: 200, CurrentTokens: 300, TargetTokens: 50,
		MaxRemoved: 1, Preserve: agent.DefaultPreservationRules(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Removed != 0 || len(result.Context) != len(messages) {
		t.Fatalf("protected-only prefix was compacted: %+v", result)
	}
	if provider.request.Model != "" || provider.request.Messages != nil {
		t.Fatal("provider called even though no removable context existed")
	}
}

func TestProgressiveCompactionMaxRemovedRefusesOverRemoval(t *testing.T) {
	messages := []agent.Message{message("system", "system prompt")}
	for i := 0; i < 12; i++ {
		messages = append(messages, message("user", strings.Repeat("turn ", 30)), message("assistant", strings.Repeat("reply ", 30)))
	}
	provider := &compactionProvider{text: "should not be called"}
	compactor := &Compactor{Provider: provider}
	result, err := compactor.Compact(context.Background(), agent.CompactionRequest{
		SystemPrompt: "system prompt", Messages: messages, KeepRecent: 2,
		ContextWindow: 200, CurrentTokens: 500, TargetTokens: 50,
		MaxRemoved: 1, Preserve: agent.DefaultPreservationRules(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Removed != 0 || len(result.Context) != len(messages) {
		t.Fatalf("MaxRemoved bound ignored: %+v", result)
	}
}
