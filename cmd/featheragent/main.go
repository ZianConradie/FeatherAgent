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
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/demo"
	"github.com/featheragent/featheragent/internal/permissions"
	"github.com/featheragent/featheragent/internal/providers/openai"
	"github.com/featheragent/featheragent/internal/service"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/tools"
	"github.com/featheragent/featheragent/internal/tui"
)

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
	flags := flag.NewFlagSet("featheragent", flag.ContinueOnError)
	flags.SetOutput(stderr)
	mock := flags.Bool("mock", false, "run the deterministic local demo (default)")
	live := flags.Bool("live", false, "use the configured OpenAI-compatible provider")
	list := flags.Bool("list-sessions", false, "list saved sessions")
	resumeID := flags.String("resume", "", "resume a saved session by ID")
	tuiMode := flags.Bool("tui", false, "launch the fullscreen terminal interface")
	demoMode := flags.Bool("demo", false, "show the safe, simulated TUI demo")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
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
		runtime, err := loadRuntime(session.Metadata.WorkingDir, *live, *tuiMode)
		if err != nil {
			return err
		}
		resumed, err := sessions.Resume(store, *resumeID, runtime)
		if err != nil {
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
	if *live && input == "" {
		return errors.New("provide a prompt for live mode")
	}
	runtime, err := loadRuntime(workingDir, *live, *tuiMode)
	if err != nil {
		return err
	}
	metadata, err := store.Create(workingDir)
	if err != nil {
		return err
	}
	runtimeSession := &sessions.Runtime{Agent: runtime, Store: store, Session: metadata}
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
			return candidate, strings.TrimSpace(strings.Join(args[1:], " "))
		}
	}
	return "", strings.TrimSpace(strings.Join(args, " "))
}

func mockRuntime(workingDir string) (agent.Runtime, error) {
	registry, _, manager, err := tools.NewSystemRegistry(workingDir)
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
	demoRegistry, err := agent.NewRegistry(demoTool{})
	if err != nil {
		return agent.Runtime{}, err
	}
	provider := &mockProvider{tools: demoRegistry.Specs()}
	// The mock provider runs a fixed, harmless script; bypass mode keeps the
	// deterministic CLI demo working without an approval surface.
	return agent.Runtime{Provider: provider, Registry: registry, Model: "mock", Authorizer: permissions.New(permissions.ModeBypass), Close: manager.Close}, nil
}

func loadRuntime(workingDir string, live, interactive bool) (agent.Runtime, error) {
	var runtime agent.Runtime
	var err error
	if live {
		cfg, loadErr := config.Load(workingDir)
		if loadErr != nil {
			return agent.Runtime{}, loadErr
		}
		runtime, err = configuredRuntime(cfg)
		if err != nil {
			return agent.Runtime{}, err
		}
		registry, _, manager, err := tools.NewSystemRegistry(workingDir, cfg.RTK.Path)
		if err != nil {
			return agent.Runtime{}, err
		}
		configureTerminal(regTool(registry, "terminal"), cfg)
		if provider, model, effort, err := roleClient(cfg, "service_check"); err == nil {
			manager.Classifier = &service.ModelClassifier{Provider: provider, Model: model, Effort: effort}
		}
		runtime.Registry = registry
		runtime.Close = manager.Close

		mode, err := permissions.ParseMode(cfg.PermissionMode())
		if err != nil {
			return agent.Runtime{}, err
		}
		permissionsManager := permissions.New(mode)
		if mode == permissions.ModeAuto {
			if provider, model, effort, err := roleClient(cfg, "permissions"); err == nil {
				permissionsManager.SetClassifier(&permissions.ModelClassifier{Provider: provider, Model: model, Effort: effort})
			}
		}
		if interactive {
			permissionsManager.SetPrompter(permissionsManager.Broker())
		}
		if terminal, ok := regTool(registry, "terminal").(*tools.TerminalTool); ok {
			terminal.PlanMode = func() bool { return permissionsManager.Mode() == permissions.ModePlan }
		}
		runtime.Authorizer = permissionsManager
	} else {
		runtime, err = mockRuntime(workingDir)
		if err != nil {
			return agent.Runtime{}, err
		}
	}

	prompt, err := config.LoadPrompt()
	if err != nil {
		return agent.Runtime{}, err
	}
	runtime.SystemPrompt = prompt
	return runtime, nil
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

func configuredRuntime(cfg config.Config) (agent.Runtime, error) {
	provider, model, effort, err := roleClient(cfg, "main")
	if err != nil {
		return agent.Runtime{}, err
	}
	return agent.Runtime{Provider: provider, Model: model, Effort: effort}, nil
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
