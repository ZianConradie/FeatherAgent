package benchmark

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
)

func qualificationTerminalCommand(windows, unix string) string {
	if runtime.GOOS == "windows" {
		return windows
	}
	return unix
}

const qualificationFileFixture = `package qualification

// Each line is deliberately stable so a single targeted change produces a
// small differential read compared with the complete file page.
func Process(values []int) []int {
	out := make([]int, 0, len(values))
	for _, value := range values {
		if value%2 == 0 {
			out = append(out, value)
		}
	}
	return out
}

func Sum(values []int) int {
	total := 0
	for _, value := range values {
		total += value
	}
	return total
}

var lines = []string{
	"stable source line 001",
	"stable source line 002",
	"stable source line 003",
	"stable source line 004",
	"stable source line 005",
	"stable source line 006",
	"stable source line 007",
	"stable source line 008",
	"stable source line 009",
	"stable source line 010",
	"stable source line 011",
	"stable source line 012",
	"stable source line 013",
	"stable source line 014",
	"stable source line 015",
	"stable source line 016",
	"stable source line 017",
	"stable source line 018",
	"stable source line 019",
	"stable source line 020",
	"stable source line 021",
	"stable source line 022",
	"stable source line 023",
	"stable source line 024",
	"stable source line 025",
	"stable source line 026",
	"stable source line 027",
	"stable source line 028",
	"stable source line 029",
	"stable source line 030",
	"stable source line 031",
	"stable source line 032",
	"stable source line 033",
	"stable source line 034",
	"stable source line 035",
	"stable source line 036",
	"stable source line 037",
	"stable source line 038",
	"stable source line 039",
	"stable source line 040",
	"stable source line 041",
	"stable source line 042",
	"stable source line 043",
	"stable source line 044",
	"stable source line 045",
	"stable source line 046",
	"stable source line 047",
	"stable source line 048",
	"stable source line 049",
	"stable source line 050",
	"stable source line 051",
	"stable source line 052",
	"stable source line 053",
	"stable source line 054",
	"stable source line 055",
	"stable source line 056",
	"stable source line 057",
	"stable source line 058",
	"stable source line 059",
	"stable source line 060",
	"stable source line 061",
	"stable source line 062",
	"stable source line 063",
	"stable source line 064",
	"stable source line 065",
	"stable source line 066",
	"stable source line 067",
	"stable source line 068",
	"stable source line 069",
	"stable source line 070",
	"stable source line 071",
	"stable source line 072",
	"stable source line 073",
	"stable source line 074",
	"stable source line 075",
	"stable source line 076",
	"stable source line 077",
	"stable source line 078",
	"stable source line 079",
	"stable source line 080",
	"stable source line 081",
	"stable source line 082",
	"stable source line 083",
	"stable source line 084",
	"stable source line 085",
	"stable source line 086",
	"stable source line 087",
	"stable source line 088",
	"stable source line 089",
	"stable source line 090",
	"stable source line 091",
	"stable source line 092",
	"stable source line 093",
	"stable source line 094",
	"stable source line 095",
	"stable source line 096",
	"stable source line 097",
	"stable source line 098",
	"stable source line 099",
	"stable source line 100",
	"stable source line 101",
	"stable source line 102",
	"stable source line 103",
	"stable source line 104",
	"stable source line 105",
	"stable source line 106",
	"stable source line 107",
	"stable source line 108",
	"stable source line 109",
	"stable source line 110",
	"stable source line 111",
	"stable source line 112",
	"stable source line 113",
	"stable source line 114",
	"stable source line 115",
	"stable source line 116",
	"stable source line 117",
	"stable source line 118",
	"stable source line 119",
	"stable source line 120",
}
`

// passThroughAssembler simulates the pre-optimization request assembly path so
// baseline measurements use complete raw tool results without archive/adaptive
// model-facing representations.
type passThroughAssembler struct{}

func (passThroughAssembler) AssembleRequest(ctx context.Context, req agent.Request) (agent.Request, error) {
	if err := ctx.Err(); err != nil {
		return agent.Request{}, err
	}
	return req, nil
}

// invalidateBeforeRequestProvider simulates the pre-differential-read behavior
// by dropping read snapshots before the changed-file read executes.
type invalidateBeforeRequestProvider struct {
	inner agent.Provider
	fs    interface{ InvalidateReads() uint64 }
	calls int
}

func (p *invalidateBeforeRequestProvider) Stream(ctx context.Context, req agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.calls++
	if p.calls == 3 && p.fs != nil {
		p.fs.InvalidateReads()
	}
	return p.inner.Stream(ctx, req)
}

// ChangedFileDifferentialReadWorkload reads a file, changes it through the
// terminal (leaving the read snapshot intact), then reads it again to exercise
// the version-aware differential representation.
func ChangedFileDifferentialReadWorkload() Scenario {
	return Scenario{
		Name:  "changed_file_differential_read",
		Input: "Read qualification_file.go, update line 80, and report the change.",
		Steps: []Step{
			{Tool: "read_file", Arguments: raw(map[string]any{"path": "qualification_file.go"})},
			{Tool: "terminal", Arguments: raw(map[string]any{"command": qualificationTerminalCommand(
				`$p = 'qualification_file.go'; $t = [IO.File]::ReadAllText($p); [IO.File]::WriteAllText($p, $t.Replace('stable source line 080', 'stable source line 080 CHANGED'))`,
				"sed -i 's/stable source line 080/stable source line 080 CHANGED/' qualification_file.go",
			)})},
			{Tool: "read_file", Arguments: raw(map[string]any{"path": "qualification_file.go"})},
			{Text: "Line 80 changed; the differential read shows only the affected hunk."},
		},
		Setup: func(t *testing.T, h *Harness) error {
			if err := standardSetup(t, h); err != nil {
				return err
			}
			WriteFile(t, h.Dir, "qualification_file.go", qualificationFileFixture)
			return nil
		},
	}
}

// ChangedFileFullReadBaselineWorkload runs the same steps but invalidates read
// snapshots before the second read, matching the old full-page behavior.
func ChangedFileFullReadBaselineWorkload() Scenario {
	scenario := ChangedFileDifferentialReadWorkload()
	scenario.Name = "changed_file_full_read_baseline"
	scenario.Configure = func(t *testing.T, h *Harness, runtime *agent.Runtime) {
		runtime.Provider = &invalidateBeforeRequestProvider{inner: runtime.Provider, fs: h.FS}
	}
	return scenario
}

func deterministicRecallArchiveID(sessionID string, seq int, callID, toolName string) string {
	sum := sha256.Sum256([]byte(sessionID + "\x00" + fmt.Sprintf("%d", seq) + "\x00" + callID + "\x00" + toolName))
	return "arc-" + hex.EncodeToString(sum[:])[:16]
}

// ModelInitiatedRecallWorkload produces two large terminal outputs, then invokes
// recall search and get to retrieve the archived tail. Using two outputs keeps
// the net-savings signal well above per-platform metadata variance. All recall
// requests and retrieved results are part of the measured token cost.
func ModelInitiatedRecallWorkload() Scenario {
	const name = "model_initiated_recall"
	const sessionID = "benchmark-" + name
	ref := deterministicRecallArchiveID(sessionID, 1, "bench-call-1", "terminal")
	return Scenario{
		Name:  name,
		Input: "Inspect the sequence and recall the archived final range.",
		Steps: []Step{
			{Tool: "terminal", Arguments: raw(map[string]any{"command": qualificationTerminalCommand(
				`[Console]::Out.Write((1..20000 -join [char]10))`,
				"seq 1 20000",
			)})},
			{Tool: "terminal", Arguments: raw(map[string]any{"command": qualificationTerminalCommand(
				`[Console]::Out.Write((20001..40000 -join [char]10))`,
				"seq 20001 40000",
			)})},
			{Tool: "recall", Arguments: raw(map[string]any{"action": "search", "query": "39999", "limit": 5})},
			{Tool: "recall", Arguments: raw(map[string]any{"action": "get", "record_id": ref, "content_offset": 100000, "content_limit": 2000})},
			{Text: "Retrieved the archived final range."},
		},
		Setup: standardSetup,
	}
}

// ModelInitiatedRecallBaselineWorkload measures the old behavior: the complete
// terminal outputs are sent directly, so no recall retrieval is needed.
func ModelInitiatedRecallBaselineWorkload() Scenario {
	return Scenario{
		Name:  "model_initiated_recall_baseline",
		Input: "Inspect the sequence.",
		Steps: []Step{
			{Tool: "terminal", Arguments: raw(map[string]any{"command": qualificationTerminalCommand(
				`[Console]::Out.Write((1..20000 -join [char]10))`,
				"seq 1 20000",
			)})},
			{Tool: "terminal", Arguments: raw(map[string]any{"command": qualificationTerminalCommand(
				`[Console]::Out.Write((20001..40000 -join [char]10))`,
				"seq 20001 40000",
			)})},
			{Text: "Inspected the complete sequence."},
		},
		Setup: standardSetup,
		Configure: func(t *testing.T, h *Harness, runtime *agent.Runtime) {
			runtime.Assembler = passThroughAssembler{}
			runtime.Archive = nil
		},
	}
}

// reducedRecallOnlyWorkload is the compressed terminal result without any
// recall retrieval requests; it isolates retrieval overhead for reporting.
func reducedRecallOnlyWorkload() Scenario {
	scenario := ModelInitiatedRecallWorkload()
	scenario.Name = "model_initiated_recall_reduced_only"
	scenario.Steps = []Step{
		{Tool: "terminal", Arguments: raw(map[string]any{"command": qualificationTerminalCommand(
			`[Console]::Out.Write((1..20000 -join [char]10))`,
			"seq 1 20000",
		)})},
		{Tool: "terminal", Arguments: raw(map[string]any{"command": qualificationTerminalCommand(
			`[Console]::Out.Write((20001..40000 -join [char]10))`,
			"seq 20001 40000",
		)})},
		{Text: "The output was reduced with an archive reference."},
	}
	return scenario
}

// QualificationWorkloads returns the separate qualification scenarios without
// modifying the frozen original eighteen workload fixtures.
func QualificationWorkloads() []Scenario {
	return []Scenario{
		ChangedFileDifferentialReadWorkload(),
		ModelInitiatedRecallWorkload(),
	}
}

// QualificationSavings summarizes optimized versus baseline input tokens for
// one qualification workload. RetrievalCostTokens captures extra request/tool
// result cost caused by model-initiated recall or differential retrieval (zero
// when there is no separate baseline retrieval step).
type QualificationSavings struct {
	Workload            string
	OptimizedTokens     int
	BaselineTokens      int
	RetrievalCostTokens int
	NetSavingsTokens    int
}

// MeasureQualificationSavings runs each optimized qualification workload and
// its baseline counterpart, returning net savings with retrieval costs
// included in the optimized total.
func MeasureQualificationSavings(t *testing.T) []QualificationSavings {
	t.Helper()
	out := make([]QualificationSavings, 0, 2)
	for _, optimized := range QualificationWorkloads() {
		var baseline Scenario
		if optimized.Name == "changed_file_differential_read" {
			baseline = ChangedFileFullReadBaselineWorkload()
		} else {
			baseline = ModelInitiatedRecallBaselineWorkload()
		}
		optResult := RunScenario(t, optimized)
		baseResult := RunScenario(t, baseline)
		retrievalCost := 0
		if optimized.Name == "model_initiated_recall" {
			reduced := RunScenario(t, reducedRecallOnlyWorkload())
			retrievalCost = optResult.InputTokens - reduced.InputTokens
			if retrievalCost < 0 {
				retrievalCost = 0
			}
		}
		out = append(out, QualificationSavings{
			Workload:            optimized.Name,
			OptimizedTokens:     optResult.InputTokens,
			BaselineTokens:      baseResult.InputTokens,
			RetrievalCostTokens: retrievalCost,
			NetSavingsTokens:    baseResult.InputTokens - optResult.InputTokens,
		})
	}
	return out
}

// GenerateQualificationProfiles writes JSON profiles for the qualification
// workloads and their baselines to dir without touching the original eighteen.
func GenerateQualificationProfiles(t *testing.T, dir string) []QualificationSavings {
	t.Helper()
	if err := ensureDir(dir); err != nil {
		t.Fatal(err)
	}
	cfg := ProfileConfiguration{
		SourceCommit:          "e9db08d21a516c680325034a409d0b4527b905d3",
		SourceBranch:          "v0.6.0-efficiency",
		Model:                 "mock",
		ContextWindow:         128000,
		CompactAt:             0,
		Tokenizer:             "cl100k_base",
		TokenizerVersion:      "1.0",
		SubagentProfiles:      1,
		ProviderReportedUsage: false,
	}
	scenarios := []Scenario{
		ChangedFileDifferentialReadWorkload(),
		ChangedFileFullReadBaselineWorkload(),
		ModelInitiatedRecallWorkload(),
		ModelInitiatedRecallBaselineWorkload(),
		reducedRecallOnlyWorkload(),
	}
	for _, scenario := range scenarios {
		result := RunScenario(t, scenario)
		output := ProfileOutputFromResult(result, cfg)
		if err := writeProfileJSON(dir, scenario.Name, output); err != nil {
			t.Fatal(err)
		}
	}
	return MeasureQualificationSavings(t)
}

func ensureDir(dir string) error {
	return os.MkdirAll(dir, 0o755)
}

func writeProfileJSON(dir, name string, output ProfileOutput) error {
	data, err := json.MarshalIndent(output, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, strings.ReplaceAll(name, " ", "_")+".json"), data, 0o644)
}
