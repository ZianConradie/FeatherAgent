// Package integration tests end-to-end archive, recall and request-assembly
// behaviour through the production runtime construction path.
package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/recallschema"
	"github.com/featheragent/featheragent/internal/runtimebuild"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/tokens"
	"github.com/featheragent/featheragent/internal/usage"
)

const (
	fileMarker     = "ORIGINAL-FILE-CONTENT-MARKER"
	commandMarker  = "TERMINAL-OUTPUT-MARKER"
	compactionText = "COMPACTION-SUMMARY-MARKER"
)

// scriptedToolProvider drives the real agent loop: round one reads the file,
// round two runs the terminal command, round three completes. Every provider
// request is recorded so tests can inspect request assembly.
type scriptedToolProvider struct {
	fileName string

	mu       sync.Mutex
	requests []agent.Request
}

func (p *scriptedToolProvider) Stream(_ context.Context, request agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.mu.Lock()
	p.requests = append(p.requests, request)
	p.mu.Unlock()

	out := make(chan agent.StreamEvent, 2)
	errs := make(chan error)
	toolResults := 0
	for _, message := range request.Messages {
		if message.Role == "tool" {
			toolResults++
		}
	}
	switch toolResults {
	case 0:
		call := agent.ToolCall{ID: "call-read", Name: "read_file", Arguments: json.RawMessage(fmt.Sprintf(`{"path":%q}`, p.fileName))}
		out <- agent.StreamEvent{ToolCall: &call}
	case 1:
		call := agent.ToolCall{ID: "call-terminal", Name: "terminal", Arguments: json.RawMessage(fmt.Sprintf(`{"command":%q}`, "echo "+commandMarker))}
		out <- agent.StreamEvent{ToolCall: &call}
	default:
		out <- agent.StreamEvent{TextDelta: "work complete"}
	}
	out <- agent.StreamEvent{Finish: true}
	close(out)
	close(errs)
	return out, errs
}

func (p *scriptedToolProvider) recorded() []agent.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]agent.Request(nil), p.requests...)
}

// staticCompactor stands in for the configured compactor while exercising the
// real compaction persistence and archive-recording path.
type staticCompactor struct{}

func (staticCompactor) Compact(ctx context.Context, request agent.CompactionRequest) (agent.CompactionResult, error) {
	if err := ctx.Err(); err != nil {
		return agent.CompactionResult{}, err
	}
	if len(request.Messages) < 2 {
		return agent.CompactionResult{}, fmt.Errorf("not enough messages to compact")
	}
	return agent.CompactionResult{
		Summary: compactionText,
		Context: append([]agent.Message(nil), request.Messages[len(request.Messages)-1:]...),
		Removed: len(request.Messages) - 1,
	}, nil
}

func newStore(t *testing.T, root string) (*sessions.Store, sessions.Metadata) {
	t.Helper()
	store := sessions.NewStore(filepath.Join(root, "sessions"))
	meta, err := store.Create(root)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	return store, meta
}

func buildSessionRuntime(t *testing.T, workDir, sessionID string, store *sessions.Store) *sessions.Runtime {
	t.Helper()
	tracker, err := usage.NewTracker(nil)
	if err != nil {
		t.Fatalf("usage tracker: %v", err)
	}
	built, _, _, _, err := runtimebuild.Build(workDir, sessionID, false, false, store, tracker, tokens.New())
	if err != nil {
		t.Fatalf("build runtime: %v", err)
	}
	t.Cleanup(func() { _ = built.Close() })
	resumed, err := sessions.Resume(store, sessionID, built)
	if err != nil {
		t.Fatalf("resume runtime: %v", err)
	}
	return resumed
}

func runTurn(t *testing.T, runtime *sessions.Runtime, input string) agent.Result {
	t.Helper()
	events, results := runtime.Run(context.Background(), input)
	for range events {
	}
	result := <-results
	if result.Err != nil {
		t.Fatalf("run turn %q: %v", input, result.Err)
	}
	return result
}

func recallSearch(t *testing.T, runtime agent.Runtime, query string) string {
	t.Helper()
	tool, ok := runtime.Registry.Get("recall")
	if !ok {
		t.Fatal("recall tool is not registered")
	}
	result, err := tool.Execute(context.Background(), json.RawMessage(fmt.Sprintf(`{"action":"search","query":%q,"limit":20}`, query)))
	if err != nil {
		t.Fatalf("recall search %q: %v", query, err)
	}
	return result
}

// hasRecallMatch distinguishes real search matches from the recall tool's
// "no historical records matching %q" response, which echoes the query and
// would otherwise make a substring check meaningless.
func hasRecallMatch(result, marker string) bool {
	return strings.HasPrefix(result, "search results for") && strings.Contains(result, marker)
}

// TestArchiveEndToEndAcceptance exercises the full production path: a fresh
// session reads a synthetic file, runs a terminal command, modifies the file,
// compacts, restarts, and later recalls the original contents and command
// output. Another session must never see those records.
func TestArchiveEndToEndAcceptance(t *testing.T) {
	workDir := t.TempDir()
	store, meta := newStore(t, workDir)

	content := "line one\n" + fileMarker + "\nline three\n"
	fileName := "synthetic.txt"
	if err := os.WriteFile(filepath.Join(workDir, fileName), []byte(content), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	runtime := buildSessionRuntime(t, workDir, meta.ID, store)
	scripted := &scriptedToolProvider{fileName: fileName}
	runtime.Agent.Provider = scripted
	runtime.Agent.Compactor = staticCompactor{}

	runTurn(t, runtime, "inspect the file and run the command")

	// The executable registry is the authoritative schema source. Every
	// provider request must advertise exactly those tools, recall exactly once,
	// and context estimates must use the same definitions.
	requests := scripted.recorded()
	if len(requests) != 3 {
		t.Fatalf("expected 3 provider rounds, got %d", len(requests))
	}
	registrySpecs := runtime.Agent.Registry.Specs()
	requestTools := requests[0].Tools
	if len(requestTools) != len(registrySpecs) {
		t.Fatalf("provider tools (%d) diverge from registry specs (%d)", len(requestTools), len(registrySpecs))
	}
	for i, spec := range registrySpecs {
		if requestTools[i].Name != spec.Name || string(requestTools[i].Parameters) != string(spec.Parameters) {
			t.Fatalf("provider tool %q diverges from registry definition", spec.Name)
		}
	}
	estimated := runtime.Agent.Tokens.CountRequest(runtime.Agent.SystemPrompt, requests[0].Messages, requestTools)
	registryEstimated := runtime.Agent.Tokens.CountRequest(runtime.Agent.SystemPrompt, requests[0].Messages, registrySpecs)
	if estimated != registryEstimated {
		t.Fatalf("context estimate ignores registry tools: %d vs %d", estimated, registryEstimated)
	}

	for i, request := range requests {
		if request.Model != "mock" {
			t.Fatalf("round %d lost model: %q", i, request.Model)
		}
		if len(request.Messages) == 0 {
			t.Fatalf("round %d lost messages", i)
		}
		recallCount := 0
		for _, spec := range request.Tools {
			if spec.Name == "recall" {
				recallCount++
				if !json.Valid(spec.Parameters) {
					t.Fatalf("round %d recall schema is invalid JSON", i)
				}
				if string(spec.Parameters) != recallschema.Parameters {
					t.Fatalf("round %d recall schema drifted from canonical definition", i)
				}
			}
		}
		if recallCount != 1 {
			t.Fatalf("round %d expected exactly one recall schema, got %d", i, recallCount)
		}
	}

	// The real tools must have produced the expected evidence.
	loaded, err := store.Load(meta.ID)
	if err != nil {
		t.Fatalf("load session: %v", err)
	}
	var sawRead, sawCommand bool
	for _, record := range loaded.Records {
		if record.Type != "tool_result" {
			continue
		}
		if strings.Contains(record.Output, fileMarker) {
			sawRead = true
		}
		if strings.Contains(record.Output, commandMarker) {
			sawCommand = true
		}
	}
	if !sawRead || !sawCommand {
		t.Fatalf("expected real tool results in session, read=%v command=%v", sawRead, sawCommand)
	}

	// Trigger the existing compaction path.
	if _, err := runtime.Compact(context.Background()); err != nil {
		t.Fatalf("compact: %v", err)
	}

	// Modify the file: recall must still return the original contents.
	if err := os.WriteFile(filepath.Join(workDir, fileName), []byte("REPLACED CONTENT"), 0o644); err != nil {
		t.Fatalf("modify fixture: %v", err)
	}

	// Restart the session through the production construction + resume path.
	restarted := buildSessionRuntime(t, workDir, meta.ID, store)

	fileRecall := recallSearch(t, restarted.Agent, fileMarker)
	if !hasRecallMatch(fileRecall, fileMarker) {
		t.Fatalf("recall did not return the original file contents: %s", fileRecall)
	}
	if hasRecallMatch(fileRecall, "REPLACED CONTENT") {
		t.Fatalf("recall returned modified contents instead of the archived original: %s", fileRecall)
	}
	commandRecall := recallSearch(t, restarted.Agent, commandMarker)
	if !hasRecallMatch(commandRecall, commandMarker) {
		t.Fatalf("recall did not return the command output: %s", commandRecall)
	}
	compactionRecall := recallSearch(t, restarted.Agent, compactionText)
	if !hasRecallMatch(compactionRecall, compactionText) {
		t.Fatalf("recall did not return the compaction record: %s", compactionRecall)
	}

	// A different session must see nothing from this session.
	otherMeta, err := store.Create(workDir)
	if err != nil {
		t.Fatalf("create other session: %v", err)
	}
	other := buildSessionRuntime(t, workDir, otherMeta.ID, store)
	for _, query := range []string{fileMarker, commandMarker} {
		result := recallSearch(t, other.Agent, query)
		if hasRecallMatch(result, query) {
			t.Fatalf("other session leaked records for %q: %s", query, result)
		}
	}
}

// TestProductionRegistryAdvertisesExecutableTools proves the production
// registry is the authoritative schema source: every advertised tool resolves
// to a registered implementation, recall is present exactly once and works,
// and the pre-existing tool set is unchanged.
func TestProductionRegistryAdvertisesExecutableTools(t *testing.T) {
	workDir := t.TempDir()
	store, meta := newStore(t, workDir)
	runtime := buildSessionRuntime(t, workDir, meta.ID, store)

	specs := runtime.Agent.Registry.Specs()
	seen := map[string]bool{}
	recallCount := 0
	for _, spec := range specs {
		if seen[spec.Name] {
			t.Fatalf("tool %q advertised more than once", spec.Name)
		}
		seen[spec.Name] = true
		tool, ok := runtime.Agent.Registry.Get(spec.Name)
		if !ok {
			t.Fatalf("advertised tool %q is not registered", spec.Name)
		}
		if tool.Spec().Name != spec.Name || !json.Valid(spec.Parameters) {
			t.Fatalf("advertised tool %q has an invalid spec", spec.Name)
		}
		if spec.Name == "recall" {
			recallCount++
			result, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"list","limit":1}`))
			if err != nil {
				t.Fatalf("recall is not executable through its registry entry: %v", err)
			}
			if !strings.Contains(strings.ToLower(result), "record") {
				t.Fatalf("recall returned an unexpected response: %s", result)
			}
		}
	}
	if recallCount != 1 {
		t.Fatalf("recall advertised %d times, want exactly once", recallCount)
	}
	for _, name := range []string{"terminal", "process", "read_file", "edit_file", "write_file", "todo", "web_search", "web_fetch", "memory", "skill", "ask_user"} {
		if !seen[name] {
			t.Fatalf("existing tool %q was lost", name)
		}
	}
}

// TestArchiveSharedOwnershipAndConcurrentWrites proves that one authoritative
// archive backs concurrent recording and recall, and that a restart reopens the
// same records.
func TestArchiveSharedOwnershipAndConcurrentWrites(t *testing.T) {
	workDir := t.TempDir()
	store, meta := newStore(t, workDir)
	runtime := buildSessionRuntime(t, workDir, meta.ID, store)

	if _, ok := runtime.Agent.Registry.Get("recall"); !ok {
		t.Fatal("recall tool is not registered")
	}

	const writers = 8
	const perWriter = 25
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(writer int) {
			defer wg.Done()
			for j := 0; j < perWriter; j++ {
				runtime.RecordUserMessage(fmt.Sprintf("concurrent-%d-%d", writer, j))
			}
		}(i)
	}
	wg.Wait()

	want := writers * perWriter
	if got := runtime.Archive.Count(); got != want {
		t.Fatalf("expected %d archived records, got %d", want, got)
	}
	result := recallSearch(t, runtime.Agent, "concurrent-3-7")
	if !hasRecallMatch(result, "concurrent-3-7") {
		t.Fatalf("recall missed concurrent record: %s", result)
	}

	// Restart and read through the same shared archive instance.
	restarted := buildSessionRuntime(t, workDir, meta.ID, store)
	if restarted.Archive != runtime.Archive {
		t.Fatal("resume created a second archive instance for the same session")
	}
	if got := restarted.Archive.Count(); got != want {
		t.Fatalf("archive lost records across restart: got %d want %d", got, want)
	}
	restartRecall := recallSearch(t, restarted.Agent, "concurrent-7-24")
	if !hasRecallMatch(restartRecall, "concurrent-7-24") {
		t.Fatalf("recall after restart missed record: %s", restartRecall)
	}
}

// TestArchiveSessionSwitchIsolation verifies that alternating session runtimes
// never mix records in recall.
func TestArchiveSessionSwitchIsolation(t *testing.T) {
	workDir := t.TempDir()
	store := sessions.NewStore(filepath.Join(workDir, "sessions"))
	first, err := store.Create(workDir)
	if err != nil {
		t.Fatalf("create first session: %v", err)
	}
	second, err := store.Create(workDir)
	if err != nil {
		t.Fatalf("create second session: %v", err)
	}

	firstRuntime := buildSessionRuntime(t, workDir, first.ID, store)
	secondRuntime := buildSessionRuntime(t, workDir, second.ID, store)

	firstRuntime.RecordUserMessage("first-session-private-marker")
	secondRuntime.RecordUserMessage("second-session-private-marker")

	if result := recallSearch(t, firstRuntime.Agent, "first-session-private-marker"); !hasRecallMatch(result, "first-session-private-marker") {
		t.Fatalf("first session did not recall its own record: %s", result)
	}
	if result := recallSearch(t, firstRuntime.Agent, "second-session-private-marker"); hasRecallMatch(result, "second-session-private-marker") {
		t.Fatalf("first session leaked the second session record: %s", result)
	}
	if result := recallSearch(t, secondRuntime.Agent, "first-session-private-marker"); hasRecallMatch(result, "first-session-private-marker") {
		t.Fatalf("second session leaked the first session record: %s", result)
	}
}
