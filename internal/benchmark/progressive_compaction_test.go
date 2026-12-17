package benchmark

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProgressiveCompactionComparisonIsDeterministic(t *testing.T) {
	first := RunProgressiveCompactionComparison(t)
	t.Logf("legacy: passes=%d calls=%d input=%d output=%d cost=%.6f quality=%d/%d archived=%v",
		first.Legacy.CompactionPasses, first.Legacy.TotalProviderCalls,
		first.Legacy.InputTokens, first.Legacy.OutputTokens, first.Legacy.EstimatedCostUSD,
		first.Legacy.QualityChecksPassed, first.Legacy.QualityChecksTotal, first.Legacy.ArchivedOriginRecall)
	t.Logf("progressive: passes=%d calls=%d input=%d output=%d cost=%.6f quality=%d/%d archived=%v",
		first.Progressive.CompactionPasses, first.Progressive.TotalProviderCalls,
		first.Progressive.InputTokens, first.Progressive.OutputTokens, first.Progressive.EstimatedCostUSD,
		first.Progressive.QualityChecksPassed, first.Progressive.QualityChecksTotal, first.Progressive.ArchivedOriginRecall)

	if !first.ScriptedSimulation || first.Legacy.CostKnown != true || first.Progressive.CostKnown != true {
		t.Fatalf("comparison metadata invalid: %+v", first)
	}
	if first.Legacy.CompactionPasses == 0 || first.Progressive.CompactionPasses == 0 {
		t.Fatalf("both modes should exercise compaction: legacy=%d progressive=%d", first.Legacy.CompactionPasses, first.Progressive.CompactionPasses)
	}
	if first.Progressive.QualityScore < first.Legacy.QualityScore {
		t.Fatalf("progressive quality %.2f below legacy %.2f: progressive=%+v legacy=%+v",
			first.Progressive.QualityScore, first.Legacy.QualityScore, first.Progressive.Checks, first.Legacy.Checks)
	}
	if first.Progressive.QualityChecksPassed != first.Progressive.QualityChecksTotal {
		t.Fatalf("progressive lost protected context: %+v", first.Progressive.Checks)
	}
	if !first.Progressive.ArchivedOriginRecall || !first.Progressive.FinalContextHasSummary {
		t.Fatalf("progressive did not preserve archive recall and summary: %+v", first.Progressive)
	}
	if first.Progressive.OriginalMessagesMutated || first.Legacy.OriginalMessagesMutated {
		t.Fatal("compaction mutated original benchmark history")
	}
	if !first.Progressive.Checks[len(first.Progressive.Checks)-2].Passed {
		t.Fatal("progressive final recent turn was not preserved")
	}
	second := RunProgressiveCompactionComparison(t)
	if first.Legacy.InputTokens != second.Legacy.InputTokens ||
		first.Progressive.InputTokens != second.Progressive.InputTokens ||
		first.Progressive.EstimatedCostUSD != second.Progressive.EstimatedCostUSD ||
		first.Progressive.QualityChecksPassed != second.Progressive.QualityChecksPassed {
		t.Fatalf("comparison is not deterministic:\nfirst=%+v\nsecond=%+v", first, second)
	}
}

func TestGenerateProgressiveCompactionComparison(t *testing.T) {
	if os.Getenv("GO_TEST_GENERATE_PROFILES") != "1" {
		t.Skip("skipping progressive compaction profile generation (set GO_TEST_GENERATE_PROFILES=1 to generate)")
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
	results := GenerateProgressiveCompactionComparison(t, outputDir)
	if len(results) != len(progressiveComparisonTurns) {
		t.Fatalf("generated comparisons = %d, want %d", len(results), len(progressiveComparisonTurns))
	}
	for _, result := range results {
		t.Logf("%d turns legacy input=%d cost=%.6f quality=%d/%d; progressive input=%d cost=%.6f quality=%d/%d",
			result.Turns,
			result.Legacy.InputTokens, result.Legacy.EstimatedCostUSD, result.Legacy.QualityChecksPassed, result.Legacy.QualityChecksTotal,
			result.Progressive.InputTokens, result.Progressive.EstimatedCostUSD, result.Progressive.QualityChecksPassed, result.Progressive.QualityChecksTotal)
	}
}
