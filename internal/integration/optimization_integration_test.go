package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/sessions"
)

type optimizationStep struct {
	call   *agent.ToolCall
	before func()
}

type optimizationProvider struct {
	mu        sync.Mutex
	steps     []optimizationStep
	next      int
	requests  []agent.Request
	onRequest func(request agent.Request, index int)
}

func (p *optimizationProvider) Stream(ctx context.Context, request agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.mu.Lock()
	index := len(p.requests)
	p.requests = append(p.requests, request)
	hook := p.onRequest
	p.mu.Unlock()
	if hook != nil {
		hook(request, index)
	}
	p.mu.Lock()
	var step optimizationStep
	hasStep := p.next < len(p.steps)
	if hasStep {
		step = p.steps[p.next]
		p.next++
	}
	p.mu.Unlock()
	if hasStep && step.before != nil {
		step.before()
	}
	out := make(chan agent.StreamEvent, 2)
	errs := make(chan error)
	if hasStep && step.call != nil {
		call := *step.call
		out <- agent.StreamEvent{ToolCall: &call}
	} else {
		out <- agent.StreamEvent{TextDelta: "optimization flow complete"}
	}
	out <- agent.StreamEvent{Finish: true}
	close(out)
	close(errs)
	return out, errs
}

func (p *optimizationProvider) recorded() []agent.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]agent.Request(nil), p.requests...)
}

func linesFixture(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "stable file line %03d\n", i)
	}
	return b.String()
}

func toolCall(id, name, args string) *agent.ToolCall {
	return &agent.ToolCall{ID: id, Name: name, Arguments: json.RawMessage(args)}
}

func runTurnCapture(t *testing.T, runtime *sessions.Runtime, input string) ([]agent.Event, agent.Result) {
	t.Helper()
	events, results := runtime.Run(context.Background(), input)
	var captured []agent.Event
	for event := range events {
		captured = append(captured, event)
	}
	result := <-results
	return captured, result
}

func findToolMessage(request agent.Request, callID string) (agent.Message, bool) {
	for _, message := range request.Messages {
		if message.Role == "tool" && message.ToolCallID == callID {
			return message, true
		}
	}
	return agent.Message{}, false
}

func extractHeaderField(content, key string) string {
	header := strings.SplitN(content, "\n", 2)[0]
	for _, part := range strings.Split(header, " | ") {
		if strings.HasPrefix(part, key+"=") {
			return strings.TrimPrefix(part, key+"=")
		}
	}
	return ""
}

func fixtureLoop(goos, prefix string, start, end int, suffix string) string {
	if goos == "windows" {
		return fmt.Sprintf(`%d..%d | ForEach-Object { "%s $_%s" }`, start, end, prefix, suffix)
	}
	return fmt.Sprintf(`i=%d; while [ "$i" -le %d ]; do echo "%s $i%s"; i=$((i+1)); done`, start, end, prefix, suffix)
}

func fixtureEcho(goos, text string) string {
	if goos == "windows" {
		return "Write-Output '" + strings.ReplaceAll(text, "'", "''") + "'"
	}
	return `echo "` + strings.ReplaceAll(text, `"`, `\"`) + `"`
}

func fixtureExit(code int) string {
	return fmt.Sprintf("exit %d", code)
}

func fixtureSleep(goos string, seconds int) string {
	if goos == "windows" {
		return fmt.Sprintf("Start-Sleep -Seconds %d", seconds)
	}
	return fmt.Sprintf("sleep %d", seconds)
}

func TestTerminalFixtureCommandsUsePlatformSyntax(t *testing.T) {
	unixLoop := fixtureLoop("linux", "MARKER", 1, 3, " tail")
	if !strings.Contains(unixLoop, `while [ "$i" -le 3 ]`) || !strings.Contains(unixLoop, `echo "MARKER $i tail"`) {
		t.Fatalf("unix fixture loop is not POSIX shell syntax: %s", unixLoop)
	}
	winLoop := fixtureLoop("windows", "MARKER", 1, 3, " tail")
	if !strings.Contains(winLoop, "1..3 | ForEach-Object") || !strings.Contains(winLoop, `"MARKER $_ tail"`) {
		t.Fatalf("windows fixture loop is not PowerShell syntax: %s", winLoop)
	}
	if got := fixtureExit(0); got != "exit 0" {
		t.Fatalf("empty fixture command = %q", got)
	}
	if got := fixtureSleep("windows", 30); got != "Start-Sleep -Seconds 30" {
		t.Fatalf("windows fixture sleep = %q", got)
	}
	if got := fixtureSleep("linux", 30); got != "sleep 30" {
		t.Fatalf("unix fixture sleep = %q", got)
	}
}

func TestProductionRuntimeIntelligentToolOutputFlow(t *testing.T) {
	workDir := t.TempDir()
	store, meta := newStore(t, workDir)
	fileName := "flow.txt"
	initial := linesFixture(100)
	if err := os.WriteFile(filepath.Join(workDir, fileName), []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}

	goos := goruntime.GOOS
	repeatCmd := fixtureLoop(goos, "REPEAT_CMD_MARKER", 1, 80, "")
	largeCmd := strings.Join([]string{
		fixtureLoop(goos, "noise filler line", 1, 300, " padding padding padding padding"),
		fixtureEcho(goos, "FAIL ASSERT_MARKER expected 1"),
		fixtureEcho(goos, "warning: WARN_MARKER"),
		fixtureEcho(goos, "error: ERROR_MARKER"),
		fixtureLoop(goos, "noise filler line", 301, 600, " padding padding padding padding"),
	}, "; ")
	failCmd := fixtureEcho(goos, "FAILED_DIAG_MARKER") + "; " + fixtureExit(7)
	emptyCmd := fixtureExit(0)

	changed := strings.Replace(initial, "stable file line 010\n", "stable file line 010 CHANGED_MARKER\n", 1)
	changed = strings.Replace(changed, "stable file line 050\n", "stable file line 050\ninserted line\n", 1)

	provider := &optimizationProvider{steps: []optimizationStep{
		{call: toolCall("read-1", "read_file", `{"path":"flow.txt"}`)},
		{call: toolCall("read-2", "read_file", `{"path":"flow.txt"}`), before: func() {
			if err := os.WriteFile(filepath.Join(workDir, fileName), []byte(changed), 0o644); err != nil {
				t.Errorf("mutate fixture: %v", err)
			}
		}},
		{call: toolCall("term-1", "terminal", fmt.Sprintf(`{"command":%q}`, repeatCmd))},
		{call: toolCall("term-2", "terminal", fmt.Sprintf(`{"command":%q}`, repeatCmd))},
		{call: toolCall("term-large", "terminal", fmt.Sprintf(`{"command":%q}`, largeCmd))},
		{call: toolCall("term-fail-1", "terminal", fmt.Sprintf(`{"command":%q}`, failCmd))},
		{call: toolCall("term-fail-2", "terminal", fmt.Sprintf(`{"command":%q}`, failCmd))},
		{call: toolCall("term-empty", "terminal", fmt.Sprintf(`{"command":%q}`, emptyCmd))},
	}}

	runtime := buildSessionRuntime(t, workDir, meta.ID, store)
	for _, name := range []string{"read_file", "edit_file", "write_file", "terminal", "process", "recall"} {
		if _, ok := runtime.Agent.Registry.Get(name); !ok {
			t.Fatalf("built-in tool capability %q was removed", name)
		}
	}
	if err := os.WriteFile(filepath.Join(workDir, ".env"), []byte("SECRET_VALUE=blocked\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if readTool, ok := runtime.Agent.Registry.Get("read_file"); ok {
		if _, err := readTool.Execute(context.Background(), json.RawMessage(`{"path":".env"}`)); err == nil || !strings.Contains(err.Error(), "protected file") {
			t.Fatalf("protected file permissions weakened: %v", err)
		}
	}
	runtime.Agent.Provider = provider
	events, result := runTurnCapture(t, runtime, "exercise intelligent tool output")
	if result.Err != nil {
		t.Fatalf("production turn failed: %v", result.Err)
	}
	requests := provider.recorded()
	if len(requests) != len(provider.steps)+1 {
		t.Fatalf("expected %d provider requests, got %d", len(provider.steps)+1, len(requests))
	}

	// Every provider request keeps the previous transmitted prefix byte-stable.
	for i := 1; i < len(requests); i++ {
		previous := requests[i-1].Messages
		current := requests[i].Messages
		if len(current) < len(previous) {
			t.Fatalf("request %d shrank previous message prefix", i)
		}
		prevJSON, _ := json.Marshal(previous)
		curJSON, _ := json.Marshal(current[:len(previous)])
		if string(prevJSON) != string(curJSON) {
			t.Fatalf("request %d rewrote previously transmitted messages", i)
		}
		registrySpecs := runtime.Agent.Registry.Specs()
		if len(requests[i].Tools) != len(registrySpecs) {
			t.Fatalf("request %d tool schema count diverged from executable registry", i)
		}
	}

	// First read is complete; changed read is a versioned diff whose base is
	// present in active context. The TUI artifact still carries full page content.
	var firstArtifact, secondArtifact map[string]any
	for _, event := range events {
		if event.Type != agent.EventToolArtifact || event.Call == nil {
			continue
		}
		switch event.Call.ID {
		case "read-1":
			firstArtifact = map[string]any{}
			_ = json.Unmarshal(event.Data, &firstArtifact)
		case "read-2":
			secondArtifact = map[string]any{}
			_ = json.Unmarshal(event.Data, &secondArtifact)
		}
	}
	if firstArtifact == nil || firstArtifact["mode"] != "full" || firstArtifact["content"] == nil {
		t.Fatalf("first read artifact unexpected: %#v", firstArtifact)
	}
	if secondArtifact == nil || secondArtifact["mode"] != "diff" || secondArtifact["base_version"] == nil || secondArtifact["affected_range"] == nil {
		t.Fatalf("second read artifact missing differential identity: %#v", secondArtifact)
	}
	artifactContent, _ := secondArtifact["content"].(string)
	if !strings.Contains(artifactContent, "CHANGED_MARKER") || !strings.Contains(artifactContent, "stable file line 100") {
		t.Fatalf("TUI read artifact did not preserve full changed page:\n%s", artifactContent)
	}
	diffMessage, ok := findToolMessage(requests[2], "read-2")
	if !ok {
		t.Fatal("diff tool message missing from provider request")
	}
	for _, want := range []string{"path: ", "base_version: ", "result_version: ", "affected_range: ", "mode: diff", "--- a/", "+++ b/", "CHANGED_MARKER"} {
		if !strings.Contains(diffMessage.Content, want) {
			t.Fatalf("model-facing diff missing %q:\n%s", want, diffMessage.Content)
		}
	}

	// Repeated terminal output is deduplicated against the still-active result.
	repeatFirst, _ := findToolMessage(requests[4], "term-1")
	if !strings.Contains(repeatFirst.Content, "REPEAT_CMD_MARKER 1") {
		t.Fatalf("first repeated command output missing content: %s", repeatFirst.Content)
	}
	repeatSecond, _ := findToolMessage(requests[5], "term-2")
	if !strings.Contains(repeatSecond.Content, "identical_to=T") || !strings.Contains(repeatSecond.Content, "ref=arc-") {
		t.Fatalf("second repeated command was not deduplicated: %s", repeatSecond.Content)
	}
	if strings.Contains(repeatSecond.Content, "REPEAT_CMD_MARKER") {
		t.Fatalf("deduplicated command repeated output body: %s", repeatSecond.Content)
	}

	// Large unstructured output preserves all diagnostic types and references the
	// complete archived original.
	largeMessage, _ := findToolMessage(requests[6], "term-large")
	for _, want := range []string{"model_reduced=true", "lines_omitted=", "ref=arc-", "FAIL ASSERT_MARKER expected 1", "warning: WARN_MARKER", "error: ERROR_MARKER"} {
		if !strings.Contains(largeMessage.Content, want) {
			t.Fatalf("adaptive terminal result missing %q:\n%s", want, largeMessage.Content)
		}
	}
	largeRef := extractHeaderField(largeMessage.Content, "ref")
	if largeRef == "" {
		t.Fatalf("adaptive result has no archive reference: %s", largeMessage.Content)
	}
	largeRecord, err := runtime.Archive.GetByID(largeRef)
	if err != nil || largeRecord == nil {
		t.Fatalf("archived original unavailable: %v", err)
	}
	for _, want := range []string{"noise filler line 1 ", "noise filler line 600 ", "FAIL ASSERT_MARKER", "ERROR_MARKER"} {
		if !strings.Contains(largeRecord.Content, want) {
			t.Fatalf("archived original missing %q", want)
		}
	}

	// Repeated failed commands are preserved independently, never deduplicated.
	for _, id := range []string{"term-fail-1", "term-fail-2"} {
		message, ok := findToolMessage(requests[8], id)
		if !ok {
			t.Fatalf("failed tool message %s missing from final request", id)
		}
		if strings.Contains(message.Content, "identical_to=") {
			t.Fatalf("repeated failure %s was deduplicated: %s", id, message.Content)
		}
		for _, want := range []string{"tool error:", "FAILED_DIAG_MARKER", "exit=7"} {
			if !strings.Contains(message.Content, want) {
				t.Fatalf("failed result %s missing %q: %s", id, want, message.Content)
			}
		}
	}

	// Empty successful terminal output is compact while the human event keeps the
	// original tool output and client JSON excludes model-only fields.
	emptyMessage, _ := findToolMessage(requests[8], "term-empty")
	if !strings.Contains(emptyMessage.Content, " | terminal | exit=0 | duration=") || !strings.Contains(emptyMessage.Content, " | no output") {
		t.Fatalf("empty terminal model output not compact: %q", emptyMessage.Content)
	}
	var emptyEvent *agent.Event
	for i := range events {
		event := &events[i]
		if event.Type == agent.EventToolCompleted && event.Call != nil && event.Call.ID == "term-empty" {
			emptyEvent = event
			break
		}
	}
	if emptyEvent == nil {
		t.Fatal("empty terminal completion event missing")
	}
	if !strings.Contains(emptyEvent.Output, "exit_code: 0") {
		t.Fatalf("human-facing terminal output changed: %q", emptyEvent.Output)
	}
	if !strings.Contains(emptyEvent.ModelOutput, "no output") {
		t.Fatalf("empty event missing model output: %q", emptyEvent.ModelOutput)
	}
	wire, _ := json.Marshal(emptyEvent)
	if strings.Contains(string(wire), "model_output") || strings.Contains(string(wire), `"no output"`) {
		t.Fatalf("model-only fields leaked into client event JSON: %s", wire)
	}

	// Persisted replay uses optimized model output while session records retain
	// the original human output for display/audit.
	session, err := store.Load(meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	var sawDiff, sawDedupe, sawAdaptive, sawEmpty bool
	for _, message := range session.Messages {
		if message.Role != "tool" {
			continue
		}
		if strings.Contains(message.Content, "mode: diff") {
			sawDiff = true
		}
		if strings.Contains(message.Content, "identical_to=T") {
			sawDedupe = true
		}
		if strings.Contains(message.Content, "model_reduced=true") {
			sawAdaptive = true
		}
		if strings.Contains(message.Content, " | terminal | exit=0 | duration=") && strings.Contains(message.Content, " | no output") {
			sawEmpty = true
		}
	}
	if !sawDiff || !sawDedupe || !sawAdaptive || !sawEmpty {
		t.Fatalf("persisted replay missing optimized results: diff=%v dedupe=%v adaptive=%v empty=%v", sawDiff, sawDedupe, sawAdaptive, sawEmpty)
	}

	// Restart without compaction: replay preserves optimized messages and archive
	// records remain retrievable through the production recall tool.
	restarted := buildSessionRuntime(t, workDir, meta.ID, store)
	noop := &optimizationProvider{}
	restarted.Agent.Provider = noop
	if result := runTurn(t, restarted, "continue after restart"); result.Err != nil {
		t.Fatal(result.Err)
	}
	replayed := noop.recorded()[0]
	foundDiff, foundDedupe := false, false
	for _, message := range replayed.Messages {
		if strings.Contains(message.Content, "mode: diff") {
			foundDiff = true
		}
		if strings.Contains(message.Content, "identical_to=T") {
			foundDedupe = true
		}
	}
	if !foundDiff || !foundDedupe {
		t.Fatal("restart replay lost optimized model outputs")
	}
	for _, marker := range []string{"stable file line 001", "CHANGED_MARKER", "REPEAT_CMD_MARKER", "ASSERT_MARKER", "ERROR_MARKER"} {
		if matches, err := restarted.Archive.Search(marker, 20); err != nil || len(matches) == 0 {
			t.Fatalf("archive search %q after restart failed: matches=%d err=%v", marker, len(matches), err)
		}
	}
	if !hasRecallMatch(recallSearch(t, restarted.Agent, "ASSERT_MARKER"), "ASSERT_MARKER") {
		t.Fatal("recall could not retrieve archived original adaptive output after restart")
	}
	if recallTool, ok := restarted.Agent.Registry.Get("recall"); ok {
		getResult, err := recallTool.Execute(context.Background(), json.RawMessage(fmt.Sprintf(`{"action":"get","record_id":%q,"content_offset":0,"content_limit":50000}`, largeRef)))
		if err != nil || !strings.Contains(getResult, "noise filler line 1 ") || !strings.Contains(getResult, "ERROR_MARKER") {
			t.Fatalf("recall get could not retrieve archived adaptive output: err=%v result=%s", err, getResult)
		}
	}

	// Manual compaction invalidates active differential bases and pipeline state.
	restarted.Agent.Compactor = staticCompactor{}
	if _, err := restarted.Compact(context.Background()); err != nil {
		t.Fatalf("compact: %v", err)
	}
	compacted := &optimizationProvider{steps: []optimizationStep{
		{call: toolCall("read-after-compact", "read_file", `{"path":"flow.txt"}`)},
	}}
	restarted.Agent.Provider = compacted
	if result := runTurn(t, restarted, "read after compaction"); result.Err != nil {
		t.Fatal(result.Err)
	}
	afterCompactReq := compacted.recorded()
	if len(afterCompactReq) < 2 {
		t.Fatalf("expected read+completion requests, got %d", len(afterCompactReq))
	}
	msg, ok := findToolMessage(afterCompactReq[1], "read-after-compact")
	if !ok {
		t.Fatal("post-compaction read result missing")
	}
	if strings.Contains(msg.Content, "mode: diff") || strings.Contains(msg.Content, "unchanged: true") || !strings.Contains(msg.Content, "CHANGED_MARKER") || !strings.Contains(msg.Content, "stable file line 100") {
		t.Fatalf("post-compaction read must return complete content:\n%s", msg.Content)
	}
	if !hasRecallMatch(recallSearch(t, restarted.Agent, "CHANGED_MARKER"), "CHANGED_MARKER") {
		t.Fatal("archive retrieval failed after compaction")
	}
}

func TestProductionRuntimeArchiveFailureFallbackAndCancellation(t *testing.T) {
	workDir := t.TempDir()
	store, meta := newStore(t, workDir)
	runtime := buildSessionRuntime(t, workDir, meta.ID, store)

	var runtimeRef *sessions.Runtime = runtime
	goos := goruntime.GOOS
	bodyCmd := fixtureLoop(goos, "FALLBACK_BODY_MARKER", 1, 80, "")
	provider := &optimizationProvider{
		steps: []optimizationStep{
			{call: toolCall("fallback-term", "terminal", fmt.Sprintf(`{"command":%q}`, bodyCmd))},
		},
		onRequest: func(_ agent.Request, index int) {
			if index == 0 {
				runtimeRef.Archive.SetDisabled(true)
			} else {
				runtimeRef.Archive.SetDisabled(false)
			}
		},
	}
	runtime.Agent.Provider = provider
	events, result := runTurnCapture(t, runtime, "archive failure fallback")
	if result.Err != nil {
		t.Fatalf("archive failure broke tool turn: %v", result.Err)
	}
	requests := provider.recorded()
	fallback, ok := findToolMessage(requests[1], "fallback-term")
	if !ok {
		t.Fatal("fallback tool message missing")
	}
	if strings.Contains(fallback.Content, "T1 | terminal") || strings.Contains(fallback.Content, "identical_to=") || strings.Contains(fallback.Content, "model_reduced=true") {
		t.Fatalf("archive failure result was still transformed: %s", fallback.Content)
	}
	if !strings.Contains(fallback.Content, "FALLBACK_BODY_MARKER 1") || !strings.Contains(fallback.Content, "FALLBACK_BODY_MARKER 80") {
		t.Fatalf("archive failure fallback lost complete output: %s", fallback.Content)
	}
	foundCompleted := false
	for _, event := range events {
		if event.Type == agent.EventToolCompleted && event.Call != nil && event.Call.ID == "fallback-term" {
			foundCompleted = true
			if event.ArchiveRecordID != "unavailable" {
				t.Fatalf("archive fallback sentinel missing: %q", event.ArchiveRecordID)
			}
		}
	}
	if !foundCompleted {
		t.Fatal("tool completion event missing during archive fallback")
	}

	// Cancelled tool calls remain structurally valid and replay does not lose
	// the pending assistant tool call.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	slowProvider := &optimizationProvider{steps: []optimizationStep{
		{call: toolCall("slow", "terminal", fmt.Sprintf(`{"command":%q}`, fixtureSleep(goruntime.GOOS, 30)))},
	}}
	runtime.Agent.Provider = slowProvider
	eventsCh, resultCh := runtime.Run(ctx, "start slow command")
	cancelSent := false
	var cancelEvents []agent.Event
	for event := range eventsCh {
		cancelEvents = append(cancelEvents, event)
		if event.Type == agent.EventToolStarted && !cancelSent {
			cancelSent = true
			cancel()
		}
	}
	cancelResult := <-resultCh
	if !cancelSent || cancelResult.Err == nil {
		t.Fatalf("expected cancelled slow tool (cancelSent=%v err=%v)", cancelSent, cancelResult.Err)
	}
	_ = cancelEvents
	// Replaying the interrupted session produces a structural placeholder tool
	// message, and the next turn succeeds.
	afterCancel := &optimizationProvider{}
	runtime.Agent.Provider = afterCancel
	if result := runTurn(t, runtime, "recover after cancel"); result.Err != nil {
		t.Fatalf("turn after cancellation failed: %v", result.Err)
	}
	recoveryRequest := afterCancel.recorded()[0]
	foundPlaceholder := false
	for _, message := range recoveryRequest.Messages {
		if message.Role == "tool" && strings.Contains(message.Content, "not executed") {
			foundPlaceholder = true
		}
	}
	if !foundPlaceholder {
		t.Fatal("cancelled tool call did not replay as a structured placeholder")
	}
}
