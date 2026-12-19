package benchmark

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

const defaultBaselineDir = "baselines/v0.5.0"

// ComparisonProfile adds collection provenance and workload identity to a profile.
type ComparisonProfile struct {
	ProfileOutput
	HarnessVersion string `json:"harness_version"`
	WorkloadID     string `json:"workload_id"`
	WorkloadDigest string `json:"workload_digest"`
	SourceDirty    bool   `json:"source_dirty"`
}

type ComparisonOptions struct {
	BaselineDir string
	CurrentDir  string
	ReportPath  string
}

type MetricDelta struct {
	Baseline *int     `json:"baseline,omitempty"`
	Current  *int     `json:"current,omitempty"`
	Absolute *int     `json:"absolute,omitempty"`
	Percent  *float64 `json:"percent,omitempty"`
	Status   string   `json:"status"`
}

type WorkloadComparison struct {
	Workload string      `json:"workload"`
	Pairable bool        `json:"pairable"`
	Reason   string      `json:"reason,omitempty"`
	Input    MetricDelta `json:"input_tokens"`
	Output   MetricDelta `json:"output_tokens"`
	Cache    MetricDelta `json:"cached_input_tokens"`
	CostUSD  MetricDelta `json:"cost_usd_micros"`
}

type ComparisonReport struct {
	BaselineRevision string               `json:"baseline_revision"`
	CurrentRevision  string               `json:"current_revision"`
	HarnessVersion   string               `json:"harness_version"`
	Tokenizer        string               `json:"tokenizer"`
	TokenizerVersion string               `json:"tokenizer_version"`
	Comparisons      []WorkloadComparison `json:"comparisons"`
}

func gitProvenance() (revision string, dirty bool, branch string, err error) {
	for _, pair := range []struct {
		args []string
		dst  *string
	}{{[]string{"rev-parse", "HEAD"}, &revision}, {[]string{"branch", "--show-current"}, &branch}} {
		out, e := exec.Command("git", pair.args...).Output()
		if e != nil {
			return "", false, "", e
		}
		*pair.dst = strings.TrimSpace(string(out))
	}
	out, e := exec.Command("git", "status", "--porcelain").Output()
	if e != nil {
		return "", false, "", e
	}
	dirty = len(bytes.TrimSpace(out)) != 0
	return
}

func hashBytes(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func LoadComparison(baselineDir, currentDir string) (ComparisonReport, error) {
	baseline, err := loadProfiles(filepath.Clean(baselineDir))
	if err != nil {
		return ComparisonReport{}, err
	}
	current, err := loadProfiles(filepath.Clean(currentDir))
	if err != nil {
		return ComparisonReport{}, err
	}
	if len(baseline) == 0 || len(current) == 0 {
		return ComparisonReport{}, errors.New("baseline and current profiles must be non-empty")
	}
	bn := sortedProfileNames(baseline)
	cn := sortedProfileNames(current)
	bf, cf := baseline[bn[0]], current[cn[0]]
	for _, p := range baseline {
		if p.Configuration.SourceCommit != bf.Configuration.SourceCommit || p.Configuration.Tokenizer != bf.Configuration.Tokenizer || p.Configuration.TokenizerVersion != bf.Configuration.TokenizerVersion {
			return ComparisonReport{}, errors.New("baseline profiles have inconsistent revision or tokenizer metadata")
		}
	}
	for _, p := range current {
		if p.Configuration.SourceCommit != cf.Configuration.SourceCommit || p.HarnessVersion != cf.HarnessVersion || p.Configuration.Tokenizer != cf.Configuration.Tokenizer || p.Configuration.TokenizerVersion != cf.Configuration.TokenizerVersion {
			return ComparisonReport{}, errors.New("current profiles have inconsistent revision, harness, or tokenizer metadata")
		}
	}
	report := ComparisonReport{BaselineRevision: bf.Configuration.SourceCommit, CurrentRevision: cf.Configuration.SourceCommit, HarnessVersion: cf.HarnessVersion, Tokenizer: cf.Configuration.Tokenizer, TokenizerVersion: cf.Configuration.TokenizerVersion}
	for name, b := range baseline {
		c, ok := current[name]
		if !ok {
			continue
		}
		row := WorkloadComparison{Workload: name}
		switch {
		case b.Workload != name || c.Workload != name || c.WorkloadID != name:
			row.Reason = "workload identity mismatch"
		case b.WorkloadDigest == "" || c.WorkloadDigest == "":
			row.Reason = "workload equivalence unverified: digest unavailable"
		case b.WorkloadDigest != c.WorkloadDigest:
			row.Reason = "workload definitions differ"
		case b.Configuration.Tokenizer != c.Configuration.Tokenizer || b.Configuration.TokenizerVersion != c.Configuration.TokenizerVersion:
			row.Reason = "tokenizer differs"
		default:
			row.Pairable = true
		}
		if row.Pairable {
			row.Input = deltaInt(b.Tokens.InputTotal, true, c.Tokens.InputTotal, true)
			row.Output = deltaInt(b.Tokens.OutputTotal, true, c.Tokens.OutputTotal, true)
			row.Cache = deltaInt(b.Tokens.InputCached, b.Tokens.CachedKnown, c.Tokens.InputCached, c.Tokens.CachedKnown)
			if b.Cost.CostKnown && b.Cost.EstimatedUSD != nil && c.Cost.CostKnown && c.Cost.EstimatedUSD != nil {
				row.CostUSD = deltaInt(int(math.Round(*b.Cost.EstimatedUSD*1e6)), true, int(math.Round(*c.Cost.EstimatedUSD*1e6)), true)
			} else {
				row.CostUSD = MetricDelta{Status: "unknown"}
			}
		} else {
			row.Input, row.Output, row.Cache, row.CostUSD = MetricDelta{Status: "not_comparable"}, MetricDelta{Status: "not_comparable"}, MetricDelta{Status: "not_comparable"}, MetricDelta{Status: "not_comparable"}
		}
		report.Comparisons = append(report.Comparisons, row)
	}
	sort.Slice(report.Comparisons, func(i, j int) bool { return report.Comparisons[i].Workload < report.Comparisons[j].Workload })
	return report, nil
}

func loadProfiles(dir string) (map[string]ComparisonProfile, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := map[string]ComparisonProfile{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var p ComparisonProfile
		if err = json.Unmarshal(data, &p); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if p.Workload == "" || p.Workload != strings.TrimSuffix(entry.Name(), ".json") {
			return nil, fmt.Errorf("%s: workload does not match filename", path)
		}
		out[p.Workload] = p
	}
	return out, nil
}
func sortedProfileNames(profiles map[string]ComparisonProfile) []string {
	names := make([]string, 0, len(profiles))
	for name := range profiles {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
func deltaInt(b int, bk bool, c int, ck bool) MetricDelta {
	if !bk || !ck {
		return MetricDelta{Status: "unknown"}
	}
	d := c - b
	bp, cp := b, c
	dp := d
	out := MetricDelta{Baseline: &bp, Current: &cp, Absolute: &dp, Status: "measured"}
	if b != 0 {
		v := 100 * float64(d) / float64(b)
		out.Percent = &v
	}
	return out
}
func RenderComparisonMarkdown(r ComparisonReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Comparative efficiency benchmark\n\nBaseline revision: `%s`  \nCurrent revision: `%s`  \nHarness: `%s`  \nTokenizer: `%s` %s\n\n", r.BaselineRevision, r.CurrentRevision, r.HarnessVersion, r.Tokenizer, r.TokenizerVersion)
	b.WriteString("Profiles use local tokenizer estimates and scripted provider responses. Same-name workload IDs do not establish historical fixture or implementation equivalence; rows without matching workload digests are explicitly unverified and have no metric deltas. Unknown values remain unknown.\n\n")
	b.WriteString("| Workload | Comparable | Input baseline → current | Δ | Δ % | Output baseline → current | Cache Δ | Cost Δ (USD micros) |\n|---|---|---:|---:|---:|---:|---:|---:|\n")
	for _, x := range r.Comparisons {
		fmt.Fprintf(&b, "| `%s` | %t (%s) | %s | %s | %s | %s | %s | %s |\n", x.Workload, x.Pairable, x.Reason, formatPair(x.Input), formatInt(x.Input.Absolute), formatFloat(x.Input.Percent), formatPair(x.Output), formatInt(x.Cache.Absolute), formatInt(x.CostUSD.Absolute))
	}
	return b.String()
}
func formatPair(m MetricDelta) string {
	if m.Status != "measured" {
		return m.Status
	}
	return fmt.Sprintf("%d → %d", *m.Baseline, *m.Current)
}
func formatInt(p *int) string {
	if p == nil {
		return "unknown"
	}
	return fmt.Sprintf("%+d", *p)
}
func formatFloat(p *float64) string {
	if p == nil {
		return "unknown"
	}
	return fmt.Sprintf("%+.1f%%", *p)
}

func WriteComparisonReport(opts ComparisonOptions) error {
	if opts.BaselineDir == "" {
		opts.BaselineDir = defaultBaselineDir
	}
	if opts.CurrentDir == "" || opts.ReportPath == "" {
		return errors.New("current profile directory and report path are required")
	}
	r, err := LoadComparison(opts.BaselineDir, opts.CurrentDir)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(opts.ReportPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(RenderComparisonMarkdown(r))
	return err
}
