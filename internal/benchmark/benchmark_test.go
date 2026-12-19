package benchmark

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/contextengine"
	"github.com/featheragent/featheragent/internal/permissions"
	"github.com/featheragent/featheragent/internal/tokens"
	"github.com/featheragent/featheragent/internal/tools"
	"github.com/featheragent/featheragent/internal/usage"
)

func TestTokenBenchmarkWorkloads(t *testing.T) {
	for _, scenario := range Workloads() {
		scenario := scenario
		t.Run(scenario.Name, func(t *testing.T) {
			result := RunScenario(t, scenario)
			t.Log(FormatResult(result))
			if result.InputTokens <= 0 || result.MainRounds <= 0 {
				t.Fatalf("incomplete measurement: %+v", result)
			}
			// UncachedTokens may be -1 when cache status is unknown (scripted providers don't report cache)
			if result.UncachedTokens >= 0 && result.UncachedTokens != result.InputTokens {
				t.Fatalf("uncached tokens mismatch: %d vs %d (input=%d, cached=%d, cached_known=%v)", result.UncachedTokens, result.InputTokens-result.CachedTokens, result.InputTokens, result.CachedTokens, result.CachedKnown)
			}
			if result.ReportedCalls != 0 {
				t.Fatalf("deterministic benchmark invented provider usage: %+v", result)
			}
			if result.EstimatedCalls == 0 {
				t.Fatalf("estimate accounting missing: %+v", result)
			}
		})
	}
}

// TestBenchmarkRequestsIncludeRecallSchema verifies that the executable
// benchmark registries advertise the real recall tool, that the assembler does
// not inject schemas, and that recall overhead is measured for both main and
// subagent requests without changing the workload fixtures.
func TestBenchmarkRequestsIncludeRecallSchema(t *testing.T) {
	var scenario Scenario
	for _, workload := range Workloads() {
		if workload.Name == "subagent_delegation" {
			scenario = workload
			break
		}
	}
	if scenario.Name == "" {
		t.Fatal("subagent_delegation workload is missing")
	}
	result := RunScenario(t, scenario)
	profile := ProfileOutputFromResult(result, ProfileConfiguration{Model: "mock", ContextWindow: 128000})
	if !profile.Requests.RecallSchemaPresent {
		t.Fatalf("benchmark requests did not advertise recall: %+v", profile.Requests)
	}
	if profile.Requests.RecallSchemaMainTokens <= 0 {
		t.Fatalf("main recall overhead was not measured: %+v", profile.Requests)
	}
	if profile.Requests.RecallSchemaSubagentTokens <= 0 {
		t.Fatalf("subagent recall overhead was not measured: %+v", profile.Requests)
	}
	if profile.Requests.RecallSchemaTokens != profile.Requests.RecallSchemaMainTokens+profile.Requests.RecallSchemaSubagentTokens {
		t.Fatalf("recall overhead was not reconciled: %+v", profile.Requests)
	}
	if profile.Requests.SubagentRequests <= 0 {
		t.Fatalf("no subagent requests measured: %+v", profile.Requests)
	}
	if profile.Requests.TotalMain <= 0 {
		t.Fatalf("no main requests measured: %+v", profile.Requests)
	}
}

// TestBenchmarkRegistryIsExecutableAndAssemblerIsPassThrough proves the tool
// registry is the authoritative schema source: every advertised tool resolves
// to an executable implementation, recall appears exactly once, and request
// assembly preserves the registry's tool list.
func TestBenchmarkRegistryIsExecutableAndAssemblerIsPassThrough(t *testing.T) {
	h := newHarness(t, t.TempDir(), harnessOptions{})
	defer h.Close()

	specs := h.Registry.Specs()
	recallCount := 0
	for _, spec := range specs {
		tool, ok := h.Registry.Get(spec.Name)
		if !ok {
			t.Fatalf("advertised tool %q is not registered", spec.Name)
		}
		if tool.Spec().Name != spec.Name {
			t.Fatalf("advertised tool %q resolves to %q", spec.Name, tool.Spec().Name)
		}
		if spec.Name == "recall" {
			recallCount++
			if _, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"list","limit":1}`)); err != nil {
				t.Fatalf("recall tool is not executable: %v", err)
			}
		}
	}
	if recallCount != 1 {
		t.Fatalf("recall advertised %d times, want exactly once", recallCount)
	}

	// Existing tool restrictions stay intact: opt-in registration without an
	// archive must not silently advertise a non-functional recall tool.
	bare, _, _, err := tools.NewSystemRegistry(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := bare.Get("recall"); ok {
		t.Fatal("recall registered without an archive dependency")
	}

	assembled, err := contextengine.New("bench").AssembleRequest(context.Background(), agent.Request{
		Model:    "mock",
		Messages: []agent.Message{{Role: "user", Content: "hello"}},
		Tools:    specs,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(assembled.Tools, specs) {
		t.Fatalf("assembler rewrote tool definitions:\n got %+v\nwant %+v", assembled.Tools, specs)
	}
	if assembled.Model != "mock" || len(assembled.Messages) != 1 {
		t.Fatalf("assembler changed request contents: %+v", assembled)
	}
}

func TestTokenBenchmarkSurvey(t *testing.T) {
	overhead := Survey(t)
	t.Logf("core=%d soul=%d skills=%d subagents=%d mcp=%d prompt=%d schemas=%d total=%d",
		overhead.CorePrompt, overhead.SoulPrompt, overhead.SkillIndex, overhead.SubagentIndex, overhead.MCPIndex,
		overhead.TotalPrompt, overhead.ToolSchemas, overhead.ToolTotal)
	names := make([]string, 0, len(overhead.ToolByName))
	for name := range overhead.ToolByName {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		t.Logf("tool %-28s %d", name, overhead.ToolByName[name])
	}
	if overhead.TotalPrompt <= 0 || overhead.ToolSchemas <= 0 || len(overhead.ToolByName) < 10 {
		t.Fatalf("incomplete survey: %+v", overhead)
	}
}

// GenerateProfiles is retained for legacy tests; new profile collection uses GenerateCurrentProfiles.
func GenerateProfiles(dir string) error {
	return GenerateCurrentProfiles(dir)
}

func TestTokenBenchmarkIsDeterministic(t *testing.T) {
	scenario := Workloads()[1] // read_source_file
	first := RunScenario(t, scenario)
	second := RunScenario(t, scenario)
	// Compare deterministic fields only; memory measurements vary between runs
	if first.Workload != second.Workload {
		t.Fatalf("workload name mismatch: %s vs %s", first.Workload, second.Workload)
	}
	if first.MainRounds != second.MainRounds {
		t.Fatalf("rounds mismatch: %d vs %d", first.MainRounds, second.MainRounds)
	}
	if first.ToolCalls != second.ToolCalls {
		t.Fatalf("tool calls mismatch: %d vs %d", first.ToolCalls, second.ToolCalls)
	}
	if first.InputTokens != second.InputTokens {
		t.Fatalf("input tokens mismatch: %d vs %d", first.InputTokens, second.InputTokens)
	}
	if first.OutputTokens != second.OutputTokens {
		t.Fatalf("output tokens mismatch: %d vs %d", first.OutputTokens, second.OutputTokens)
	}
	if first.CachedTokens != second.CachedTokens {
		t.Fatalf("cached tokens mismatch: %d vs %d", first.CachedTokens, second.CachedTokens)
	}
	if first.PromptTokens != second.PromptTokens {
		t.Fatalf("prompt tokens mismatch: %d vs %d", first.PromptTokens, second.PromptTokens)
	}
	if first.ToolTokens != second.ToolTokens {
		t.Fatalf("tool tokens mismatch: %d vs %d", first.ToolTokens, second.ToolTokens)
	}
	if first.HistoryTokens != second.HistoryTokens {
		t.Fatalf("history tokens mismatch: %d vs %d", first.HistoryTokens, second.HistoryTokens)
	}
	if first.ToolResultTokens != second.ToolResultTokens {
		t.Fatalf("tool result tokens mismatch: %d vs %d", first.ToolResultTokens, second.ToolResultTokens)
	}
	if first.OverheadTokens != second.OverheadTokens {
		t.Fatalf("overhead tokens mismatch: %d vs %d", first.OverheadTokens, second.OverheadTokens)
	}
	if first.EstimatedCalls != second.EstimatedCalls {
		t.Fatalf("estimated calls mismatch: %d vs %d", first.EstimatedCalls, second.EstimatedCalls)
	}
	if first.ReportedCalls != second.ReportedCalls {
		t.Fatalf("reported calls mismatch: %d vs %d", first.ReportedCalls, second.ReportedCalls)
	}
	if !reflect.DeepEqual(first.AuxByCategory, second.AuxByCategory) {
		t.Fatalf("aux by category mismatch: %v vs %v", first.AuxByCategory, second.AuxByCategory)
	}
	// Compare Initial and TotalDetail breakdowns
	if !reflect.DeepEqual(first.Initial, second.Initial) {
		t.Fatalf("initial breakdown mismatch:\nfirst: %+v\nsecond: %+v", first.Initial, second.Initial)
	}
	if !reflect.DeepEqual(first.TotalDetail, second.TotalDetail) {
		t.Fatalf("total breakdown mismatch:\nfirst: %+v\nsecond: %+v", first.TotalDetail, second.TotalDetail)
	}
}

func TestRepeatedReadElisionIsTriggered(t *testing.T) {
	var scenario Scenario
	for _, candidate := range Workloads() {
		if candidate.Name == "repeated_reads" {
			scenario = candidate
			break
		}
	}
	if scenario.Name == "" {
		t.Fatal("repeated_reads workload is missing")
	}
	result := RunScenario(t, scenario)
	if result.MainRounds != 4 || result.ToolCalls != 3 {
		t.Fatalf("repeated-read replay did not complete: rounds=%d tools=%d", result.MainRounds, result.ToolCalls)
	}
	if result.ToolResultTokens <= 0 {
		t.Fatalf("repeated-read tool results were not measured: %+v", result)
	}
}

func TestBasicCompactionIsTriggered(t *testing.T) {
	var scenario Scenario
	for _, candidate := range Workloads() {
		if candidate.Name == "context_compaction" {
			scenario = candidate
			break
		}
	}
	if scenario.Name == "" {
		t.Fatal("context_compaction workload is missing")
	}
	result := RunScenario(t, scenario)
	if result.AuxByCategory["compaction"] != 1 {
		t.Fatalf("expected one basic compaction call, got %+v", result.AuxByCategory)
	}
}

func TestTokenBenchmarkReportedUsageIsPreserved(t *testing.T) {
	scenario := Workloads()[0]
	scenario.ReportUsage = true
	result := RunScenario(t, scenario)
	if result.ReportedCalls == 0 || result.InputTokens != 1000 || result.CachedTokens != 400 {
		t.Fatalf("provider-reported usage was not preserved: %+v", result)
	}
}

func TestAuxiliaryPermissionClassificationAccounting(t *testing.T) {
	counter := tokens.New()
	tracker, err := usage.NewTracker(nil)
	if err != nil {
		t.Fatal(err)
	}
	tracker.SetSession("bench")
	provider := NewScriptProvider(counter, []Step{{Text: "ALLOW"}}, false)
	classifier := &permissions.ModelClassifier{
		Provider: &usage.Provider{Inner: provider, Tracker: tracker, Counter: counter, Category: "permission"},
		Model:    "mock",
	}
	arguments, _ := json.Marshal(map[string]any{"path": "sample.go"})
	allowed, err := classifier.Safe(context.Background(), agent.PermissionRequest{ToolName: "read_file", Arguments: arguments})
	if err != nil || !allowed {
		t.Fatalf("classifier = %v, %v", allowed, err)
	}
	snapshot := tracker.Snapshot(time.Now()).Session
	if snapshot.InternalCalls["permission"] != 1 || snapshot.Calls != 1 || snapshot.InputTokens == 0 {
		t.Fatalf("permission auxiliary usage not accounted: %+v", snapshot)
	}
}

func TestProfileOutputJSON(t *testing.T) {
	// Verify that ProfileOutput JSON marshaling works and contains expected fields
	result := RunScenario(t, Workloads()[0])
	config := ProfileConfiguration{
		SourceCommit:          "e9db08d21a516c680325034a409d0b4527b905d3",
		SourceBranch:          "v0.6.0-efficiency",
		Model:                 "mock",
		ContextWindow:         result.MainRounds,
		CompactAt:             0,
		Tokenizer:             "cl100k_base",
		TokenizerVersion:      "1.0",
		ToolsRegistered:       nil,
		SkillsInstalled:       0,
		SubagentProfiles:      1,
		MCPIntegrations:       0,
		ProviderReportedUsage: false,
	}
	output := ProfileOutputFromResult(result, config)

	// Verify the output structure
	if output.Workload != result.Workload {
		t.Fatalf("workload name mismatch: %s vs %s", output.Workload, result.Workload)
	}
	if output.Tokens.InputTotal != result.InputTokens {
		t.Fatalf("input total mismatch: %d vs %d", output.Tokens.InputTotal, result.InputTokens)
	}
	if output.Tokens.OutputTotal != result.OutputTokens {
		t.Fatalf("output total mismatch: %d vs %d", output.Tokens.OutputTotal, result.OutputTokens)
	}
	if output.Requests.TotalMain != result.MainRounds {
		t.Fatalf("main rounds mismatch: %d vs %d", output.Requests.TotalMain, result.MainRounds)
	}

	// Verify JSON marshaling
	data, err := json.MarshalIndent(output, "", "  ")
	if err != nil {
		t.Fatalf("JSON marshaling failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("JSON output is empty")
	}

	// Verify that no raw prompt content is present
	jsonStr := string(data)
	if strings.Contains(jsonStr, "You are FeatherAgent") {
		t.Fatal("JSON output contains raw prompt content")
	}
	if strings.Contains(jsonStr, "Prefer plain language") {
		t.Fatal("JSON output contains raw soul prompt content")
	}

	// Verify reproducibility by marshaling again and comparing
	data2, err := json.MarshalIndent(output, "", "  ")
	if err != nil {
		t.Fatalf("JSON marshaling failed on second attempt: %v", err)
	}
	if string(data) != string(data2) {
		t.Fatal("JSON output is not reproducible")
	}
}

func TestRequestComponentReconciliation(t *testing.T) {
	// Verify that request-component totals reconcile without double-counting
	// Run workloads and check that total = sum of components
	for i := 0; i < 3; i++ {
		result := RunScenario(t, Workloads()[i])

		// Verify that the InitialDetail (first request) reconciles
		if result.InitialDetail.Total > 0 {
			// Total should = SystemPrompt + ToolSchemas + History + ToolResults + FramingOverhead
			// But ToolCallArguments is subtracted from Overhead to get FramingOverhead
			// So Total = SystemPrompt + ToolSchemas + History + ToolResults + FramingOverhead + ToolCallArguments
			initialTotal := result.InitialDetail.SystemPrompt + result.InitialDetail.ToolSchemas + result.InitialDetail.History + result.InitialDetail.ToolResults + result.InitialDetail.FramingOverhead + result.InitialDetail.ToolCallArguments
			if initialTotal != result.InitialDetail.Total {
				t.Fatalf("Initial request: total mismatch - calculated=%d, reported=%d (sysprompt=%d, schemas=%d, history=%d, results=%d, framing=%d, toolargs=%d)",
					initialTotal, result.InitialDetail.Total,
					result.InitialDetail.SystemPrompt, result.InitialDetail.ToolSchemas,
					result.InitialDetail.History, result.InitialDetail.ToolResults,
					result.InitialDetail.FramingOverhead, result.InitialDetail.ToolCallArguments)
			}
		}

		// Verify that the TotalDetail (all requests combined) reconciles
		if result.TotalDetail.Total > 0 {
			totalComponentSum := result.TotalDetail.SystemPrompt + result.TotalDetail.ToolSchemas + result.TotalDetail.History + result.TotalDetail.ToolResults + result.TotalDetail.FramingOverhead + result.TotalDetail.ToolCallArguments
			if totalComponentSum != result.TotalDetail.Total {
				t.Fatalf("TotalDetail reconciliation failure: total=%d, sum of components=%d (sysprompt=%d, schemas=%d, history=%d, results=%d, framing=%d, toolargs=%d)",
					result.TotalDetail.Total, totalComponentSum,
					result.TotalDetail.SystemPrompt, result.TotalDetail.ToolSchemas,
					result.TotalDetail.History, result.TotalDetail.ToolResults,
					result.TotalDetail.FramingOverhead, result.TotalDetail.ToolCallArguments)
			}
		}
	}
}

// TestGenerateProfiles generates JSON profile files for all workloads.
// Usage: go test -run=TestGenerateProfiles ./internal/benchmark/... -v
//
// By default, this test is skipped to avoid overwriting frozen baseline artifacts.
// Run with GO_TEST_GENERATE_PROFILES=1 environment variable to generate profiles.
func TestGenerateProfiles(t *testing.T) {
	// Skip by default to avoid overwriting frozen baseline artifacts
	generate := os.Getenv("GO_TEST_GENERATE_PROFILES") == "1"
	if !generate {
		t.Skip("skipping profile generation (set GO_TEST_GENERATE_PROFILES=1 to generate)")
	}

	if os.Getenv("FEATHERAGENT_BENCHMARK_UNSAFE_LEGACY_OUTPUT") != "1" {
		t.Fatal("legacy profile generator disabled; use comparison CLI with a new explicit output directory")
	}

	// Determine output directory or use the legacy default only when opted in.
	outputDir := "profile_output"
	for _, arg := range os.Args {
		if strings.HasPrefix(arg, "-ppath=") {
			outputDir = strings.TrimPrefix(arg, "-ppath=")
		}
	}
	// Make absolute path
	if !filepath.IsAbs(outputDir) {
		outputDir, _ = filepath.Abs(outputDir)
	}

	cfg := ProfileConfiguration{
		SourceCommit:          "e9db08d21a516c680325034a409d0b4527b905d3",
		SourceBranch:          "v0.6.0-efficiency",
		Model:                 "mock",
		ContextWindow:         128000,
		CompactAt:             0,
		Tokenizer:             "cl100k_base",
		TokenizerVersion:      "1.0",
		ToolsRegistered:       nil,
		SkillsInstalled:       0,
		SubagentProfiles:      1,
		MCPIntegrations:       0,
		ProviderReportedUsage: false,
	}

	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		t.Fatalf("failed to create output directory: %v", err)
	}

	workloads := Workloads()
	fmt.Printf("Generating profiles for %d workloads...\n", len(workloads))

	for _, scenario := range workloads {
		result := RunScenario(t, scenario)
		// Update configuration based on workload
		cfg := cfg
		if scenario.Name == "large_skill_index" {
			cfg.SkillsInstalled = 20
		} else if scenario.Name == "many_subagent_delegates" {
			cfg.SubagentProfiles = 9
		} else if strings.Contains(scenario.Name, "subagent") {
			cfg.SubagentProfiles = 1
		}
		output := ProfileOutputFromResult(result, cfg)

		path := filepath.Join(outputDir, strings.ReplaceAll(result.Workload, " ", "_")+".json")
		data, err := json.MarshalIndent(output, "", "  ")
		if err != nil {
			t.Fatalf("error marshaling %s: %v", scenario.Name, err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatalf("error writing %s: %v", path, err)
		}
		fmt.Printf("  wrote %s\n", path)
	}

	fmt.Println("Done.")
}
