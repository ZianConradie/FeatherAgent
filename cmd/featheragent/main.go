package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/demo"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/runtimebuild"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/tokens"
	"github.com/featheragent/featheragent/internal/tools"
	"github.com/featheragent/featheragent/internal/transport"
	"github.com/featheragent/featheragent/internal/tui"
	"github.com/featheragent/featheragent/internal/usage"
)

const version = "v0.4.0"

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
	serveNetwork := flags.Bool("serve-local", false, "serve the authenticated local network API")
	listenAddr := flags.String("listen", "127.0.0.1:8765", "loopback address for --serve-local")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *serveNetwork {
		if *mock || *demoMode || *headless || *tuiMode || *list || *resumeID != "" || flags.NArg() != 0 {
			return errors.New("--serve-local cannot be combined with execution modes or prompts")
		}
		return serveLocal(*listenAddr, stdout)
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
		gw, e := gateway.New(gateway.Options{Store: store, UsageStore: usageStore, Live: true, Interactive: true})
		if e != nil {
			return e
		}
		defer gw.Shutdown()
		api := client.NewGatewayAdapter(gw, store)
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

func serveLocal(addr string, stdout io.Writer) error {
	store, err := sessions.DefaultStore()
	if err != nil {
		return err
	}
	us, err := usage.DefaultStore()
	if err != nil {
		return err
	}
	gw, err := gateway.New(gateway.Options{Store: store, UsageStore: us, Live: true, Interactive: true})
	if err != nil {
		return err
	}
	defer gw.Shutdown()
	token, err := transport.GenerateToken()
	if err != nil {
		return err
	}
	api := client.NewGatewayAdapter(gw, store)
	srv, err := transport.NewServer(api, token)
	if err != nil {
		return err
	}
	listener, err := srv.Listen(addr)
	if err != nil {
		return err
	}
	defer listener.Close()
	if _, err = fmt.Fprintf(stdout, "FeatherAgent local gateway listening at http://%s\nAuthentication token (shown once): %s\n", listener.Addr(), token); err != nil {
		return err
	}
	httpSrv := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10}
	return httpSrv.Serve(listener)
}
