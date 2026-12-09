// Package benchmark provides deterministic, local-only token measurements for
// FeatherAgent. It never calls a paid provider: scripted providers stand in for
// model responses, while the real runtime, tools and usage accounting run.
package benchmark

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/mcp"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/skills"
	"github.com/featheragent/featheragent/internal/subagents"
	"github.com/featheragent/featheragent/internal/tokens"
	"github.com/featheragent/featheragent/internal/tools"
	"github.com/featheragent/featheragent/internal/usage"
)

// CorePrompt and SoulPrompt are fixed fixtures used so results are reproducible.
// Real users replace these with ~/.config/featheragent/CORE.md and SOUL.md.
const (
	CorePrompt = `You are FeatherAgent, a terminal coding agent. Inspect the workspace before changing it, use the narrowest tool that completes the task, preserve user changes, and verify edits with the project's own checks. Never invent command output or test results. Ask only when a missing decision blocks progress. Keep final reports concise and name files and checks.`
	SoulPrompt = `Prefer plain language. Do not flatter. State uncertainty explicitly.`
)

// Step is one deterministic scripted model response.
type Step struct {
	Text      string
	Tool      string
	Arguments json.RawMessage
}

// RequestRecord is the local token estimate for one provider request.
type RequestRecord struct {
	Number int
	tokens.Breakdown
}

// ScriptProvider replays Steps in order. Once exhausted it returns a final
// answer so a workload cannot hang.
type ScriptProvider struct {
	mu          sync.Mutex
	steps       []Step
	counter     *tokens.Counter
	reportUsage bool
	next        int
	requests    []RequestRecord
	toolCalls   int
}

func NewScriptProvider(counter *tokens.Counter, steps []Step, reportUsage bool) *ScriptProvider {
	return &ScriptProvider{steps: append([]Step(nil), steps...), counter: counter, reportUsage: reportUsage}
}

func (p *ScriptProvider) Stream(ctx context.Context, req agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.mu.Lock()
	number := p.next
	p.next++
	step := Step{Text: "Done."}
	if number < len(p.steps) {
		step = p.steps[number]
	}
	breakdown := p.counter.Request("", req.Messages, req.Tools)
	p.requests = append(p.requests, RequestRecord{Number: number, Breakdown: breakdown})
	if step.Tool != "" {
		p.toolCalls++
	}
	p.mu.Unlock()

	out := make(chan agent.StreamEvent, 3)
	errs := make(chan error, 1)
	if step.Text != "" {
		out <- agent.StreamEvent{TextDelta: step.Text}
	}
	if step.Tool != "" {
		arguments := step.Arguments
		if len(arguments) == 0 {
			arguments = json.RawMessage(`{}`)
		}
		call := agent.ToolCall{ID: fmt.Sprintf("bench-call-%d", number+1), Name: step.Tool, Arguments: arguments}
		out <- agent.StreamEvent{ToolCall: &call}
	}
	if p.reportUsage {
		out <- agent.StreamEvent{Usage: &agent.Usage{
			InputTokens: 1000 + number, OutputTokens: 20 + number, CachedTokens: 400,
			CachedKnown: true, ReasoningKnown: true,
		}}
	}
	out <- agent.StreamEvent{Finish: true}
	close(out)
	close(errs)
	return out, errs
}

func (p *ScriptProvider) snapshot() ([]RequestRecord, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]RequestRecord(nil), p.requests...), p.toolCalls
}

// Harness owns one isolated workspace, registry and usage tracker.
type Harness struct {
	Dir        string
	Registry   *agent.Registry
	FS         *tools.FileSystem
	Process    *tools.ProcessManager
	Skills     *skills.Manager
	Subagents  *subagents.Manager
	MCP        *mcp.Manager
	Counter    *tokens.Counter
	Tracker    *usage.Tracker
	Prompt     string
	child      *ScriptProvider
	childTools *agent.Registry
	fsForChild *tools.FileSystem
}

type harnessOptions struct {
	mcpDefs    map[string]config.Integration
	mcpConnect func(context.Context, config.Integration) (*sdk.ClientSession, error)
}

func newHarness(t *testing.T, dir string, options harnessOptions) *Harness {
	t.Helper()
	registry, fs, process, err := tools.NewSystemRegistry(dir)
	if err != nil {
		t.Fatal(err)
	}
	todo, err := tools.NewTodoToolFor(dir, "bench")
	if err != nil {
		t.Fatal(err)
	}
	if err := tools.RegisterMilestone7(registry, tools.Milestone7Tools{FS: fs, WorkDir: dir, Todo: todo}); err != nil {
		t.Fatal(err)
	}
	store := sessions.NewStore(t.TempDir())
	if err := registry.Register(&tools.SessionSearchTool{Store: store, CurrentSession: "bench", ProjectDir: dir}); err != nil {
		t.Fatal(err)
	}
	skillManager, err := skills.NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	counter := tokens.New()
	tracker, err := usage.NewTracker(nil)
	if err != nil {
		t.Fatal(err)
	}
	tracker.SetSession("bench")
	h := &Harness{
		Dir: dir, Registry: registry, FS: fs, Process: process, Skills: skillManager,
		Counter: counter, Tracker: tracker,
	}
	h.MCP = mcp.NewManager(options.mcpDefs, registry, mcp.ManagerOptions{Registry: registry, Connect: options.mcpConnect})
	h.Subagents = subagents.NewManager(subagents.Options{
		Profiles:      map[string]subagents.Profile{"worker": {Description: "Deterministic worker for benchmark runs."}},
		MaxConcurrent: 2,
		Factory: func(profile subagents.Profile, id string) (subagents.WorkerDeps, error) {
			if h.child == nil {
				return subagents.WorkerDeps{}, fmt.Errorf("benchmark child script is not configured")
			}
			childRegistry, childFS, _, err := tools.NewSystemRegistry(dir)
			if err != nil {
				return subagents.WorkerDeps{}, err
			}
			h.childTools, h.fsForChild = childRegistry, childFS
			return subagents.WorkerDeps{Runtime: agent.Runtime{
				Provider: &usage.Provider{Inner: h.child, Tracker: tracker, Counter: counter, Category: "subagent", AgentID: id},
				Registry: childRegistry, Model: "mock", SystemPrompt: h.Prompt, Tokens: counter, Usage: tracker,
			}}, nil
		},
	})
	if err := registry.Register(&subagents.DelegateTool{Manager: h.Subagents}); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(&subagents.MessageTool{Manager: h.Subagents, Sender: "parent", Parent: true}); err != nil {
		t.Fatal(err)
	}
	h.Prompt = h.composePrompt()
	return h
}

func (h *Harness) composePrompt() string {
	parts := []string{CorePrompt, SoulPrompt}
	if index := h.Skills.Index(); index != "" {
		parts = append(parts, index)
	}
	if index := h.Subagents.Index(); index != "" {
		parts = append(parts, index)
	}
	if index := h.MCP.Index(); len(index) > 0 {
		parts = append(parts, strings.Join(index, "\n"))
	}
	return strings.Join(parts, "\n\n")
}

func (h *Harness) Close() {
	_ = h.Subagents.Close()
	if h.MCP != nil {
		h.MCP.Close()
	}
	_ = h.Process.Close()
}

// Scenario is one reproducible benchmark workload.
type Scenario struct {
	Name          string
	Input         string
	Steps         []Step
	ChildSteps    []Step
	History       []agent.Message
	ReportUsage   bool
	ContextWindow int
	CompactAt     float64
	KeepRecent    int
	MCPDefs       map[string]config.Integration
	MCPConnect    func(context.Context, config.Integration) (*sdk.ClientSession, error)
	Setup         func(*testing.T, *Harness) error
	Configure     func(*testing.T, *Harness, *agent.Runtime)
}

// Result is one workload's measured token outcome.
type Result struct {
	Workload         string
	MainRounds       int
	ToolCalls        int
	InputTokens      int
	UncachedTokens   int
	OutputTokens     int
	CachedTokens     int
	PromptTokens     int
	ToolTokens       int
	HistoryTokens    int
	ToolResultTokens int
	OverheadTokens   int
	EstimatedCalls   int
	ReportedCalls    int
	AuxCalls         int
	AuxByCategory    map[string]int
	PeakContext      int
	Initial          tokens.Breakdown
}

func RunScenario(t *testing.T, scenario Scenario) Result {
	t.Helper()
	dir := t.TempDir()
	options := harnessOptions{mcpDefs: scenario.MCPDefs, mcpConnect: scenario.MCPConnect}
	h := newHarness(t, dir, options)
	if scenario.Setup != nil {
		if err := scenario.Setup(t, h); err != nil {
			h.Close()
			t.Fatal(err)
		}
	}
	mainProvider := NewScriptProvider(h.Counter, scenario.Steps, scenario.ReportUsage)
	if len(scenario.ChildSteps) > 0 {
		h.child = NewScriptProvider(h.Counter, scenario.ChildSteps, scenario.ReportUsage)
	}
	runtime := agent.Runtime{
		Provider:      &usage.Provider{Inner: mainProvider, Tracker: h.Tracker, Counter: h.Counter, Category: "main"},
		Registry:      h.Registry,
		Model:         "mock",
		SystemPrompt:  h.Prompt,
		History:       scenario.History,
		ContextWindow: scenario.ContextWindow,
		CompactAt:     scenario.CompactAt,
		KeepRecent:    scenario.KeepRecent,
		Tokens:        h.Counter,
		Usage:         h.Tracker,
		OnTurnEnd:     h.MCP.EndTurn,
	}
	if scenario.Configure != nil {
		scenario.Configure(t, h, &runtime)
	}
	events, results := runtime.Run(context.Background(), scenario.Input)
	for range events {
	}
	result := <-results
	if result.Err != nil {
		h.Close()
		t.Fatalf("%s: runtime failed: %v", scenario.Name, result.Err)
	}
	// Let asynchronous workers finish before shutdown so their auxiliary usage
	// is measured rather than cancelled. A real parent may also finish its turn
	// before a worker reports.
	deadline := time.Now().Add(5 * time.Second)
	for h.Subagents.Active() > 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	h.Close()

	snapshot := h.Tracker.Snapshot(time.Now()).Session
	requests, toolCalls := mainProvider.snapshot()
	measurement := Result{
		Workload: scenario.Name, MainRounds: len(requests), ToolCalls: toolCalls,
		InputTokens: int(snapshot.InputTokens), UncachedTokens: int(snapshot.InputTokens - snapshot.CachedTokens),
		OutputTokens: int(snapshot.OutputTokens), CachedTokens: int(snapshot.CachedTokens),
		PromptTokens: int(snapshot.PromptTokens), ToolTokens: int(snapshot.ToolTokens), HistoryTokens: int(snapshot.HistoryTokens),
		ToolResultTokens: int(snapshot.ToolResultTokens), OverheadTokens: int(snapshot.OverheadTokens),
		EstimatedCalls: int(snapshot.EstimatedCalls), ReportedCalls: int(snapshot.ReportedCalls),
	}
	if len(requests) > 0 {
		measurement.Initial = requests[0].Breakdown
	}
	for _, request := range requests {
		if request.Total > measurement.PeakContext {
			measurement.PeakContext = request.Total
		}
	}
	if h.child != nil {
		childRequests, childCalls := h.child.snapshot()
		measurement.ToolCalls += childCalls
		for _, request := range childRequests {
			if request.Total > measurement.PeakContext {
				measurement.PeakContext = request.Total
			}
		}
	}
	measurement.AuxCalls = int(snapshot.Calls) - len(requests)
	if measurement.AuxCalls < 0 {
		measurement.AuxCalls = 0
	}
	if snapshot.InternalCalls != nil {
		measurement.AuxByCategory = make(map[string]int, len(snapshot.InternalCalls))
		for category, count := range snapshot.InternalCalls {
			measurement.AuxByCategory[category] = int(count)
		}
	}
	return measurement
}

// Overhead separates the static request prefix from conversation and tool output.
type Overhead struct {
	CorePrompt     int
	SoulPrompt     int
	SkillIndex     int
	SubagentIndex  int
	MCPIndex       int
	TotalPrompt    int
	ToolSchemas    int
	ToolTotal      int
	ToolByName     map[string]int
	MemoryInjected bool
}

func (h *Harness) Survey() Overhead {
	specs := h.Registry.Specs()
	prompt := h.composePrompt()
	breakdown := h.Counter.Request(prompt, nil, specs)
	overhead := Overhead{
		CorePrompt: h.Counter.CountText(CorePrompt), SoulPrompt: h.Counter.CountText(SoulPrompt),
		SkillIndex: h.Counter.CountText(h.Skills.Index()), SubagentIndex: h.Counter.CountText(h.Subagents.Index()),
		MCPIndex:    h.Counter.CountText(strings.Join(h.MCP.Index(), "\n")),
		TotalPrompt: breakdown.Prompt, ToolSchemas: breakdown.Tools, ToolTotal: breakdown.Total,
		ToolByName: map[string]int{},
	}
	for _, spec := range specs {
		encoded, _ := json.Marshal(spec)
		overhead.ToolByName[spec.Name] = h.Counter.CountText(string(encoded)) + 4
	}
	return overhead
}

func Survey(t *testing.T) Overhead {
	t.Helper()
	h := newHarness(t, t.TempDir(), harnessOptions{})
	defer h.Close()
	return h.Survey()
}

func FormatResult(result Result) string {
	aux := "none"
	if len(result.AuxByCategory) > 0 {
		parts := make([]string, 0, len(result.AuxByCategory))
		for category, count := range result.AuxByCategory {
			parts = append(parts, fmt.Sprintf("%s=%d", category, count))
		}
		sort.Strings(parts)
		aux = strings.Join(parts, ",")
	}
	return fmt.Sprintf("%-24s rounds=%-2d tools=%-2d input=%-6d output=%-4d peak=%-6d prompt=%-5d schemas=%-5d history=%-6d results=%-6d aux=%s",
		result.Workload, result.MainRounds, result.ToolCalls, result.InputTokens, result.OutputTokens,
		result.PeakContext, result.Initial.Prompt, result.Initial.Tools, result.HistoryTokens,
		result.ToolResultTokens, aux)
}

func WriteFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}
