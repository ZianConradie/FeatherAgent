package benchmark

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCacheEconomicsExpectedMatchesProductionScheduler(t *testing.T) {
	metrics := RunCacheEconomicsScenarios(t)
	if len(metrics) != 11 {
		t.Fatalf("cache economics scenarios = %d, want 11", len(metrics))
	}
	keepaliveSawRefresh := false
	for _, m := range metrics {
		if !m.ScriptedSimulation || !m.ExpectedMatchesActual {
			t.Errorf("%s expected_match=%v scripted=%v", m.Scenario, m.ExpectedMatchesActual, m.ScriptedSimulation)
		}
		if len(m.CumulativeStrategyCostsUSD) != 3 || len(m.ExpectedCumulativeStrategyCostsUSD) != 3 {
			t.Errorf("%s cumulative strategy costs missing: actual=%v expected=%v", m.Scenario, m.CumulativeStrategyCostsUSD, m.ExpectedCumulativeStrategyCostsUSD)
		}
		if m.Scenario == "optional_keepalive" {
			if m.KeepaliveRequests == 0 || m.ExpectedKeepaliveRequests != m.KeepaliveRequests {
				t.Errorf("optional_keepalive did not exercise production scheduler: requests=%d expected=%d", m.KeepaliveRequests, m.ExpectedKeepaliveRequests)
			}
			if m.EstimatedNetKeepaliveSavings <= 0 || m.KeepaliveCostUSD <= 0 {
				t.Errorf("optional_keepalive accounting = %+v", m)
			}
			keepaliveSawRefresh = true
		}
	}
	if !keepaliveSawRefresh {
		t.Fatal("optional_keepalive scenario missing")
	}
}

func TestGenerateCacheEconomicsProfiles(t *testing.T) {
	// Skip by default to avoid overwriting scripted simulation artifacts.
	if os.Getenv("GO_TEST_GENERATE_PROFILES") != "1" {
		t.Skip("skipping cache economics profile generation (set GO_TEST_GENERATE_PROFILES=1 to generate)")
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
	metrics := GenerateCacheEconomicsProfiles(t, outputDir)
	for _, m := range metrics {
		t.Logf("%s scripted_simulation=%v input=%d cached=%d creation=%d uncached=%d cost=%.6f cost_known=%v savings=%.6f savings_known=%v keepalive=%d net_keepalive=%.6f expected_match=%v decision_accuracy=%.1f",
			m.Scenario, m.ScriptedSimulation, m.InputTokens, m.CachedInputTokens, m.CacheCreationTokens, m.UncachedInputTokens,
			m.SimulatedCostUSD, m.CostKnown, m.EstimatedSavingsUSD, m.SavingsKnown, m.KeepaliveRequests, m.EstimatedNetKeepaliveSavings, m.ExpectedMatchesActual, m.DecisionAccuracy)
	}
}
