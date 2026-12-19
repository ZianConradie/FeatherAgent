package benchmark

import (
	"os"
	"testing"
)

func TestCollectCurrentProfiles(t *testing.T) {
	outputDir := os.Getenv("FEATHERAGENT_BENCHMARK_COLLECT_DIR")
	if outputDir == "" {
		t.Skip("collector-only test")
	}
	revision, dirty, branch, err := gitProvenance()
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range Workloads() {
		result := RunScenario(t, scenario)
		if err := writeCollectedProfile(outputDir, scenario, result, revision, branch, dirty); err != nil {
			t.Fatal(err)
		}
	}
}

func TestGenerateCurrentProfilesRejectsExisting(t *testing.T) {
	if err := GenerateCurrentProfiles(t.TempDir()); err == nil {
		t.Fatal("existing output directory accepted")
	}
}
