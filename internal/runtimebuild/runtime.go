package runtimebuild

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/archive"
	"github.com/featheragent/featheragent/internal/cacheeconomics"
	"github.com/featheragent/featheragent/internal/compaction"
	"github.com/featheragent/featheragent/internal/computeruse"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/contextengine"
	"github.com/featheragent/featheragent/internal/interaction"
	"github.com/featheragent/featheragent/internal/mcp"
	"github.com/featheragent/featheragent/internal/permissions"
	"github.com/featheragent/featheragent/internal/projectinstructions"
	"github.com/featheragent/featheragent/internal/providers/openai"
	"github.com/featheragent/featheragent/internal/service"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/skills"
	"github.com/featheragent/featheragent/internal/subagents"
	"github.com/featheragent/featheragent/internal/tokens"
	"github.com/featheragent/featheragent/internal/tools"
	"github.com/featheragent/featheragent/internal/usage"
)

const executionCompletionPrompt = `# Execution and completion

- Execute requested actions using available tools instead of merely describing intentions.
- Resolve prerequisites and retrieve missing context before acting.
- Continue autonomously until all requested deliverables and acceptance criteria are satisfied.
- Failed tests, commands, patches and incomplete tool results require investigation, correction and another verification attempt. Change strategies when an approach repeatedly fails.
- Before finishing, verify every requirement against actual results. Never fabricate results, conceal failures or weaken tests to claim success.
- Stop only upon verified completion, a genuine blocker, an enforced resource limit or user interruption.
- Respect user permissions and task scope throughout. Keep narration concise.`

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
	hasToolResult := false
	for _, message := range request.Messages {
		if message.Role == "user" {
			lastUser = message.Content
		}
		if message.Role == "tool" {
			hasToolResult = true
		}
	}
	const demoToolPrompt = "Run the harmless demo tool"
	if lastUser == demoToolPrompt && !hasToolResult {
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
	// Share the single authoritative archive instance for this session.
	archiveSession := archive.OpenSession(archiveRoot(store, workingDir), sessionID)
	ctxEngine := contextengine.New(sessionID)
	contextengine.ConfigurePipeline(ctxEngine, contextengine.PipelineConfig{Archive: archiveSession, Counter: counter})
	invalidateContext := func() {
		filesystem.InvalidateReads()
		contextengine.InvalidateActiveContext(ctxEngine)
	}
	if err := tools.RegisterMilestone7(registry, tools.Milestone7Tools{
		FS: filesystem, WorkDir: workingDir, Skills: skillManager, Clarifications: clarifications,
		ApproveSkill: approveSkill, Todo: todo,
		ArchiveSession: archiveSession, CurrentSessionID: sessionID,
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
	judge := &usage.Provider{Inner: base, Tracker: tracker, Counter: counter, Category: "goal-judge"}
	// The mock provider runs a fixed, harmless script; bypass mode keeps the
	// deterministic CLI demo working without an approval surface.
	return agent.Runtime{Provider: provider, SideProvider: side, JudgeProvider: judge, JudgeModel: "mock", Registry: registry, Model: "mock", Authorizer: permissionsManager, Tokens: counter, Usage: tracker, Close: manager.Close, Archive: archiveSession, Assembler: ctxEngine, InvalidateContext: invalidateContext}, nil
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

// Build assembles backend runtime dependencies. The caller owns the returned runtime
// and must call Runtime.Close exactly once when done. On construction errors,
// dependencies acquired before the failure are closed before returning.
func Build(workingDir, sessionID string, live, interactive bool, store *sessions.Store, tracker *usage.Tracker, counter *tokens.Counter) (agent.Runtime, *skills.Manager, *interaction.Broker, *subagents.Manager, error) {
	r, s, c, m, _, err := build(workingDir, sessionID, live, interactive, store, tracker, counter, true)
	return r, s, c, m, err
}

// BuildCandidate prepares a separately owned runtime bundle without changing shared
// tracker pricing or migrating session-owned sidecar state. The returned runtime
// owns only resources created by the candidate; tracker and counter are borrowed.
func BuildCandidate(workingDir, sessionID string, live, interactive bool, store *sessions.Store, tracker *usage.Tracker, counter *tokens.Counter) (agent.Runtime, *skills.Manager, *interaction.Broker, *subagents.Manager, error) {
	r, s, c, m, _, err := build(workingDir, sessionID, live, interactive, store, tracker, counter, false)
	return r, s, c, m, err
}

func build(workingDir, sessionID string, live, interactive bool, store *sessions.Store, tracker *usage.Tracker, counter *tokens.Counter, activateSidecars bool) (agent.Runtime, *skills.Manager, *interaction.Broker, *subagents.Manager, map[string]usage.Pricing, error) {
	skillManager, err := skills.NewManager(workingDir)
	if err != nil {
		return agent.Runtime{}, nil, nil, nil, nil, err
	}
	var clarifications *interaction.Broker
	if interactive {
		clarifications = interaction.NewBroker()
	}
	var runtime agent.Runtime
	var subagentManager *subagents.Manager
	var mcpManager *mcp.Manager
	var ownedClose func() error
	var cacheRt *cacheRuntime
	completed := false
	defer func() {
		if !completed {
			if cacheRt != nil {
				_ = cacheRt.Close()
			}
			if ownedClose != nil {
				_ = ownedClose()
			}
		}
	}()
	var candidatePricing map[string]usage.Pricing
	if live {
		cfg, loadErr := config.Load(workingDir)
		if loadErr != nil {
			return agent.Runtime{}, nil, nil, nil, nil, loadErr
		}
		runtime, err = ConfiguredRuntime(cfg)
		if err != nil {
			return agent.Runtime{}, nil, nil, nil, nil, err
		}
		candidatePricing = pricingFromConfig(cfg)
		if activateSidecars {
			tracker.ReplacePricing(candidatePricing)
		}
		cacheRt = newCacheRuntime(cfg, sessionID, tracker, counter, cacheRuntimeOptions{})
		runtime.Provider = cacheRt.wrap(runtime.Provider, "main", "", "", providerNameForRole(cfg, "main"), runtime.Model)
		if side, sideModel, _, sideErr := roleClient(cfg, "main"); sideErr == nil {
			runtime.SideProvider = cacheRt.wrap(side, "btw", "", "role:btw", providerNameForRole(cfg, "main"), sideModel)
		}
		if judgeProvider, judgeModel, judgeEffort, judgeProviderName, judgeErr := goalJudgeClient(cfg); judgeErr == nil {
			runtime.JudgeProvider = cacheRt.wrap(judgeProvider, "goal-judge", "", "goal-judge", judgeProviderName, judgeModel)
			runtime.JudgeModel = judgeModel
			runtime.JudgeEffort = judgeEffort
		}
		runtime.GoalMaxRounds = cfg.Goal.MaxRounds
		registry, filesystem, manager, err := tools.NewSystemRegistry(workingDir, cfg.RTK.Path)
		if err != nil {
			return agent.Runtime{}, nil, nil, nil, nil, err
		}
		runtime.InvalidateContext = func() { filesystem.InvalidateReads() }
		configureTerminal(regTool(registry, "terminal"), cfg)
		if provider, model, effort, err := roleClient(cfg, "service_check"); err == nil {
			manager.Classifier = &service.ModelClassifier{Provider: cacheRt.wrap(provider, "service", "", "role:service", providerNameForRole(cfg, "service_check"), model), Model: model, Effort: effort}
		}
		if provider, model, effort, err := roleClient(cfg, "compaction"); err == nil {
			_, compactionProfile, _ := cfg.ProfileForRole("compaction")
			runtime.Compactor = &compaction.Compactor{
				Provider:        cacheRt.wrap(provider, "compaction", "", "role:compaction", providerNameForRole(cfg, "compaction"), model),
				Model:           model,
				Effort:          effort,
				KeepRecent:      cfg.KeepRecentMessages(),
				MaxOutputTokens: cfg.MaxOutputFor(compactionProfile),
			}
		}
		runtime.Registry = registry
		runtime.Close = manager.Close
		ownedClose = manager.Close
		runtime.Tokens = counter
		runtime.Usage = tracker
		runtime.CompactAt = cfg.CompactThreshold()
		runtime.KeepRecent = cfg.KeepRecentMessages()

		mode, err := permissions.ParseMode(cfg.PermissionMode())
		if err != nil {
			return agent.Runtime{}, nil, nil, nil, nil, err
		}
		permissionsManager := permissions.New(mode)
		if mode == permissions.ModeAuto {
			if provider, model, effort, err := roleClient(cfg, "permissions"); err == nil {
				permissionsManager.SetClassifier(&permissions.ModelClassifier{Provider: cacheRt.wrap(provider, "permission", "", "role:permission", providerNameForRole(cfg, "permissions"), model), Model: model, Effort: effort})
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
			return agent.Runtime{}, nil, nil, nil, nil, err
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
		fbTools, fbErr := newFeatherBrowserTools(cfg, workingDir)
		if fbErr != nil {
			return agent.Runtime{}, nil, nil, nil, nil, fbErr
		}
		if runtime.Close != nil {
			previousClose := runtime.Close
			runtime.Close = func() error { return errors.Join(fbTools.Close(), previousClose()) }
		} else {
			runtime.Close = fbTools.Close
		}
		ownedClose = runtime.Close
		approveSkill := func(ctx context.Context, request agent.PermissionRequest) (bool, error) {
			if !interactive {
				return false, errors.New("persistent skill changes require an interactive approval client")
			}
			return permissionsManager.Broker().Approve(ctx, permissions.ApprovalInfo{ToolName: "skill", Arguments: string(request.Arguments), Reason: "persistent skill changes always require explicit approval"})
		}
		var todo *tools.TodoTool
		if activateSidecars {
			todo, err = openSessionTodo(store, workingDir, sessionID)
		} else {
			todo = &tools.TodoTool{}
			err = todo.BindCandidateSession(workingDir, sessionID)
		}
		if err != nil {
			return agent.Runtime{}, nil, nil, nil, nil, err
		}
		// Share the single authoritative archive instance for this session and
		// inject the Context Engine into live provider request assembly.
		archiveSession := archive.OpenSession(archiveRoot(store, workingDir), sessionID)
		computerBackend := computeruse.NewNative()
		if emergency, ok := computerBackend.(computeruse.EmergencyStopBackend); ok {
			runtime.EmergencyStopComputerUse = emergency.EmergencyStop
		}
		previousClose := runtime.Close
		runtime.Close = func() error {
			var previousErr error
			if previousClose != nil {
				previousErr = previousClose()
			}
			return errors.Join(computerBackend.Close(), previousErr)
		}
		ownedClose = runtime.Close
		if err := tools.RegisterMilestone7(registry, tools.Milestone7Tools{
			FS: filesystem, WorkDir: workingDir, Skills: skillManager, Clarifications: clarifications,
			ComputerUse:  computerBackend,
			Browser:      fbTools,
			ApproveSkill: approveSkill, Todo: todo,
			ArchiveSession: archiveSession, CurrentSessionID: sessionID,
		}); err != nil {
			return agent.Runtime{}, nil, nil, nil, nil, err
		}
		runtime.Archive = archiveSession
		mainEngine := contextengine.New(sessionID)
		contextengine.ConfigurePipeline(mainEngine, contextengine.PipelineConfig{Archive: archiveSession, Counter: counter})
		runtime.Assembler = mainEngine
		runtime.InvalidateContext = func() {
			filesystem.InvalidateReads()
			contextengine.InvalidateActiveContext(mainEngine)
			if cacheRt != nil {
				cacheRt.invalidateSession(sessionID)
			}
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
		subagentManager = buildSubagentManager(cfg, workingDir, sessionID, interactive, store, tracker, counter, skillManager, filesystem, manager, permissionsManager, runtime.Budget, trustStore, cacheRt)
		if subagentManager != nil {
			if err := registry.Register(&subagents.DelegateTool{Manager: subagentManager}); err != nil {
				return agent.Runtime{}, nil, nil, nil, nil, err
			}
			if err := registry.Register(&subagents.MessageTool{Manager: subagentManager, Sender: "parent", Parent: true}); err != nil {
				return agent.Runtime{}, nil, nil, nil, nil, err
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
			ownedClose = runtime.Close
		}
	} else {
		runtime, err = mockRuntime(workingDir, sessionID, interactive, store, tracker, counter, skillManager, clarifications)
		if err != nil {
			return agent.Runtime{}, nil, nil, nil, nil, err
		}
	}
	if err := configureProjectInstructions(&runtime, workingDir); err != nil {
		return agent.Runtime{}, nil, nil, nil, nil, err
	}

	prompt, err := config.LoadPrompt()
	if !strings.Contains(prompt, "# Execution and completion") {
		prompt = strings.TrimRight(prompt, "\n") + "\n\n" + executionCompletionPrompt
	}
	if err != nil {
		return agent.Runtime{}, nil, nil, nil, nil, err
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
	// MCP integrations are discovered lazily through load_tool rather than
	// listing configured servers in every ordinary task's system prompt.
	goos, shell, syntax := tools.ShellEnvironment()
	prompt = strings.TrimRight(prompt, "\n") + fmt.Sprintf("\n\nExecution environment: OS=%s; shell=%s (%s). Use only this shell syntax for terminal commands. Quote paths and values using its rules; use native environment-variable assignment and command chaining. The terminal workdir sets the command current directory, and the tool reports the process exit code. Do not assume Unix commands or POSIX syntax on Windows.\n", goos, shell, syntax)
	runtime.SystemPrompt = prompt
	if cacheRt != nil {
		previousClose := runtime.Close
		cr := cacheRt
		runtime.Close = func() error {
			var closeErr error
			if previousClose != nil {
				closeErr = previousClose()
			}
			return errors.Join(closeErr, cr.Close())
		}
	}
	ownedClose = runtime.Close
	completed = true
	return runtime, skillManager, clarifications, subagentManager, candidatePricing, nil
}

func configureProjectInstructions(runtime *agent.Runtime, root string) error {
	manager, err := projectinstructions.New(root)
	if err != nil {
		return err
	}
	runtime.ResetInstructions = manager.Reset
	runtime.RefreshInstructions = func(paths ...string) (string, []string, bool, error) {
		snapshot, err := manager.Resolve(paths...)
		if err != nil {
			return "", nil, false, err
		}
		files := make([]string, 0, len(snapshot.Files))
		for _, file := range snapshot.Files {
			files = append(files, file.Path)
		}
		return snapshot.Content, files, snapshot.Changed, nil
	}
	if runtime.Registry != nil {
		if err := runtime.Registry.Register(&tools.InstructionTool{Active: func() (string, []string, error) {
			content, files, _, err := runtime.RefreshInstructions()
			return content, files, err
		}}); err != nil {
			return err
		}
	}
	return nil
}

func pricingFromConfig(cfg config.Config) map[string]usage.Pricing {
	return usagePricingFromConfig(cfg)
}

func budgetDetails(info agent.BudgetInfo) string {
	cost := "unknown"
	if info.CostKnown {
		cost = fmt.Sprintf("$%.4f", info.CostUSD)
	}
	return fmt.Sprintf("session tokens: %d / %d\nsession cost: %s / $%.4f", info.TotalTokens, info.MaxTokens, cost, info.MaxCostUSD)
}

func ConfiguredRuntime(cfg config.Config) (agent.Runtime, error) {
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

// archiveRoot returns the shared archive directory for a store. The fallback
// keeps isolated runtime construction working when no session store is given.
func archiveRoot(store *sessions.Store, fallback string) string {
	if store == nil {
		return filepath.Join(fallback, ".featheragent", "archives")
	}
	return filepath.Join(store.Root, "..", "archives")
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

// goalJudgeClient resolves the optional goal judge model/profile. When unset
// it defaults to the main role; an unknown profile name is treated as a
// literal model override on the main provider. Failures fall back to main so
// goal configuration never breaks ordinary runtime construction.
func goalJudgeClient(cfg config.Config) (agent.Provider, string, string, string, error) {
	fallback := func() (agent.Provider, string, string, string, error) {
		provider, model, effort, err := roleClient(cfg, "main")
		if err != nil {
			return nil, "", "", "", err
		}
		return provider, model, effort, providerNameForRole(cfg, "main"), nil
	}
	selected := strings.TrimSpace(cfg.Goal.JudgeModel)
	if selected == "" {
		return fallback()
	}
	if roleProfile, ok := cfg.Models[selected]; ok {
		if profile, exists := cfg.Subagents[roleProfile]; exists {
			provider, model, effort, err := ClientForProfile(cfg, profile)
			if err != nil {
				return fallback()
			}
			return provider, model, effort, providerNameForProfile(cfg, profile), nil
		}
	}
	if profile, exists := cfg.Subagents[selected]; exists {
		provider, model, effort, err := ClientForProfile(cfg, profile)
		if err != nil {
			return fallback()
		}
		return provider, model, effort, providerNameForProfile(cfg, profile), nil
	}
	provider, _, effort, err := roleClient(cfg, "main")
	if err != nil {
		return nil, "", "", "", err
	}
	return provider, selected, effort, providerNameForRole(cfg, "main"), nil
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

func BuildSubagentManager(cfg config.Config, workDir, sessionID string, interactive bool, store *sessions.Store, tracker *usage.Tracker, counter *tokens.Counter, skillManager *skills.Manager, filesystem *tools.FileSystem, parentProcess *tools.ProcessManager, parentPermissions *permissions.Manager, budget agent.BudgetGate, trustStore *mcp.TrustStore) *subagents.Manager {
	return buildSubagentManager(cfg, workDir, sessionID, interactive, store, tracker, counter, skillManager, filesystem, parentProcess, parentPermissions, budget, trustStore, nil)
}

func buildSubagentManager(cfg config.Config, workDir, sessionID string, interactive bool, store *sessions.Store, tracker *usage.Tracker, counter *tokens.Counter, skillManager *skills.Manager, filesystem *tools.FileSystem, parentProcess *tools.ProcessManager, parentPermissions *permissions.Manager, budget agent.BudgetGate, trustStore *mcp.TrustStore, cache *cacheRuntime) *subagents.Manager {
	if len(cfg.Subagents) == 0 || filesystem == nil || parentPermissions == nil {
		return nil
	}
	profiles := make(map[string]subagents.Profile, len(cfg.Subagents))
	for name, profile := range cfg.Subagents {
		profiles[name] = subagents.Profile{
			Description:     profile.Description,
			Model:           profile.Model,
			Effort:          profile.Effort,
			ContextWindow:   cfg.ContextWindowFor(profile),
			MaxOutputTokens: cfg.MaxOutputFor(profile),
		}
	}
	var manager *subagents.Manager
	factory := func(profile subagents.Profile, id string) (subagents.WorkerDeps, error) {
		configured, ok := cfg.Subagents[profile.Name]
		if !ok {
			return subagents.WorkerDeps{}, fmt.Errorf("profile %q disappeared", profile.Name)
		}
		provider, model, effort, err := ClientForProfile(cfg, configured)
		if err != nil {
			return subagents.WorkerDeps{}, err
		}
		providerName := providerNameForProfile(cfg, configured)
		childCache := cache.child()
		var cacheObserver *cacheeconomics.Observer
		if childCache != nil {
			cacheObserver = childCache.observer
		}
		childProvider := func(inner agent.Provider, category string) *usage.Provider {
			if childCache != nil {
				return childCache.wrap(inner, category, id, "", providerName, model)
			}
			return observedUsageProvider(inner, tracker, counter, category, id, cfg, providerName, cacheObserver)
		}
		childRuntime := agent.Runtime{
			Provider:        childProvider(provider, "subagent"),
			Model:           model,
			Effort:          effort,
			ContextWindow:   cfg.ContextWindowFor(configured),
			MaxOutputTokens: cfg.MaxOutputFor(configured),
			CompactAt:       cfg.CompactThreshold(),
			KeepRecent:      cfg.KeepRecentMessages(),
			Tokens:          counter,
			Usage:           tracker,
		}
		if childCache != nil {
			childRuntime.Close = childCache.Close
		}
		if side, sideModel, _, sideErr := ClientForProfile(cfg, configured); sideErr == nil {
			childRuntime.SideProvider = childProvider(side, "subagent-btw")
			_ = sideModel
		}
		if compactProvider, compactModel, _, compactErr := ClientForProfile(cfg, configured); compactErr == nil {
			childRuntime.Compactor = &compaction.Compactor{
				Provider:        childProvider(compactProvider, "subagent-compaction"),
				Model:           compactModel,
				Effort:          effort,
				KeepRecent:      cfg.KeepRecentMessages(),
				MaxOutputTokens: cfg.MaxOutputFor(configured),
			}
		}
		childPermissions := parentPermissions.Fork()
		var childClarifications *interaction.Broker
		if interactive {
			childPermissions.SetPrompter(childPermissions.Broker())
			childClarifications = interaction.NewBroker()
		}
		childFS := filesystem.Fork()
		registry, childFS, childProcess, err := tools.NewSystemRegistryWithFS(workDir, childFS, tools.NewProcessManager(), cfg.RTK.Path)
		if err != nil {
			return subagents.WorkerDeps{}, err
		}
		childRuntime.Registry = registry
		childRuntime.InvalidateContext = func() { childFS.InvalidateReads() }
		if trustStore != nil {
			approveChildMCP := func(ctx context.Context, request mcp.ApprovalRequest) (bool, error) {
				if !interactive {
					return false, errors.New("local MCP launch authorization requires an interactive approval client")
				}
				return childPermissions.Broker().Approve(ctx, permissions.ApprovalInfo{
					ToolName:  request.ToolName,
					Arguments: string(request.Arguments),
					Reason:    request.Reason,
				})
			}
			childMCPManager := mcp.NewManager(cfg.MCP, registry, mcp.ManagerOptions{
				Registry:   registry,
				Approve:    approveChildMCP,
				TrustStore: trustStore,
			})
			childRuntime.MCP = childMCPManager
			childRuntime.OnTurnEnd = childMCPManager.EndTurn
		}
		if terminal, ok := registry.Get("terminal"); ok {
			if terminalTool, ok := terminal.(*tools.TerminalTool); ok {
				configureTerminal(terminalTool, cfg)
				terminalTool.PlanMode = func() bool { return childPermissions.Mode() == permissions.ModePlan }
				terminalTool.TokenCount = counter.CountText
			}
		}
		todo, err := tools.NewTodoToolFor(workDir, manager.SessionID()+"-"+id)
		if err != nil {
			return subagents.WorkerDeps{}, err
		}
		fbTools, fbErr := newFeatherBrowserTools(cfg, workDir)
		if fbErr != nil {
			return subagents.WorkerDeps{}, fbErr
		}
		if childRuntime.Close != nil {
			previousChildClose := childRuntime.Close
			childRuntime.Close = func() error { return errors.Join(fbTools.Close(), previousChildClose()) }
		} else {
			childRuntime.Close = fbTools.Close
		}
		approveSkill := func(ctx context.Context, request agent.PermissionRequest) (bool, error) {
			if !interactive {
				return false, errors.New("persistent skill changes require an interactive approval client")
			}
			return childPermissions.Broker().Approve(ctx, permissions.ApprovalInfo{ToolName: "skill", Arguments: string(request.Arguments), Reason: "persistent skill changes always require explicit approval"})
		}
		// Share the single authoritative archive instance for this subagent and
		// route its provider requests through an isolated Context Engine.
		archiveSession := archive.OpenSession(archiveRoot(store, workDir), id)
		childEngine := contextengine.New(id)
		contextengine.ConfigurePipeline(childEngine, contextengine.PipelineConfig{Archive: archiveSession, Counter: counter})
		childRuntime.Assembler = childEngine
		childRuntime.InvalidateContext = func() {
			childFS.InvalidateReads()
			contextengine.InvalidateActiveContext(childEngine)
			if childCache != nil {
				account := ""
				if providerCfg, ok := cfg.Providers[providerName]; ok {
					account = nonSecretAccountKey(providerName, providerCfg)
				}
				session := sessionID
				if tracker != nil {
					session = tracker.Session()
				}
				childCache.invalidateAgent(cacheeconomics.Partition{Provider: providerName, Account: account, Model: model, SessionID: session}, id)
			} else if cacheObserver != nil {
				account := ""
				if providerCfg, ok := cfg.Providers[providerName]; ok {
					account = nonSecretAccountKey(providerName, providerCfg)
				}
				session := sessionID
				if tracker != nil {
					session = tracker.Session()
				}
				cacheObserver.InvalidateAgent(cacheeconomics.Partition{Provider: providerName, Account: account, Model: model, SessionID: session}, id)
			}
		}
		if err := tools.RegisterMilestone7(registry, tools.Milestone7Tools{
			FS: childFS, WorkDir: workDir, Skills: skillManager, Clarifications: childClarifications,
			ComputerUse:  computeruse.NewNative(),
			Browser:      fbTools,
			ApproveSkill: approveSkill, Todo: todo,
			ArchiveSession: archiveSession, CurrentSessionID: id,
		}); err != nil {
			return subagents.WorkerDeps{}, err
		}
		if err := configureProjectInstructions(&childRuntime, workDir); err != nil {
			return subagents.WorkerDeps{}, err
		}
		childRuntime.Archive = archiveSession
		if manager != nil {
			if err := registry.Register(&subagents.MessageTool{Manager: manager, Sender: id, Parent: false}); err != nil {
				return subagents.WorkerDeps{}, err
			}
		}
		if store != nil {
			if err := registry.Register(&tools.SessionSearchTool{Store: store, CurrentSession: manager.SessionID(), ProjectDir: workDir}); err != nil {
				return subagents.WorkerDeps{}, err
			}
		}
		return subagents.WorkerDeps{
			Runtime: childRuntime, Permissions: childPermissions, Clarifications: childClarifications,
			Process: childProcess, Todo: todo,
		}, nil
	}
	manager = subagents.NewManager(subagents.Options{
		Profiles: profiles, MaxConcurrent: cfg.SubagentConcurrency, Factory: factory, Tracker: tracker,
		SessionID: sessionID, ParentProcess: parentProcess, Budget: budget,
	})
	return manager
}

func BindSubagentPersistence(manager *subagents.Manager, store *sessions.Store, sessionID string) {
	if manager == nil || store == nil {
		return
	}
	manager.SetPersist(func(event subagents.PersistedEvent) error {
		rec := sessions.Record{Type: event.Type, Content: event.Content, Output: event.Output, AgentID: event.AgentID, Data: event.Data}
		if worker, ok := manager.Worker(event.AgentID); ok {
			rec.WorkerProfile = worker.Profile
			rec.WorkerTask = worker.Task
			rec.WorkerStatus = string(worker.Status())
		}
		return store.Append(sessionID, rec)
	})
}

// clientForProfile resolves a provider for any configured subagent profile.
func ClientForProfile(cfg config.Config, profile config.Subagent) (agent.Provider, string, string, error) {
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

// Result contains the assembled backend dependencies. The caller owns Runtime.Close
// (which closes process and subagent resources) and must invoke it once.
type Result struct {
	Runtime        agent.Runtime
	Skills         *skills.Manager
	Clarifications *interaction.Broker
	Subagents      *subagents.Manager
}

func BuildResult(workingDir, sessionID string, live, interactive bool, store *sessions.Store, tracker *usage.Tracker, counter *tokens.Counter) (Result, error) {
	runtime, skillManager, clarifications, subagentManager, err := Build(workingDir, sessionID, live, interactive, store, tracker, counter)
	if err != nil {
		return Result{}, err
	}
	return Result{Runtime: runtime, Skills: skillManager, Clarifications: clarifications, Subagents: subagentManager}, nil
}
