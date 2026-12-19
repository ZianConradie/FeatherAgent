package benchmark

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func comparisonFixture(name string, input, output int) ComparisonProfile {
	return ComparisonProfile{ProfileOutput: ProfileOutput{
		Workload:      name,
		Configuration: ProfileConfiguration{SourceCommit: "rev", Tokenizer: "cl100k_base", TokenizerVersion: "1.0"},
		Tokens:        TokenProfile{InputTotal: input, OutputTotal: output},
	}}
}

func writeComparisonFixture(t *testing.T, dir, name string, profile ComparisonProfile) {
	t.Helper()
	data, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDeltaUnknownZeroAndPercent(t *testing.T) {
	zero := deltaInt(0, true, 4, true)
	if zero.Status != "measured" || zero.Absolute == nil || *zero.Absolute != 4 || zero.Percent != nil {
		t.Fatalf("zero-baseline delta: %+v", zero)
	}
	unknown := deltaInt(0, false, 0, true)
	if unknown.Status != "unknown" || unknown.Absolute != nil {
		t.Fatalf("unknown collapsed to zero: %+v", unknown)
	}
	negative := deltaInt(10, true, 8, true)
	if negative.Percent == nil || *negative.Percent != -20 {
		t.Fatalf("percent delta: %+v", negative)
	}
}

func TestLoadComparisonPairsAndMarksLegacyUnverified(t *testing.T) {
	base, current := t.TempDir(), t.TempDir()
	b, c := comparisonFixture("same", 10, 3), comparisonFixture("same", 13, 4)
	b.WorkloadID, c.WorkloadID = "same", "same"
	c.WorkloadDigest = "same-def"
	c.HarnessVersion = "h1"
	writeComparisonFixture(t, base, "same", b)
	writeComparisonFixture(t, current, "same", c)
	writeComparisonFixture(t, base, "unpaired", comparisonFixture("unpaired", 8, 1))
	r, err := LoadComparison(base, current)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Comparisons) != 1 {
		t.Fatalf("rows=%d", len(r.Comparisons))
	}
	row := r.Comparisons[0]
	if row.Pairable || row.Reason != "workload equivalence unverified: digest unavailable" || row.Input.Status != "not_comparable" {
		t.Fatalf("legacy pair accepted without proof: %+v", row)
	}
	b.WorkloadDigest = "same-def"
	writeComparisonFixture(t, base, "same", b)
	r, err = LoadComparison(base, current)
	if err != nil {
		t.Fatal(err)
	}
	row = r.Comparisons[0]
	if !row.Pairable || *row.Input.Absolute != 3 || *row.Input.Percent != 30 || *row.Output.Absolute != 1 {
		t.Fatalf("row=%+v", row)
	}
	if row.Cache.Status != "unknown" || row.CostUSD.Status != "unknown" {
		t.Fatalf("unknowns lost: %+v", row)
	}
	c.WorkloadDigest = "different-def"
	writeComparisonFixture(t, current, "same", c)
	r, err = LoadComparison(base, current)
	if err != nil {
		t.Fatal(err)
	}
	if r.Comparisons[0].Pairable {
		t.Fatal("different workload definitions paired")
	}
	c.WorkloadDigest = b.WorkloadDigest
	c.Configuration.Tokenizer = "other"
	writeComparisonFixture(t, current, "same", c)
	r, err = LoadComparison(base, current)
	if err != nil {
		t.Fatal(err)
	}
	if r.Comparisons[0].Pairable || r.Comparisons[0].Input.Status != "not_comparable" {
		t.Fatal("tokenizer mismatch was treated as comparable")
	}
}

func TestReportDeterministicAndSafeOutput(t *testing.T) {
	base, current := t.TempDir(), t.TempDir()
	b, c := comparisonFixture("same", 10, 3), comparisonFixture("same", 12, 3)
	b.WorkloadID, c.WorkloadID = "same", "same"
	b.WorkloadDigest, c.WorkloadDigest = "same-def", "same-def"
	c.HarnessVersion = "h1"
	writeComparisonFixture(t, base, "same", b)
	writeComparisonFixture(t, current, "same", c)
	r, err := LoadComparison(base, current)
	if err != nil {
		t.Fatal(err)
	}
	one, two := RenderComparisonMarkdown(r), RenderComparisonMarkdown(r)
	if one != two || !strings.Contains(one, "+2") || !strings.Contains(one, "+20.0%") {
		t.Fatalf("unstable report or missing delta:\n%s", one)
	}
	if err := GenerateCurrentProfiles(""); err == nil {
		t.Fatal("accepted empty output path")
	}
	if err := GenerateCurrentProfiles("relative"); err == nil {
		t.Fatal("accepted relative output path")
	}
	reportPath := filepath.Join(t.TempDir(), "report.md")
	if err := WriteComparisonReport(ComparisonOptions{BaselineDir: base, CurrentDir: current, ReportPath: reportPath}); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteComparisonReport(ComparisonOptions{BaselineDir: base, CurrentDir: current, ReportPath: reportPath}); err == nil {
		t.Fatal("overwrote existing report")
	}
	after, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(original) != string(after) {
		t.Fatal("existing report changed")
	}
	existing := t.TempDir()
	if err := GenerateCurrentProfiles(existing); err == nil {
		t.Fatal("accepted existing output")
	}
	if _, err := os.Stat(filepath.Join(existing, "simple_question.json")); !os.IsNotExist(err) {
		t.Fatalf("existing directory changed: %v", err)
	}
}

func TestComparisonDoesNotModifyBaseline(t *testing.T) {
	base, current := t.TempDir(), t.TempDir()
	writeComparisonFixture(t, base, "same", comparisonFixture("same", 10, 3))
	writeComparisonFixture(t, current, "same", comparisonFixture("same", 12, 3))
	before, err := os.ReadFile(filepath.Join(base, "same.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LoadComparison(base, current); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(filepath.Join(base, "same.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("baseline modified")
	}
}
