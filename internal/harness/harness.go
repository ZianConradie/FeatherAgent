// Package harness runs a temporary interactive testing harness for the real
// gateway, HTTP transport and client TUI. It is intentionally isolated from the
// installed FeatherAgent and the normal per-user gateway lifecycle: sessions,
// usage, config and workspace files live in temporary directories and are
// removed on exit.
package harness

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/featheragent/featheragent/internal/harness/gatewayenv"
	"github.com/featheragent/featheragent/internal/harness/scripted"
	"github.com/featheragent/featheragent/internal/tui"
)

const (
	// ScenarioDemo runs the original deterministic mock-provider harness.
	ScenarioDemo = "demo"
	// ScenarioStatusFlash runs the slow-streaming scripted provider scenario
	// reproducing the live-provider status/TUI behaviour without paid calls.
	ScenarioStatusFlash = "status-flash"
)

// Run starts the original deterministic demo harness.
func Run(workingDir string) error {
	return RunScenario(workingDir, ScenarioDemo)
}

// RunScenario starts the temporary harness for scenario. workingDir is the
// project directory checked by the launcher; the status-flash scenario creates
// an isolated temporary workspace, session store, usage store and config home.
func RunScenario(workingDir, scenario string) error {
	if workingDir == "" {
		return errors.New("harness working directory is required")
	}
	scenario = strings.TrimSpace(strings.ToLower(scenario))
	if scenario == "" {
		scenario = ScenarioDemo
	}
	var opts gatewayenv.Options
	switch scenario {
	case ScenarioDemo:
		// Keep the session pointing at the project directory while stores and
		// configuration stay in temporary directories.
		opts.WorkingDir = workingDir
	case ScenarioStatusFlash:
		opts.Respond = scripted.StatusResponder(scripted.StatusOptions{})
		opts.AttachMCP = true
	default:
		return fmt.Errorf("unknown harness scenario %q (available: %s, %s)", scenario, ScenarioDemo, ScenarioStatusFlash)
	}

	env, err := gatewayenv.Start(opts)
	if err != nil {
		return err
	}
	defer env.Close()

	fmt.Fprintf(os.Stderr, "harness: scenario=%s gateway=%s session=%s workspace=%s temp=%s\n",
		scenario, env.URL, env.SessionID, env.Workspace, env.TempDir)
	if scenario == ScenarioStatusFlash {
		fmt.Fprintln(os.Stderr, scripted.ScenarioHelp)
	}

	if err := tui.RunClient(env.NewAPI(), env.SessionID); err != nil {
		if errors.Is(err, context.Canceled) {
			return nil
		}
		if strings.Contains(err.Error(), "could not open a new TTY") || strings.Contains(err.Error(), "/dev/tty") {
			return fmt.Errorf("harness client TUI requires a terminal: %w", err)
		}
		return err
	}
	return env.Close()
}

// URL parses a harness server address into a usable client URL. It is exported
// only so tests can reuse the same parsing behavior as the harness.
func URL(raw string) (*url.URL, error) {
	return url.Parse(raw)
}
