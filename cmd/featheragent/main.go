package main

import (
	"context"
	"encoding/json"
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
	"github.com/featheragent/featheragent/internal/compaction"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/demo"
	"github.com/featheragent/featheragent/internal/interaction"
	"github.com/featheragent/featheragent/internal/mcp"
	"github.com/featheragent/featheragent/internal/permissions"
	"github.com/featheragent/featheragent/internal/providers/openai"
	"github.com/featheragent/featheragent/internal/service"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/skills"
	"github.com/featheragent/featheragent/internal/subagents"
	"github.com/featheragent/featheragent/internal/tokens"
	"github.com/featheragent/featheragent/internal/tools"
	"github.com/featheragent/featheragent/internal/tui"
	"github.com/featheragent/featheragent/internal/usage"
	"github.com/featheragent/featheragent/internal/web"
)

const version = "v0.3.0"

var launchTUI = tui.Run
var launchDemoTUI = tui.RunWithPrompt

type demoTool struct{}

func (demoTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{Name: "echo", Description: "Return the supplied message", Parameters: json.RawMessage(`{"type":"object","properties":{"message":{"type":"string"}},"required":["message"]}`)}
}
func (demoTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	var input struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(args, &input); err != nil {
		return "", err
	}
	return input.Message, nil
}

type mockProvider struct{ tools []agent.ToolSpec }

func (m *mockProvider) Stream(_ context.Context, request agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	if len(m.tools) != 0 {
		request.Tools = m.tools
	}
	out := make(chan agent.StreamEvent, 2)
	errs := make(chan error)
	lastUser := ""
	toolWasCalled := false
	for _, message := range request.Messages {
		if message.Role == "user" {
			lastUser = message.Content
		}
		if len(message.ToolCalls) > 0 {
			toolWasCalled = true
		}
		if message.Role == "tool" {
			toolWasCalled = true
		}
	}
	if lastUser == "Run the harmless demo tool" && !toolWasCalled {
		found := false
		for _, spec := range request.Tools {
			if spec.Name == "echo" {
				found = true
			}
		}
		if found {
			call := agent.ToolCall{ID: "demo-1", Name: "echo", Arguments: json.RawMessage(`{"message":"hello from mock tool"}`)}
			out <- agent.StreamEvent{ToolCall: &call}
		} else {
			out <- agent.StreamEvent{TextDelta: "FeatherAgent mock runtime ready."}
		}
	} else {
		out <- agent.StreamEvent{TextDelta: "FeatherAgent mock run complete."}
	}
	out <- agent.StreamEvent{Finish: true}
	close(out)
	close(errs)
	return out, errs
}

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
	if *resumeID != "" {
		session, err := store.Load(*resumeID)
		if err != nil {
			return err
		}
		if input == "" && !*tuiMode {
			return errors.New("provide a prompt when resuming a session")
		}
		previousDir, err := os.Getwd()
		if err != nil {
			return err
		}
		if err := os.Chdir(session.Metadata.WorkingDir); err != nil {
			return fmt.Errorf("restore session working directory: %w", err)
		}
		defer os.Chdir(previousDir)
		tracker.SetSession(*resumeID)
		runtime, skillManager, clarifications, subagentManager, err := loadRuntime(session.Metadata.WorkingDir, *resumeID, *live, *tuiMode, store, tracker, counter)
		if err != nil {
			return err
		}
		resumed, err := sessions.Resume(store, *resumeID, runtime)
		if err != nil {
			return err
		}
		resumed.Usage = tracker
		resumed.SideProvider = runtime.SideProvider
		resumed.Skills = skillManager
		resumed.Clarifications = clarifications
		resumed.Subagents = subagentManager
		bindSubagentPersistence(subagentManager, store, *resumeID)
		if err := attachSessionTools(resumed); err != nil {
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
	runtime, skillManager, clarifications, subagentManager, err := loadRuntime(workingDir, metadata.ID, *live, *tuiMode, store, tracker, counter)
	if err != nil {
		return err
	}
	runtimeSession := &sessions.Runtime{Agent: runtime, Store: store, Session: metadata, Usage: tracker, SideProvider: runtime.SideProvider, Skills: skillManager, Clarifications: clarifications, Subagents: subagentManager}
	bindSubagentPersistence(subagentManager, store, metadata.ID)
	if err := attachSessionTools(runtimeSession); err != nil {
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

func mockRuntime(workingDir, sessionID string, interactive bool, store *sessions.Store, tracker *usage.Tracker, counter *tokens.Counter, skillManager *skills.Manager, clarifications *interaction.Broker) (agent.Runtime, error) {
	registry, filesystem, manager, err := tools.NewSystemRegistry(workingDir)
	if err != nil {
		return agent.Runtime{}, err
	}
	all := []agent.Tool{demoTool{}}
	for _, name := range []string{"terminal", "process", "read_file", "edit_file", "write_file"} {
		tool, ok := registry.Get(name)
		if !ok {
			return agent.Runtime{}, fmt.Errorf("missing system tool %q", name)
		}
		all = append(all, tool)
	}
	registry, err = agent.NewRegistry(all...)
	if err != nil {
		return agent.Runtime{}, err
	}
	permissionsManager := permissions.New(permissions.ModeBypass)
	if interactive {
		permissionsManager.SetPrompter(permissionsManager.Broker())
	}
	approveSkill := func(ctx context.Context, request agent.PermissionRequest) (bool, error) {
		if !interactive {
			return false, errors.New("persistent skill changes require an interactive approval client")
		}
		return permissionsManager.Broker().Approve(ctx, permissions.ApprovalInfo{ToolName: "skill", Arguments: string(request.Arguments), Reason: "persistent skill changes always require explicit approval"})
	}
	todo, err := openSessionTodo(store, workingDir, sessionID)
	if err != nil {
		return agent.Runtime{}, err
	}
	if err := tools.RegisterMilestone7(registry, tools.Milestone7Tools{
		FS: filesystem, WorkDir: workingDir, Skills: skillManager, Clarifications: clarifications,
		ApproveSkill: approveSkill, Todo: todo,
	}); err != nil {
		return agent.Runtime{}, err
	}
	demoRegistry, err := agent.NewRegistry(demoTool{})
	if err != nil {
		return agent.Runtime{}, err
	}
	base := &mockProvider{tools: demoRegistry.Specs()}
	provider := &usage.Provider{Inner: base, Tracker: tracker, Counter: counter, Category: "main"}
	side := &usage.Provider{Inner: base, Tracker: tracker, Counter: counter, Category: "btw"}
	// The mock provider runs a fixed, harmless script; bypass mode keeps the
	// deterministic CLI demo working without an approval surface.
	return agent.Runtime{Provider: provider, SideProvider: side, Registry: registry, Model: "mock", Authorizer: permissionsManager, Tokens: counter, Usage: tracker, Close: manager.Close}, nil
}

// openSessionTodo binds the checklist to one session ID and recovers the
// latest todo_updated record when an older session has no owner-scoped file.
func openSessionTodo(store *sessions.Store, workingDir, sessionID string) (*tools.TodoTool, error) {
	todo, err := tools.NewTodoToolFor(workingDir, sessionID)
	if err != nil {
		return nil, err
	}
	if store == nil {
		return todo, nil
	}
	session, err := store.Load(sessionID)
	if err != nil {
		return todo, nil
	}
	if persisted := sessions.LatestTodo(session.Records); len(persisted) > 0 {
		if err := todo.BindSession(workingDir, sessionID, persisted); err != nil {
			return nil, err
		}
	}
	return todo, nil
}

func loadRuntime(workingDir, sessionID string, live, interactive bool, store *sessions.Store, tracker *usage.Tracker, counter *tokens.Counter) (agent.Runtime, *skills.Manager, *interaction.Broker, *subagents.Manager, error) {
	skillManager, err := skills.NewManager(workingDir)
	if err != nil {
		return agent.Runtime{}, nil, nil, nil, err
	}
	var clarifications *interaction.Broker
	if interactive {
		clarifications = interaction.NewBroker()
	}
	var runtime agent.Runtime
	var subagentManager *subagents.Manager
	var mcpManager *mcp.Manager
	if live {
		cfg, loadErr := config.Load(workingDir)
		if loadErr != nil {
			return agent.Runtime{}, nil, nil, nil, loadErr
		}
		runtime, err = configuredRuntime(cfg)
		if err != nil {
			return agent.Runtime{}, nil, nil, nil, err
		}
		tracker.SetPricing(pricingFromConfig(cfg))
		runtime.Provider = &usage.Provider{Inner: runtime.Provider, Tracker: tracker, Counter: counter, Category: "main"}
		if side, _, _, sideErr := roleClient(cfg, "main"); sideErr == nil {
			runtime.SideProvider = &usage.Provider{Inner: side, Tracker: tracker, Counter: counter, Category: "btw"}
		}
		registry, filesystem, manager, err := tools.NewSystemRegistry(workingDir, cfg.RTK.Path)
		if err != nil {
			return agent.Runtime{}, nil, nil, nil, err
		}
		runtime.InvalidateContext = func() { filesystem.InvalidateReads() }
		configureTerminal(regTool(registry, "terminal"), cfg)
		if provider, model, effort, err := roleClient(cfg, "service_check"); err == nil {
			manager.Classifier = &service.ModelClassifier{Provider: &usage.Provider{Inner: provider, Tracker: tracker, Counter: counter, Category: "service"}, Model: model, Effort: effort}
		}
		if provider, model, effort, err := roleClient(cfg, "compaction"); err == nil {
			_, compactionProfile, _ := cfg.ProfileForRole("compaction")
			runtime.Compactor = &compaction.Compactor{
				Provider:        &usage.Provider{Inner: provider, Tracker: tracker, Counter: counter, Category: "compaction"},
				Model:           model,
				Effort:          effort,
				KeepRecent:      cfg.KeepRecentMessages(),
				MaxOutputTokens: cfg.MaxOutputFor(compactionProfile),
			}
		}
		runtime.Registry = registry
		runtime.Close = manager.Close
		runtime.Tokens = counter
		runtime.Usage = tracker
		runtime.CompactAt = cfg.CompactThreshold()
		runtime.KeepRecent = cfg.KeepRecentMessages()

		mode, err := permissions.ParseMode(cfg.PermissionMode())
		if err != nil {
			return agent.Runtime{}, nil, nil, nil, err
		}
		permissionsManager := permissions.New(mode)
		if mode == permissions.ModeAuto {
			if provider, model, effort, err := roleClient(cfg, "permissions"); err == nil {
				permissionsManager.SetClassifier(&permissions.ModelClassifier{Provider: &usage.Provider{Inner: provider, Tracker: tracker, Counter: counter, Category: "permission"}, Model: model, Effort: effort})
			}
		}
		if interactive {
			permissionsManager.SetPrompter(permissionsManager.Broker())
		}
		if terminal, ok := regTool(registry, "terminal").(*tools.TerminalTool); ok {
			terminal.PlanMode = func() bool { return permissionsManager.Mode() == permissions.ModePlan }
			terminal.TokenCount = counter.CountText
		}
		runtime.Authorizer = permissionsManager
		configDir, err := config.UserConfigDir()
		if err != nil {
			return agent.Runtime{}, nil, nil, nil, err
		}
		trustStorePath := filepath.Join(configDir, "featheragent", "mcp-trusted.json")
		trustStore := mcp.NewTrustStore(trustStorePath)
		trustStore.Load(trustStorePath)
		approveMCP := func(ctx context.Context, request mcp.ApprovalRequest) (bool, error) {
			if !interactive {
				return false, errors.New("local MCP launch authorization requires an interactive approval client")
			}
			return permissionsManager.Broker().Approve(ctx, permissions.ApprovalInfo{
				ToolName:  request.ToolName,
				Arguments: string(request.Arguments),
				Reason:    request.Reason,
			})
		}
		mcpManager = mcp.NewManager(cfg.MCP, registry, mcp.ManagerOptions{
			Registry:   registry,
			Approve:    approveMCP,
			TrustStore: trustStore,
		})
		runtime.MCP = mcpManager
		runtime.OnTurnEnd = mcpManager.EndTurn
		searcher := web.NewDDGS(cfg.Web.Python)
		searcher.Timeout = cfg.WebTimeout()
		approveSkill := func(ctx context.Context, request agent.PermissionRequest) (bool, error) {
			if !interactive {
				return false, errors.New("persistent skill changes require an interactive approval client")
			}
			return permissionsManager.Broker().Approve(ctx, permissions.ApprovalInfo{ToolName: "skill", Arguments: string(request.Arguments), Reason: "persistent skill changes always require explicit approval"})
		}
		todo, err := openSessionTodo(store, workingDir, sessionID)
		if err != nil {
			return agent.Runtime{}, nil, nil, nil, err
		}
		if err := tools.RegisterMilestone7(registry, tools.Milestone7Tools{
			FS: filesystem, WorkDir: workingDir, Skills: skillManager, Clarifications: clarifications,
			Searcher: searcher, Fetcher: web.NewSafeFetcher(), Extractor: searcher,
			ApproveSkill: approveSkill, CacheTTL: cfg.WebCacheTTL(), Todo: todo,
		}); err != nil {
			return agent.Runtime{}, nil, nil, nil, err
		}
		if cfg.Budget.MaxTokens > 0 || cfg.Budget.MaxCostUSD > 0 {
			budget := &usage.Budget{Tracker: tracker, MaxTokens: cfg.Budget.MaxTokens, MaxCostUSD: cfg.Budget.MaxCostUSD}
			if interactive {
				budget.Approve = func(ctx context.Context, info agent.BudgetInfo) (bool, error) {
					return permissionsManager.Broker().Approve(ctx, permissions.ApprovalInfo{
						ToolName:  "budget",
						Arguments: budgetDetails(info),
						Reason:    "session budget exceeded",
					})
				}
			}
			runtime.Budget = budget
		}
		subagentManager = buildSubagentManager(cfg, workingDir, sessionID, interactive, store, tracker, counter, skillManager, filesystem, manager, permissionsManager, runtime.Budget, trustStore)
		if subagentManager != nil {
			if err := registry.Register(&subagents.DelegateTool{Manager: subagentManager}); err != nil {
				return agent.Runtime{}, nil, nil, nil, err
			}
			if err := registry.Register(&subagents.MessageTool{Manager: subagentManager, Sender: "parent", Parent: true}); err != nil {
				return agent.Runtime{}, nil, nil, nil, err
			}
			runtime.Mailbox = subagentManager
			parentClose := runtime.Close
			runtime.Close = func() error {
				managerErr := subagentManager.Close()
				if parentClose != nil {
					return errors.Join(managerErr, parentClose())
				}
				return managerErr
			}
		}
	} else {
		runtime, err = mockRuntime(workingDir, sessionID, interactive, store, tracker, counter, skillManager, clarifications)
		if err != nil {
			return agent.Runtime{}, nil, nil, nil, err
		}
	}

	prompt, err := config.LoadPrompt()
	if err != nil {
		return agent.Runtime{}, nil, nil, nil, err
	}
	if index := skillManager.Index(); index != "" {
		prompt = strings.TrimRight(prompt, "\n") + "\n\n" + index + "\n"
	}
	if subagentManager != nil {
		if index := subagentManager.Index(); index != "" {
			prompt = strings.TrimRight(prompt, "\n") + "\n\n" + index + "\n"
		}
		subagentManager.SetParentPrompt(prompt)
	}
	if mcpManager != nil {
		if index := mcpManager.Index(); len(index) > 0 {
			prompt = strings.TrimRight(prompt, "\n") + "\n\n" + strings.Join(index, "\n") + "\n"
		}
	}
	goos, shell, syntax := tools.ShellEnvironment()
	prompt = strings.TrimRight(prompt, "\n") + fmt.Sprintf("\n\nExecution environment: OS=%s; shell=%s (%s). Use only this shell syntax for terminal commands. Quote paths and values using its rules; use native environment-variable assignment and command chaining. The terminal workdir sets the command current directory, and the tool reports the process exit code. Do not assume Unix commands or POSIX syntax on Windows.\n", goos, shell, syntax)
	runtime.SystemPrompt = prompt
	return runtime, skillManager, clarifications, subagentManager, nil
}

func pricingFromConfig(cfg config.Config) map[string]usage.Pricing {
	pricing := map[string]usage.Pricing{}
	for _, profile := range cfg.Subagents {
		if profile.Model == "" {
			continue
		}
		price := cfg.PriceFor(profile.Model)
		pricing[profile.Model] = usage.Pricing{
			InputPerMillion:  price.InputPerMillion,
			OutputPerMillion: price.OutputPerMillion,
			CachedPerMillion: price.CachedPerMillion,
			Known:            price.Known,
			HasCachedPrice:   price.HasCached,
		}
	}
	return pricing
}

func budgetDetails(info agent.BudgetInfo) string {
	cost := "unknown"
	if info.CostKnown {
		cost = fmt.Sprintf("$%.4f", info.CostUSD)
	}
	return fmt.Sprintf("session tokens: %d / %d\nsession cost: %s / $%.4f", info.TotalTokens, info.MaxTokens, cost, info.MaxCostUSD)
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

func configuredRuntime(cfg config.Config) (agent.Runtime, error) {
	provider, model, effort, err := roleClient(cfg, "main")
	if err != nil {
		return agent.Runtime{}, err
	}
	_, profile, _ := cfg.ProfileForRole("main")
	return agent.Runtime{
		Provider:        provider,
		Model:           model,
		Effort:          effort,
		ContextWindow:   cfg.ContextWindowFor(profile),
		MaxOutputTokens: cfg.MaxOutputFor(profile),
	}, nil
}

func regTool(registry *agent.Registry, name string) agent.Tool {
	tool, _ := registry.Get(name)
	return tool
}

// configureTerminal applies RTK configuration to the terminal tool.
func configureTerminal(tool agent.Tool, cfg config.Config) {
	terminal, ok := tool.(*tools.TerminalTool)
	if !ok || terminal.RTK == nil {
		return
	}
	if !cfg.RTKEnabled() {
		terminal.RTK = nil
		return
	}
	if cfg.RTK.TimeoutSeconds > 0 {
		terminal.RTK.Timeout = time.Duration(cfg.RTK.TimeoutSeconds) * time.Second
	}
}

// roleClient builds a provider for a configured role, falling back to main.
func roleClient(cfg config.Config, role string) (agent.Provider, string, string, error) {
	_, profile, ok := cfg.ProfileForRole(role)
	if !ok {
		return nil, "", "", errors.New("configuration requires models.main and its subagent profile")
	}
	providerName, provider, ok := cfg.ProviderFor(profile)
	if !ok {
		return nil, "", "", fmt.Errorf("profile %q has no configured provider", profile.Model)
	}
	key, err := cfg.Credential(providerName)
	if err != nil {
		return nil, "", "", err
	}
	return &openai.Client{Endpoint: provider.ChatCompletionsURL(), APIKey: key, HTTP: http.DefaultClient}, profile.Model, profile.Effort, nil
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
