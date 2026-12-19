package benchmark

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// GenerateCurrentProfiles executes workloads in a real Go test harness process.
func GenerateCurrentProfiles(outputDir string) error {
	if outputDir == "" || !filepath.IsAbs(outputDir) {
		return fmt.Errorf("profile output directory must be an explicit absolute path")
	}
	if err := os.Mkdir(outputDir, 0o755); err != nil {
		return fmt.Errorf("create fresh profile directory: %w", err)
	}
	cmd := exec.Command("go", "test", "-p", "1", "./internal/benchmark", "-run", "^TestCollectCurrentProfiles$", "-count=1")
	cmd.Env = append(os.Environ(), "FEATHERAGENT_BENCHMARK_COLLECT_DIR="+outputDir)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		_ = os.RemoveAll(outputDir)
		return fmt.Errorf("run profile collector: %w", err)
	}
	return nil
}

func marshalWorkloadDefinition(scenario Scenario) ([]byte, error) {
	// Include the workload declarations and harness source so callback behavior
	// is covered too; frozen profiles without this digest remain unverified.
	definition, err := json.Marshal(struct {
		Name          string
		Input         string
		Steps         []Step
		ChildSteps    []Step
		History       any
		ReportUsage   bool
		ContextWindow int
		CompactAt     float64
		KeepRecent    int
		MCPDefs       any
	}{scenario.Name, scenario.Input, scenario.Steps, scenario.ChildSteps, scenario.History,
		scenario.ReportUsage, scenario.ContextWindow, scenario.CompactAt, scenario.KeepRecent, scenario.MCPDefs})
	if err != nil {
		return nil, err
	}
	for _, path := range []string{"workloads.go", "benchmark.go"} {
		source, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		definition = append(definition, source...)
	}
	return definition, nil
}

func writeCollectedProfile(outputDir string, scenario Scenario, result Result, revision, branch string, dirty bool) error {
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return err
	}
	if scenario.Name == "" || filepath.Base(scenario.Name) != scenario.Name {
		return fmt.Errorf("invalid workload name %q", scenario.Name)
	}
	if result.Workload != scenario.Name {
		return fmt.Errorf("workload result %q does not match scenario %q", result.Workload, scenario.Name)
	}
	if revision == "" || branch == "" {
		return fmt.Errorf("collector provenance is incomplete")
	}
	if _, err := os.Stat(filepath.Join(outputDir, scenario.Name+".json")); err == nil {
		return fmt.Errorf("profile already exists for workload %q", scenario.Name)
	} else if !os.IsNotExist(err) {
		return err
	}
	config := ProfileConfiguration{SourceCommit: revision, SourceBranch: branch, Model: "mock", ContextWindow: 128000, Tokenizer: "cl100k_base", TokenizerVersion: "1.0", ProviderReportedUsage: false}
	profile := ProfileOutputFromResult(result, config)
	profile.Timestamp = time.Time{}
	profile.Latency = LatencyMetrics{}
	profile.Memory = MemoryMetrics{}
	profile.Accuracy = AccuracyProfile{}
	profile.Archive = nil
	definition, err := marshalWorkloadDefinition(scenario)
	if err != nil {
		return err
	}
	wrapped := ComparisonProfile{ProfileOutput: profile, HarnessVersion: "featheragent-benchmark-v1", WorkloadID: scenario.Name, WorkloadDigest: hashBytes(definition), SourceDirty: dirty}
	data, err := json.MarshalIndent(wrapped, "", "  ")
	if err != nil {
		return err
	}
	file, err := os.OpenFile(filepath.Join(outputDir, scenario.Name+".json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}
