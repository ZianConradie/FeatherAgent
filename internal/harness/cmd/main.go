// Command harness is the one-command launcher for the temporary interactive
// gateway testing harness.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/featheragent/featheragent/internal/harness"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "harness: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	defaultScenario := os.Getenv("FEATHERAGENT_HARNESS_SCENARIO")
	if defaultScenario == "" {
		defaultScenario = harness.ScenarioDemo
	}
	flags := flag.NewFlagSet("harness", flag.ContinueOnError)
	scenario := flags.String("scenario", defaultScenario, "harness scenario: demo or status-flash")
	flags.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: harness [--scenario demo|status-flash] [ignored positional args]")
		fmt.Fprintln(os.Stderr, "  status-flash runs the slow scripted provider/TUI status scenario without paid API calls")
		flags.PrintDefaults()
	}
	if err := flags.Parse(os.Args[1:]); err != nil {
		return err
	}
	workingDir, err := os.Getwd()
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(workingDir, "go.mod")); err != nil {
		return fmt.Errorf("harness working directory does not look like a Go module: %w", err)
	}
	return harness.RunScenario(workingDir, *scenario)
}
