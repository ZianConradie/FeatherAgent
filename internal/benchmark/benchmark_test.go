package benchmark

import (
	"context"
	"encoding/json"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/permissions"
	"github.com/featheragent/featheragent/internal/tokens"
	"github.com/featheragent/featheragent/internal/usage"
)

func TestTokenBenchmarkWorkloads(t *testing.T) {
	for _, scenario := range Workloads() {
		scenario := scenario
		t.Run(scenario.Name, func(t *testing.T) {
			result := RunScenario(t, scenario)
			t.Log(FormatResult(result))
			if result.InputTokens <= 0 || result.MainRounds <= 0 || result.UncachedTokens != result.InputTokens {
				t.Fatalf("incomplete measurement: %+v", result)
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

func TestInitialContextOverheadStaysWithinBudget(t *testing.T) {
	overhead := Survey(t)
	// The standard registry has 15 tools. Keep the static request prefix from
	// regressing after the token-efficiency pass; raise deliberately only with
	// a measured reason.
	if overhead.ToolSchemas > 1150 {
		t.Fatalf("tool schemas grew to %d tokens (budget 1150)", overhead.ToolSchemas)
	}
	if overhead.TotalPrompt > 200 {
		t.Fatalf("prompt overhead grew to %d tokens (budget 200)", overhead.TotalPrompt)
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

func TestTokenBenchmarkIsDeterministic(t *testing.T) {
	scenario := Workloads()[1] // read_source_file
	first := RunScenario(t, scenario)
	second := RunScenario(t, scenario)
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("non-deterministic benchmark:\nfirst  = %+v\nsecond = %+v", first, second)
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
