package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/demo"
	"github.com/featheragent/featheragent/internal/deployment"
	"github.com/featheragent/featheragent/internal/desktop"
	"github.com/featheragent/featheragent/internal/runtimebuild"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/tokens"
	"github.com/featheragent/featheragent/internal/tools"
	"github.com/featheragent/featheragent/internal/transport"
	"github.com/featheragent/featheragent/internal/tui"
	"github.com/featheragent/featheragent/internal/usage"
)

const version = "v0.9.0"

var launchTUI = tui.Run
var launchDemoTUI = tui.RunWithPrompt
var launchClientTUI = tui.RunClient
var launchClientTUIWithPrompt = tui.RunClientWithPrompt

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// loadEntryCredentials loads the private credentials.sh file for entry points
// that start or use the gateway. Environment variables still take precedence,
// and commands that never contact a provider (version, setup, gateway status,
// stop) leave the credential store alone.
func loadEntryCredentials(args []string) error {
	if len(args) == 0 {
		return nil
	}
	switch args[0] {
	case "desktop", "--gateway-service", "--gateway-internal":
		return config.LoadCredentials()
	case "gateway":
		if len(args) > 1 && (args[1] == "start" || args[1] == "restart") {
			return config.LoadCredentials()
		}
	}
	return nil
}

func run(args []string, stdout, stderr io.Writer) error {
	// Support `featheragent setup` as a direct subcommand in addition to the
	// --setup flag; flags.Parse would otherwise treat it as a prompt.
	if len(args) > 0 && (args[0] == "--version" || args[0] == "version") {
		if len(args) != 1 {
			return errors.New("version does not accept arguments")
		}
		_, err := fmt.Fprintln(stdout, version)
		return err
	}
	if err := loadEntryCredentials(args); err != nil {
		return err
	}
	if len(args) > 0 && args[0] == "desktop" {
		if len(args) != 1 {
			return errors.New("desktop does not accept arguments")
		}
		return desktop.Run()
	}
	if len(args) > 0 && args[0] == "gateway" {
		return gatewayCommand(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "--gateway-service" {
		return runGatewayForeground()
	}
	if len(args) > 0 && args[0] == "--gateway-internal" {
		fs := flag.NewFlagSet("gateway-internal", flag.ContinueOnError)
		addr := fs.String("listen", "127.0.0.1:0", "")
		token := fs.String("token", "", "")
		if e := fs.Parse(args[1:]); e != nil {
			return e
		}
		return deployment.RunGateway(*addr, *token)
	}
	if len(args) > 0 && args[0] == "setup" {
		if len(args) != 1 {
			return errors.New("setup does not accept arguments")
		}
		return setupEntry(os.Stdin, stdout, stderr)
	}
	flags := flag.NewFlagSet("featheragent", flag.ContinueOnError)
	flags.SetOutput(stderr)
	mock := flags.Bool("mock", false, "run the deterministic local mock runtime")
	live := flags.Bool("live", false, "use the configured OpenAI-compatible provider")
	list := flags.Bool("list-sessions", false, "list saved sessions")
	resumeID := flags.String("resume", "", "resume a saved session by ID")
	tuiMode := flags.Bool("tui", false, "launch the fullscreen terminal interface")
	demoMode := flags.Bool("demo", false, "show the safe, simulated TUI demo")
	headless := flags.Bool("headless", false, "run a single prompt without the TUI")
	setupMode := flags.Bool("setup", false, "interactive configuration wizard")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *setupMode {
		if *mock || *live || *list || *resumeID != "" || *demoMode || *headless {
			return errors.New("--setup cannot be combined with other mode flags")
		}
		return setupEntry(os.Stdin, stdout, stderr)
	}
	// Both the installed launcher and development binaries load the same
	// private file through the safe parser (environment variables still win) so
	// saved keys work with no manual setup. Demo and session listing never talk
	// to a provider, so they do not depend on a readable credential store.
	if !*demoMode && !*list {
		if err := config.LoadCredentials(); err != nil {
			return err
		}
	}
	if *demoMode {
		if *mock || *live || *list || *resumeID != "" {
			return errors.New("--demo cannot be combined with --mock, --live, --list-sessions, or --resume")
		}
		return runDemo(flags.Args())
	}
	if *mock && *live {
		return errors.New("--mock and --live cannot be used together")
	}
	store, err := sessions.DefaultStore()
	if err != nil {
		return err
	}
	if *list {
		items, err := store.List()
		if err != nil {
			return err
		}
		for _, item := range items {
			fmt.Fprintf(stdout, "%s\t%s\t%s\n", item.ID, item.CreatedAt.Format("2006-01-02T15:04:05Z"), item.WorkingDir)
		}
		return nil
	}
	// Default to live mode: with no flags and no prompt, launch the live
	// fullscreen TUI; a bare prompt is a live headless run. Explicit --mock
	// keeps the deterministic runtime, and --headless opts out of this routing.
	if !*mock && !*live && *resumeID == "" && !*headless {
		joined := strings.TrimSpace(strings.Join(flags.Args(), " "))
		if joined == "" {
			*tuiMode = true
			*live = true
		} else {
			*live = true
			*headless = true
		}
	}
	usageStore, err := usage.DefaultStore()
	if err != nil {
		return err
	}
	tracker, err := usage.NewTracker(usageStore)
	if err != nil {
		return err
	}
	counter := tokens.New()
	input := strings.TrimSpace(strings.Join(flags.Args(), " "))
	if *live && *tuiMode {
		if e := config.LoadCredentials(); e != nil {
			return e
		}
		manager, e := deployment.New()
		if e != nil {
			return e
		}
		api, e := connectLocalGateway(manager)
		if e != nil {
			return e
		}
		var session client.Session
		if *resumeID != "" {
			session, e = api.Resume(context.Background(), *resumeID)
		} else {
			dir, _ := resolveArgs(flags.Args())
			if dir == "" {
				dir, e = os.Getwd()
			}
			if e == nil {
				session, e = api.Create(context.Background(), dir)
			}
		}
		if e != nil {
			return e
		}
		if input != "" {
			return launchClientTUIWithPrompt(api, session.ID, input)
		}
		return launchClientTUI(api, session.ID)
	}
	if *resumeID != "" {
		session, err := store.Load(*resumeID)
		if err != nil {
			return err
		}
		if input == "" && !*tuiMode {
			return errors.New("provide a prompt when resuming a session")
		}

		tracker.SetSession(*resumeID)
		runtime, skillManager, clarifications, subagentManager, err := runtimebuild.Build(session.Metadata.WorkingDir, *resumeID, *live, *tuiMode, store, tracker, counter)
		if err != nil {
			return err
		}
		resumed, err := sessions.Resume(store, *resumeID, runtime)
		if err != nil {
			if runtime.Close != nil {
				_ = runtime.Close()
			}
			return err
		}
		resumed.Usage = tracker
		resumed.SideProvider = runtime.SideProvider
		resumed.Skills = skillManager
		resumed.Clarifications = clarifications
		resumed.Subagents = subagentManager
		runtimebuild.BindSubagentPersistence(subagentManager, store, *resumeID)
		if err := attachSessionTools(resumed); err != nil {
			if runtime.Close != nil {
				_ = runtime.Close()
			}
			return err
		}
		if *tuiMode {
			return launchTUI(resumed)
		}
		return execute(stdout, stderr, resumed, input)
	}

	workingDir, input := resolveArgs(flags.Args())
	if workingDir == "" {
		workingDir, err = os.Getwd()
		if err != nil {
			return err
		}
	}
	if *live && input == "" && !*tuiMode {
		return errors.New("provide a prompt for live mode")
	}
	metadata, err := store.Create(workingDir)
	if err != nil {
		return err
	}
	tracker.SetSession(metadata.ID)
	runtime, skillManager, clarifications, subagentManager, err := runtimebuild.Build(workingDir, metadata.ID, *live, *tuiMode, store, tracker, counter)
	if err != nil {
		return err
	}
	runtimeSession := &sessions.Runtime{Agent: runtime, Store: store, Session: metadata, Usage: tracker, SideProvider: runtime.SideProvider, Skills: skillManager, Clarifications: clarifications, Subagents: subagentManager}
	runtimebuild.BindSubagentPersistence(subagentManager, store, metadata.ID)
	if err := attachSessionTools(runtimeSession); err != nil {
		if runtime.Close != nil {
			_ = runtime.Close()
		}
		return err
	}
	if *tuiMode {
		return launchTUI(runtimeSession)
	}
	if input == "" {
		input = "Run the harmless demo tool"
	}
	return execute(stdout, stderr, runtimeSession, input)
}

func runDemo(args []string) error {
	if len(args) != 0 {
		return errors.New("--demo does not accept positional arguments")
	}
	workingDir, err := os.Getwd()
	if err != nil {
		return err
	}
	if resolved, resolveErr := filepath.EvalSymlinks(workingDir); resolveErr == nil {
		workingDir = resolved
	}
	runtime, err := demo.NewRuntime()
	if err != nil {
		return err
	}
	root, err := os.MkdirTemp("", "featheragent-demo-sessions-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	store := sessions.NewStore(root)
	metadata, err := store.Create(workingDir)
	if err != nil {
		return err
	}
	return launchDemoTUI(&sessions.Runtime{Agent: runtime, Store: store, Session: metadata}, demo.Prompt)
}

func resolveArgs(args []string) (workingDir, input string) {
	if len(args) == 0 {
		return "", ""
	}
	candidate, err := filepath.Abs(args[0])
	if err == nil {
		if info, statErr := os.Stat(candidate); statErr == nil && info.IsDir() {
			if resolved, resolveErr := filepath.EvalSymlinks(candidate); resolveErr == nil {
				candidate = resolved
			}
			return candidate, strings.TrimSpace(strings.Join(args[1:], " "))
		}
	}
	return "", strings.TrimSpace(strings.Join(args, " "))
}

func attachSessionTools(runtime *sessions.Runtime) error {
	if runtime == nil || runtime.Agent.Registry == nil {
		return nil
	}
	return runtime.Agent.Registry.Register(&tools.SessionSearchTool{
		Store:          runtime.Store,
		CurrentSession: runtime.Session.ID,
		ProjectDir:     runtime.Session.WorkingDir,
	})
}

func execute(stdout, stderr io.Writer, runtime *sessions.Runtime, input string) error {
	if runtime.Agent.Close != nil {
		defer runtime.Agent.Close()
	}
	events, results := runtime.Run(context.Background(), input)
	for event := range events {
		switch event.Type {
		case agent.EventTextDelta:
			fmt.Fprint(stdout, event.Text)
		case agent.EventToolCompleted:
			fmt.Fprintf(stderr, "[tool %s] %s\n", event.ToolName, event.Output)
		case agent.EventToolFailed, agent.EventFailed:
			fmt.Fprintf(stderr, "[error] %v\n", event.Err)
		}
	}
	result := <-results
	if result.Err != nil {
		return result.Err
	}
	fmt.Fprintln(stdout)
	fmt.Fprintf(stderr, "[session %s]\n", runtime.Session.ID)
	return nil
}

func gatewayCommand(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: featheragent gateway {start|stop|restart|status}")
	}
	manager, e := deployment.New()
	if e != nil {
		return e
	}
	ctx := context.Background()
	switch args[0] {
	case "start":
		i, e := manager.Start(ctx)
		if e != nil {
			return e
		}
		_, e = fmt.Fprintf(stdout, "Gateway running at %s (pid %d)\n", i.URL, i.PID)
		return e
	case "stop":
		return manager.Stop(ctx)
	case "restart":
		i, e := manager.Restart(ctx)
		if e != nil {
			return e
		}
		_, e = fmt.Fprintf(stdout, "Gateway restarted at %s (pid %d)\n", i.URL, i.PID)
		return e
	case "install-service":
		exe, e := os.Executable()
		if e != nil {
			return e
		}
		return deployment.InstallUserService(exe)
	case "uninstall-service":
		return deployment.RemoveUserService()
	case "status":
		s, e := manager.Status()
		if e != nil {
			return e
		}
		if !s.Running {
			_, e = fmt.Fprintln(stdout, "Gateway stopped")
			return e
		}
		_, e = fmt.Fprintf(stdout, "Gateway running at %s (pid %d, since %s)\n", s.URL, s.PID, s.Started.Format(time.RFC3339))
		return e
	default:
		return fmt.Errorf("unknown gateway command %q", args[0])
	}
}

func runGatewayForeground() error { return deployment.RunGatewayGenerated() }

func connectLocalGateway(m *deployment.Manager) (client.API, error) {
	info, e := m.Connection()
	if e != nil {
		if !errors.Is(e, deployment.ErrGatewayNotRunning) {
			return nil, fmt.Errorf("connect to local gateway: %w", e)
		}
		info, e = m.Start(context.Background())
		if e != nil {
			return nil, fmt.Errorf("start local gateway: %w", e)
		}
	}
	return transport.NewNetworkClient(info.URL, info.Token), nil
}
