package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/featheragent/featheragent/internal/benchmark"
)

func main() {
	var baseline, current, report string
	flag.StringVar(&baseline, "baseline", "internal/benchmark/baselines/v0.5.0", "frozen baseline profile directory")
	flag.StringVar(&current, "current", "", "fresh current profile directory (must not already exist for generation)")
	flag.StringVar(&report, "report", "", "comparative Markdown report output (required; existing files are not overwritten)")
	generate := flag.Bool("generate", false, "generate current profiles before comparing")
	flag.Parse()
	if current == "" || report == "" {
		fmt.Fprintln(os.Stderr, "-current and -report are required")
		os.Exit(2)
	}
	if *generate {
		if err := benchmark.GenerateCurrentProfiles(current); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	if err := benchmark.WriteComparisonReport(benchmark.ComparisonOptions{BaselineDir: baseline, CurrentDir: current, ReportPath: report}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
