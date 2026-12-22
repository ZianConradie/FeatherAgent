package benchmark

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOriginalEighteenWorkloadsPreserved(t *testing.T) {
	workloads := Workloads()
	if len(workloads) != 18 {
		t.Fatalf("original workload count = %d, want 18", len(workloads))
	}
	want := []string{
		"simple_question", "read_source_file", "edit_and_test", "multi_file_bug",
		"large_terminal_output", "repeated_reads", "long_coding_session",
		"subagent_delegation", "context_compaction", "dynamic_mcp_load",
		"extended_long_coding_session", "repeated_compaction_stress",
		"large_skill_index", "verbose_mcp_schemas", "multiple_subagent_delegates",
		"large_mcp_index", "subagent_large_context", "many_subagent_delegates",
	}
	for i, name := range want {
		if workloads[i].Name != name {
			t.Fatalf("workload %d = %q, want %q", i, workloads[i].Name, name)
		}
	}
}

func TestQualificationWorkloadsMeasureNetSavings(t *testing.T) {
	savings := MeasureQualificationSavings(t)
	if len(savings) != 2 {
		t.Fatalf("qualification savings count = %d, want 2", len(savings))
	}
	for _, s := range savings {
		t.Logf("%s optimized=%d baseline=%d retrieval_cost=%d net_savings=%d",
			s.Workload, s.OptimizedTokens, s.BaselineTokens, s.RetrievalCostTokens, s.NetSavingsTokens)
		if s.OptimizedTokens <= 0 || s.BaselineTokens <= 0 {
			t.Fatalf("incomplete qualification tokens: %+v", s)
		}
		if s.NetSavingsTokens <= 0 {
			t.Fatalf("%s has no net token savings: %+v", s.Workload, s)
		}
		if s.Workload == "model_initiated_recall" && s.RetrievalCostTokens <= 0 {
			t.Fatalf("model-initiated recall retrieval cost was not accounted: %+v", s)
		}
	}
}

func TestQualificationMemoryMetricsAreIncremental(t *testing.T) {
	result := RunScenario(t, Workloads()[0])
	m := result.Memory
	if m.FinalAllocBytes < m.InitialAllocBytes {
		t.Fatalf("cumulative allocation counter regressed: initial=%d final=%d", m.InitialAllocBytes, m.FinalAllocBytes)
	}
	if m.TotalAllocBytes != m.FinalAllocBytes-m.InitialAllocBytes {
		t.Fatalf("incremental allocations = %d, want final-initial %d", m.TotalAllocBytes, m.FinalAllocBytes-m.InitialAllocBytes)
	}
	if m.TotalAllocBytes == 0 {
		t.Fatal("incremental allocations were not measured")
	}
	if m.PeakHeapBytes < m.InitialHeapBytes || m.PeakHeapBytes < m.FinalHeapBytes {
		t.Fatalf("peak heap %d below initial/final heap (%d/%d)", m.PeakHeapBytes, m.InitialHeapBytes, m.FinalHeapBytes)
	}
}

func TestQualificationRecallUsesArchiveRetrieval(t *testing.T) {
	scenario := ModelInitiatedRecallWorkload()
	result := RunScenario(t, scenario)
	if result.ToolCalls != 4 {
		t.Fatalf("model_initiated_recall tool calls = %d, want two terminal + search + get", result.ToolCalls)
	}
	if result.ArchiveRecords < 2 {
		t.Fatalf("model_initiated_recall archive records = %d, want archived terminal output", result.ArchiveRecords)
	}
	baseline := RunScenario(t, ModelInitiatedRecallBaselineWorkload())
	if result.InputTokens >= baseline.InputTokens {
		t.Fatalf("recall workload did not save net tokens including retrieval: optimized=%d baseline=%d",
			result.InputTokens, baseline.InputTokens)
	}
}

func TestGenerateQualificationProfiles(t *testing.T) {
	if os.Getenv("GO_TEST_GENERATE_PROFILES") != "1" {
		t.Skip("skipping qualification profile generation (set GO_TEST_GENERATE_PROFILES=1 to generate)")
	}
	outputDir := "profile_output"
	for _, arg := range os.Args {
		if strings.HasPrefix(arg, "-ppath=") {
			outputDir = strings.TrimPrefix(arg, "-ppath=")
		}
	}
	if !filepath.IsAbs(outputDir) {
		outputDir, _ = filepath.Abs(outputDir)
	}
	savings := GenerateQualificationProfiles(t, outputDir)
	for _, s := range savings {
		t.Logf("%s optimized=%d baseline=%d retrieval_cost=%d net_savings=%d",
			s.Workload, s.OptimizedTokens, s.BaselineTokens, s.RetrievalCostTokens, s.NetSavingsTokens)
	}
}
