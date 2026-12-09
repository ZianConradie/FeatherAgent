package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/compaction"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/interaction"
	"github.com/featheragent/featheragent/internal/mcp"
	"github.com/featheragent/featheragent/internal/permissions"
	"github.com/featheragent/featheragent/internal/providers/openai"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/skills"
	"github.com/featheragent/featheragent/internal/subagents"
	"github.com/featheragent/featheragent/internal/tokens"
	"github.com/featheragent/featheragent/internal/tools"
	"github.com/featheragent/featheragent/internal/usage"
	"github.com/featheragent/featheragent/internal/web"
)

func buildSubagentManager(cfg config.Config, workDir, sessionID string, interactive bool, store *sessions.Store, tracker *usage.Tracker, counter *tokens.Counter, skillManager *skills.Manager, filesystem *tools.FileSystem, parentProcess *tools.ProcessManager, parentPermissions *permissions.Manager, budget agent.BudgetGate, trustStore *mcp.TrustStore) *subagents.Manager {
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
		provider, model, effort, err := clientForProfile(cfg, configured)
		if err != nil {
			return subagents.WorkerDeps{}, err
		}
		childTracker := func(category string) *usage.Provider {
			return &usage.Provider{Inner: provider, Tracker: tracker, Counter: counter, Category: category, AgentID: id}
		}
		childRuntime := agent.Runtime{
			Provider:        childTracker("subagent"),
			Model:           model,
			Effort:          effort,
			ContextWindow:   cfg.ContextWindowFor(configured),
			MaxOutputTokens: cfg.MaxOutputFor(configured),
			CompactAt:       cfg.CompactThreshold(),
			KeepRecent:      cfg.KeepRecentMessages(),
			Tokens:          counter,
			Usage:           tracker,
		}
		if side, _, _, sideErr := clientForProfile(cfg, configured); sideErr == nil {
			childRuntime.SideProvider = &usage.Provider{Inner: side, Tracker: tracker, Counter: counter, Category: "subagent-btw", AgentID: id}
		}
		if compactProvider, _, _, compactErr := clientForProfile(cfg, configured); compactErr == nil {
			childRuntime.Compactor = &compaction.Compactor{
				Provider:        &usage.Provider{Inner: compactProvider, Tracker: tracker, Counter: counter, Category: "subagent-compaction", AgentID: id},
				Model:           model,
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
		searcher := web.NewDDGS(cfg.Web.Python)
		searcher.Timeout = cfg.WebTimeout()
		approveSkill := func(ctx context.Context, request agent.PermissionRequest) (bool, error) {
			if !interactive {
				return false, errors.New("persistent skill changes require an interactive approval client")
			}
			return childPermissions.Broker().Approve(ctx, permissions.ApprovalInfo{ToolName: "skill", Arguments: string(request.Arguments), Reason: "persistent skill changes always require explicit approval"})
		}
		if err := tools.RegisterMilestone7(registry, tools.Milestone7Tools{
			FS: childFS, WorkDir: workDir, Skills: skillManager, Clarifications: childClarifications,
			Searcher: searcher, Fetcher: web.NewSafeFetcher(), Extractor: searcher,
			ApproveSkill: approveSkill, CacheTTL: cfg.WebCacheTTL(), Todo: todo,
		}); err != nil {
			return subagents.WorkerDeps{}, err
		}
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

func bindSubagentPersistence(manager *subagents.Manager, store *sessions.Store, sessionID string) {
	if manager == nil || store == nil {
		return
	}
	manager.SetPersist(func(event subagents.PersistedEvent) error {
		return store.Append(sessionID, sessions.Record{
			Type: event.Type, Content: event.Content, Output: event.Output, AgentID: event.AgentID,
		})
	})
}

// clientForProfile resolves a provider for any configured subagent profile.
func clientForProfile(cfg config.Config, profile config.Subagent) (agent.Provider, string, string, error) {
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
