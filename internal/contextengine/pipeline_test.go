package contextengine

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/archive"
	"github.com/featheragent/featheragent/internal/tokens"
)

func newPipelineTestEngine(t *testing.T) (*engine, *archive.ArchiveSession, *tokens.Counter) {
	t.Helper()
	eng := New("pipeline-test-session").(*engine)
	arch := archive.OpenSession(t.TempDir(), "pipeline-test-session")
	counter := tokens.New()
	ConfigurePipeline(eng, PipelineConfig{Archive: arch, Counter: counter})
	return eng, arch, counter
}

func rawTerminal(exitCode int, durationMS int64, output string) string {
	return fmt.Sprintf("exit_code: %d\nduration_ms: %d\noutput_bytes: %d\noutput (first 32 KiB; full output in output_file; use process log p-1 for more):\n%s", exitCode, durationMS, len(output), output)
}

func terminalData(exitCode int, durationMS int64, output string) json.RawMessage {
	data, _ := json.Marshal(map[string]any{
		"exit_code": exitCode, "duration_ms": durationMS, "output_bytes": len(output),
		"output": output, "truncated": false, "process_id": "p-1",
	})
	return data
}

func runTools(t *testing.T, eng *engine, req agent.ToolResultRequest) agent.ToolResultResult {
	t.Helper()
	result, err := eng.ProcessToolResult(context.Background(), req)
	if err != nil {
		t.Fatalf("ProcessToolResult: %v", err)
	}
	return result
}

func TestPipelineEmptySuccessfulTerminalAndEscaping(t *testing.T) {
	eng, arch, _ := newPipelineTestEngine(t)
	result := runTools(t, eng, agent.ToolResultRequest{
		CallID: "call-1", ToolName: "terminal", Arguments: json.RawMessage(`{"command":"true"}`),
		RawOutput: rawTerminal(0, 1240, ""), ProcessData: terminalData(0, 1240, ""),
	})
	if result.ModelOutput != "T1 | terminal | exit=0 | duration=1.24s | no output" {
		t.Fatalf("unexpected empty terminal representation: %q", result.ModelOutput)
	}
	records, total, _ := arch.GetRecords(0, 10)
	if total != 1 || len(records) != 1 || records[0].Content != "" {
		t.Fatalf("archive did not preserve empty original: total=%d records=%#v", total, records)
	}

	// Unicode, delimiters and newlines in error fields stay unambiguous on the
	// header line while original body text is preserved verbatim.
	eng2, _, _ := newPipelineTestEngine(t)
	failed := runTools(t, eng2, agent.ToolResultRequest{
		CallID: "call-2", ToolName: "terminal", Arguments: json.RawMessage(`{"command":"false"}`),
		RawOutput: rawTerminal(2, 15, "héllo 🚀 | pipe\nsecond\n"), ProcessData: terminalData(2, 15, "héllo 🚀 | pipe\nsecond\n"),
		Error: "exit 2 | bad\nline", Failed: true,
	})
	if !strings.HasPrefix(failed.ModelOutput, "tool error: ") {
		t.Fatalf("failed result lost error prefix: %q", failed.ModelOutput)
	}
	header := strings.SplitN(failed.ModelOutput, "\n", 2)[0]
	if !strings.Contains(header, "exit 2 \\| bad\\nline") {
		// Header must be a single escaped line.
		t.Fatalf("failure header not escaped: %q", header)
	}
	if !strings.Contains(failed.ModelOutput, "héllo 🚀 | pipe") {
		t.Fatalf("unicode body lost: %q", failed.ModelOutput)
	}
}

func TestPipelineAdaptiveUnstructuredPreservesDiagnosticsAndArchive(t *testing.T) {
	eng, arch, counter := newPipelineTestEngine(t)
	var b strings.Builder
	b.WriteString("HEAD-MARKER first line\n")
	for i := 1; i <= 1200; i++ {
		fmt.Fprintf(&b, "routine log line %04d with enough text to consume context\n", i)
		if i == 300 {
			b.WriteString("warning: deprecated configuration option\n")
		}
		if i == 750 {
			b.WriteString("FAIL TestSomething expected value\n")
		}
		if i == 1100 {
			b.WriteString("error: panic stack trace at main.go:42\n")
		}
	}
	b.WriteString("TAIL-MARKER last line\n")
	body := b.String()
	result := runTools(t, eng, agent.ToolResultRequest{
		CallID: "call-large", ToolName: "terminal", Arguments: json.RawMessage(`{"command":"large"}`),
		RawOutput: rawTerminal(0, 2500, body), ProcessData: terminalData(0, 2500, body),
		ContextWindow: 128000, TokensUsed: 1000,
	})
	out := result.ModelOutput
	for _, want := range []string{"HEAD-MARKER first line", "TAIL-MARKER last line", "warning: deprecated configuration option", "FAIL TestSomething expected value", "panic stack trace at main.go:42", "model_reduced=true", "lines_omitted=", "ref=arc-"} {
		if !strings.Contains(out, want) {
			t.Fatalf("adaptive output missing %q:\n%s", want, out)
		}
	}
	if counter.CountText(out) >= counter.CountText(body) {
		t.Fatalf("adaptive output did not reduce tokens: out=%d body=%d", counter.CountText(out), counter.CountText(body))
	}
	header := strings.SplitN(out, "\n", 2)[0]
	if strings.Contains(header, "capture_truncated=true") {
		t.Fatalf("model reduction misreported as capture limitation: %s", header)
	}
	var ref string
	for _, part := range strings.Split(header, " | ") {
		if strings.HasPrefix(part, "ref=") {
			ref = strings.TrimPrefix(part, "ref=")
		}
	}
	if ref == "" {
		t.Fatalf("adaptive output lacks archive reference: %s", header)
	}
	rec, err := arch.GetByID(ref)
	if err != nil {
		t.Fatalf("archive record %s: %v", ref, err)
	}
	if rec.Content != body {
		t.Fatal("archive did not preserve the complete original captured output")
	}

	// Existing capture limitation is distinguished from model-facing reduction.
	procData, _ := json.Marshal(map[string]any{
		"exit_code": 0, "duration_ms": 10, "output_bytes": len(body), "output": body,
		"truncated": true, "output_file": "/tmp/spool-1", "process_id": "p-1",
	})
	eng2, _, _ := newPipelineTestEngine(t)
	captured := runTools(t, eng2, agent.ToolResultRequest{
		CallID: "call-cap", ToolName: "terminal", Arguments: json.RawMessage(`{"command":"large"}`),
		RawOutput: rawTerminal(0, 10, body), ProcessData: procData,
	})
	if !strings.Contains(strings.SplitN(captured.ModelOutput, "\n", 2)[0], "capture_truncated=true") {
		t.Fatalf("capture limitation missing: %s", captured.ModelOutput)
	}
}

func TestPipelineSmallOutputsCompleteAndStructuredJSON(t *testing.T) {
	eng, _, _ := newPipelineTestEngine(t)
	small := "line one\nline two\nline three\n"
	result := runTools(t, eng, agent.ToolResultRequest{
		CallID: "call-small", ToolName: "terminal", Arguments: json.RawMessage(`{"command":"small"}`),
		RawOutput: rawTerminal(0, 5, small), ProcessData: terminalData(0, 5, small),
	})
	for _, line := range []string{"line one", "line two", "line three"} {
		if !strings.Contains(result.ModelOutput, line) {
			t.Fatalf("small complete output missing %q: %s", line, result.ModelOutput)
		}
	}
	if strings.Contains(result.ModelOutput, "model_reduced=true") {
		t.Fatalf("small output was reduced: %s", result.ModelOutput)
	}

	generic := runTools(t, eng, agent.ToolResultRequest{
		CallID: "call-generic", ToolName: "memory", Arguments: json.RawMessage(`{"action":"read"}`),
		RawOutput: "short memory value\n",
	})
	if generic.ModelOutput != "short memory value\n" {
		t.Fatalf("generic short output altered: %q", generic.ModelOutput)
	}

	// Large structured output reduces deterministically to valid JSON and
	// preserves a top-level diagnostic field.
	var items []map[string]any
	for i := 0; i < 400; i++ {
		items = append(items, map[string]any{"id": i, "message": strings.Repeat("payload ", 30)})
	}
	structured, _ := json.Marshal(map[string]any{"error": "important failure detail", "items": items, "warning": "keep me"})
	eng2, arch2, counter := newPipelineTestEngine(t)
	jsonResult := runTools(t, eng2, agent.ToolResultRequest{
		CallID: "call-json", ToolName: "web_fetch", Arguments: json.RawMessage(`{"url":"https://example.invalid"}`),
		RawOutput: string(structured),
	})
	parts := strings.SplitN(jsonResult.ModelOutput, "\n", 2)
	if len(parts) != 2 || !strings.Contains(parts[0], "model_reduced=true") || !strings.Contains(parts[0], "ref=arc-") {
		t.Fatalf("structured reduction header unexpected: %q", jsonResult.ModelOutput)
	}
	if !json.Valid([]byte(parts[1])) {
		t.Fatalf("structured reduction is not valid JSON: %s", parts[1])
	}
	if !strings.Contains(parts[1], "important failure detail") || !strings.Contains(parts[1], `"truncated":true`) {
		t.Fatalf("structured reduction lost diagnostic/truncation metadata: %s", parts[1])
	}
	if counter.CountText(jsonResult.ModelOutput) >= counter.CountText(string(structured)) {
		t.Fatal("structured reduction did not reduce tokens")
	}
	ref := strings.TrimPrefix(strings.Fields(strings.Split(parts[0], "ref=")[1])[0], "")
	if rec, err := arch2.GetByID(ref); err != nil || rec.Content != string(structured) {
		t.Fatalf("structured archive original unavailable: ref=%s err=%v", ref, err)
	}
}

func TestPipelineDeduplicationAndMeaningfulDifferences(t *testing.T) {
	eng, _, _ := newPipelineTestEngine(t)
	var bodyBuilder strings.Builder
	for i := 0; i < 80; i++ {
		fmt.Fprintf(&bodyBuilder, "repeated command output line %02d\n", i)
	}
	body := bodyBuilder.String()
	args := json.RawMessage(`{"command":"generate-report"}`)
	first := runTools(t, eng, agent.ToolResultRequest{
		CallID: "c1", ToolName: "terminal", Arguments: args,
		RawOutput: rawTerminal(0, 20, body), ProcessData: terminalData(0, 20, body),
	})
	if strings.HasPrefix(first.ModelOutput, "T1 | terminal") == false {
		t.Fatalf("first result not compactly serialized: %s", first.ModelOutput)
	}
	second := runTools(t, eng, agent.ToolResultRequest{
		CallID: "c2", ToolName: "terminal", Arguments: args,
		RawOutput: rawTerminal(0, 20, body), ProcessData: terminalData(0, 20, body),
	})
	if !strings.Contains(second.ModelOutput, "identical_to=T1") || !strings.Contains(second.ModelOutput, "ref=arc-") {
		t.Fatalf("identical repeated output not deduplicated: %s", second.ModelOutput)
	}
	if strings.Contains(second.ModelOutput, "repeated command output line") {
		t.Fatalf("deduplicated result repeated body: %s", second.ModelOutput)
	}

	// Different output with identical arguments must be retained.
	changedBody := strings.Replace(body, "line 40", "line 40 CHANGED", 1)
	changed := runTools(t, eng, agent.ToolResultRequest{
		CallID: "c3", ToolName: "terminal", Arguments: args,
		RawOutput: rawTerminal(0, 20, changedBody), ProcessData: terminalData(0, 20, changedBody),
	})
	if strings.Contains(changed.ModelOutput, "identical_to=") || !strings.Contains(changed.ModelOutput, "line 40 CHANGED") {
		t.Fatalf("meaningfully different output was hidden: %s", changed.ModelOutput)
	}

	// Same output with different arguments is not identical.
	otherArgs := json.RawMessage(`{"command":"generate-other"}`)
	other := runTools(t, eng, agent.ToolResultRequest{
		CallID: "c4", ToolName: "terminal", Arguments: otherArgs,
		RawOutput: rawTerminal(0, 20, body), ProcessData: terminalData(0, 20, body),
	})
	if strings.Contains(other.ModelOutput, "identical_to=") {
		t.Fatalf("different arguments were treated as duplicate: %s", other.ModelOutput)
	}

	// Changed exit status and repeated failures are preserved independently.
	failBody := "failure diagnostic line\n"
	f1 := runTools(t, eng, agent.ToolResultRequest{
		CallID: "f1", ToolName: "terminal", Arguments: args,
		RawOutput: rawTerminal(1, 20, failBody), ProcessData: terminalData(1, 20, failBody),
		Error: "command exited with code 1", Failed: true,
	})
	f2 := runTools(t, eng, agent.ToolResultRequest{
		CallID: "f2", ToolName: "terminal", Arguments: args,
		RawOutput: rawTerminal(1, 20, failBody), ProcessData: terminalData(1, 20, failBody),
		Error: "command exited with code 1", Failed: true,
	})
	for _, res := range []agent.ToolResultResult{f1, f2} {
		if strings.Contains(res.ModelOutput, "identical_to=") || !strings.Contains(res.ModelOutput, "failure diagnostic line") || !strings.Contains(res.ModelOutput, "tool error:") {
			t.Fatalf("repeated failure was hidden: %s", res.ModelOutput)
		}
	}
}

func TestPipelineRepeatedLogGroupingAndOrder(t *testing.T) {
	eng, _, _ := newPipelineTestEngine(t)
	var b strings.Builder
	for i := 0; i < 60; i++ {
		fmt.Fprintf(&b, "distinct entry %02d\n", i)
	}
	b.WriteString("same repeated log\nsame repeated log\nsame repeated log\nsame repeated log\n")
	b.WriteString("warning: repeated warning\nwarning: repeated warning\nwarning: repeated warning\n")
	body := b.String()
	result := runTools(t, eng, agent.ToolResultRequest{
		CallID: "logs", ToolName: "terminal", Arguments: json.RawMessage(`{"command":"logs"}`),
		RawOutput: rawTerminal(0, 10, body), ProcessData: terminalData(0, 10, body),
	})
	if !strings.Contains(result.ModelOutput, "same repeated log [repeated 4x consecutively]") {
		t.Fatalf("repeated non-diagnostic log was not grouped with multiplicity:\n%s", result.ModelOutput)
	}
	if strings.Count(result.ModelOutput, "warning: repeated warning") != 3 {
		t.Fatalf("diagnostic warnings should remain explicitly repeated:\n%s", result.ModelOutput)
	}
	first := strings.Index(result.ModelOutput, "distinct entry 00")
	last := strings.Index(result.ModelOutput, "distinct entry 59")
	group := strings.Index(result.ModelOutput, "same repeated log [repeated")
	warn := strings.Index(result.ModelOutput, "warning: repeated warning")
	if !(first >= 0 && first < last && last < group && group < warn) {
		t.Fatalf("grouping did not preserve order:\n%s", result.ModelOutput)
	}
}

func TestPipelineArchiveFailureFallbackAndFailedTool(t *testing.T) {
	eng, arch, _ := newPipelineTestEngine(t)
	arch.SetDisabled(true)
	body := strings.Repeat("line that must not be reduced\n", 400)
	raw := rawTerminal(0, 10, body)
	result := runTools(t, eng, agent.ToolResultRequest{
		CallID: "c1", ToolName: "terminal", Arguments: json.RawMessage(`{"command":"large"}`),
		RawOutput: raw, ProcessData: terminalData(0, 10, body),
	})
	if result.ModelOutput != raw {
		t.Fatalf("archive failure should fall back to complete raw result, got:\n%s", result.ModelOutput)
	}
	if result.ArchiveRecordID != "unavailable" {
		t.Fatalf("archive failure sentinel missing: %q", result.ArchiveRecordID)
	}
	failed := runTools(t, eng, agent.ToolResultRequest{
		CallID: "c2", ToolName: "unknown", Arguments: json.RawMessage(`{}`),
		Failed: true, Error: "expected failure",
	})
	if failed.ModelOutput != "tool error: expected failure" {
		t.Fatalf("failed fallback changed: %q", failed.ModelOutput)
	}
}

func TestPipelineDeterminismSyncResumeAndInvalidation(t *testing.T) {
	body := strings.Repeat("deterministic output line\n", 100)
	args := json.RawMessage(`{"command":"repeat"}`)
	runOne := func() string {
		eng, _, _ := newPipelineTestEngine(t)
		return runTools(t, eng, agent.ToolResultRequest{
			CallID: "call", ToolName: "terminal", Arguments: args,
			RawOutput: rawTerminal(0, 10, body), ProcessData: terminalData(0, 10, body),
		}).ModelOutput
	}
	if a, b := runOne(), runOne(); a != b {
		t.Fatalf("pipeline output is not deterministic:\n%s\nvs\n%s", a, b)
	}

	// Resume a new engine with the prior compact result present in messages:
	// an identical call deduplicates against T1. When that message is compacted
	// away, deduplication must stop.
	eng, arch, _ := newPipelineTestEngine(t)
	first := runTools(t, eng, agent.ToolResultRequest{
		CallID: "call1", ToolName: "terminal", Arguments: args,
		RawOutput: rawTerminal(0, 10, body), ProcessData: terminalData(0, 10, body),
	})
	messages := []agent.Message{
		{Role: "assistant", ToolCalls: []agent.ToolCall{{ID: "call1", Name: "terminal", Arguments: args}}},
		{Role: "tool", ToolCallID: "call1", Content: first.ModelOutput},
	}
	resumed := New("pipeline-test-session").(*engine)
	ConfigurePipeline(resumed, PipelineConfig{Archive: arch, Counter: tokens.New()})
	original := agent.Request{Model: "mock", Messages: append([]agent.Message(nil), messages...)}
	assembled, err := resumed.AssembleRequest(context.Background(), original)
	if err != nil {
		t.Fatal(err)
	}
	if len(assembled.Messages) != len(original.Messages) || assembled.Messages[1].Content != original.Messages[1].Content {
		t.Fatal("AssembleRequest must preserve transmitted message prefix")
	}
	second := runTools(t, resumed, agent.ToolResultRequest{
		CallID: "call2", ToolName: "terminal", Arguments: args,
		RawOutput: rawTerminal(0, 10, body), ProcessData: terminalData(0, 10, body),
	})
	if !strings.Contains(second.ModelOutput, "identical_to=T1") {
		t.Fatalf("resumed engine did not deduplicate against active previous result: %s", second.ModelOutput)
	}

	// Simulate compaction: T1 is no longer in active messages.
	resumed.AssembleRequest(context.Background(), agent.Request{Messages: []agent.Message{{Role: "user", Content: "compact summary only"}}})
	third := runTools(t, resumed, agent.ToolResultRequest{
		CallID: "call3", ToolName: "terminal", Arguments: args,
		RawOutput: rawTerminal(0, 10, body), ProcessData: terminalData(0, 10, body),
	})
	if strings.Contains(third.ModelOutput, "identical_to=") {
		t.Fatalf("deduplication referenced inactive compacted context: %s", third.ModelOutput)
	}
	InvalidateActiveContext(resumed)
	engineRaw, err := json.Marshal(resumed)
	if err == nil && strings.Contains(string(engineRaw), "identical_to") {
		// Not expected; engine has no exported fields; this branch is just a guard.
		t.Fatal("unexpected state serialization")
	}
}
