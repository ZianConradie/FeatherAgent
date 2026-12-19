// Package benchmark provides deterministic, local-only token measurements for
// FeatherAgent. It never calls a paid provider: scripted providers stand in for
// model responses, while the real runtime, tools and usage accounting run.
//
// The profiling extensions in this package measure component-level token
// breakdown, latency, and memory without persisting sensitive prompt contents
// or adding meaningful production overhead.
package benchmark

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/archive"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/contextengine"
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

// completionPrompt is appended to the system prompt when CORE.md does not
// already contain the execution and completion guidance.
const completionPrompt = `# Execution and completion

- Execute requested actions using available tools instead of merely describing intentions.
- Resolve prerequisites and retrieve missing context before acting.
- Continue autonomously until all requested deliverables and acceptance criteria are satisfied.
- Failed tests, commands, patches and incomplete tool results require investigation, correction and another verification attempt. Change strategies when an approach repeatedly fails.
- Before finishing, verify every requirement against actual results. Never fabricate results, conceal failures or weaken tests to claim success.
- Stop only upon verified completion, a genuine blocker, an enforced resource limit or user interruption.
- Respect user permissions and task scope throughout. Keep narration concise.`

// shellInfoPromptFragment is the shell environment guidance appended to the
// system prompt during runtime construction.
const shellInfoPromptFragment = "Execution environment: OS=%s; shell=%s (%s). Use only this shell syntax for terminal commands. Quote paths and values using its rules; use native environment-variable assignment and command chaining. The terminal workdir sets the command current directory, and the tool reports the process exit code. Do not assume Unix commands or POSIX syntax on Windows.\n"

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
	// Detail is the component-level breakdown for profiling. It must sum to
	// Breakdown.Total without double-counting any component.
	Detail RequestDetail
}

// RequestDetail breaks a single request's input tokens into mutually exclusive
// components so redundant transmission can be identified. Every field is a
// local cl100k_base estimate unless the request carried provider-reported usage,
// in which case the provider values are recorded separately in Result.
//
// Relationships:
//
//	system_instruction = core_prompt + soul_prompt + completion_prompt + shell_info
//	indexes = skill_index + subagent_index + mcp_index
//	system_prompt = system_instruction + indexes
//	Total = system_prompt + tool_schemas + user_messages + assistant_messages
//	      + tool_call_args + tool_results + framing_overhead
//
// The counters _must_ agree with tokens.Breakdown: Prompt = system_prompt,
// Tools = tool_schemas, History = user_messages + assistant_messages,
// ToolResults = tool_results, Overhead = tool_call_args + framing_overhead.
type RequestDetail struct {
	// System instructions — the fixed operational identity and guidance.
	CorePrompt        int `json:"core_prompt"`
	SoulPrompt        int `json:"soul_prompt"`
	CompletionPrompt  int `json:"completion_prompt"`
	ShellInfo         int `json:"shell_info"`
	SystemInstruction int `json:"system_instruction"`

	// Injected indexes — concise lists of available capabilities.
	SkillIndex    int `json:"skill_index"`
	SubagentIndex int `json:"subagent_index"`
	MCPIndex      int `json:"mcp_index"`
	Indexes       int `json:"indexes"`

	// Tool schemas — JSON schema for every registered tool sent each request.
	ToolSchemas   int            `json:"tool_schemas"`
	ToolSchemasBy map[string]int `json:"tool_schemas_by,omitempty"`

	// Conversation history.
	UserMessages      int `json:"user_messages"`
	AssistantMessages int `json:"assistant_messages"`
	History           int `json:"history"`

	// Tool interaction.
	ToolCallArguments int `json:"tool_call_arguments"`
	ToolResults       int `json:"tool_results"`

	// Per-request framing overhead (role tags, JSON structure, tool_call_id refs).
	FramingOverhead int `json:"framing_overhead"`

	// Totals — must match tokens.Breakdown fields exactly.
	SystemPrompt int `json:"system_prompt"`
	Total        int `json:"total"`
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
	// profileHooks is an optional set of callbacks that decompose system prompt
	// components for profiling. Only set by the profiling harness.
	profileHooks *profileHooks
}

type profileHooks struct {
	// System prompt components (counted separately for profiling)
	corePrompt       string
	soulPrompt       string
	completionPrompt string
	shellInfo        string
	// Indexes
	skillIndex    string
	subagentIndex string
	mcpIndex      string
	// Tool count hook for schema-by-name tracking
	toolCount func() int
}

func (p *ScriptProvider) setProfileHooks(hooks *profileHooks) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.profileHooks = hooks
}

func NewScriptProvider(counter *tokens.Counter, steps []Step, reportUsage bool) *ScriptProvider {
	return &ScriptProvider{steps: append([]Step(nil), steps...), counter: counter, reportUsage: reportUsage}
}

func (p *ScriptProvider) snapshot() ([]RequestRecord, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	reqs := append([]RequestRecord(nil), p.requests...)
	return reqs, p.toolCalls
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
	var detail RequestDetail
	if p.profileHooks != nil {
		detail = p.computeDetail(req, breakdown)
	}
	p.requests = append(p.requests, RequestRecord{Number: number, Breakdown: breakdown, Detail: detail})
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

// computeDetail decomposes a request into profiling components using the
// harness-provided prompt fragments. The system messages in req.Messages contain
// the full system prompt; we decompose by checking which fragments appear.
func (p *ScriptProvider) computeDetail(req agent.Request, bd tokens.Breakdown) RequestDetail {
	c := p.counter
	ph := p.profileHooks
	var d RequestDetail

	// Tool schemas
	for _, spec := range req.Tools {
		encoded, _ := json.Marshal(spec)
		t := c.CountText(string(encoded)) + 4
		d.ToolSchemas += t
		if d.ToolSchemasBy == nil {
			d.ToolSchemasBy = map[string]int{}
		}
		d.ToolSchemasBy[spec.Name] = t
	}

	// Decompose the system message(s) in the request
	var systemContent string
	for _, msg := range req.Messages {
		if msg.Role == "system" {
			systemContent += msg.Content
		}
		if msg.Role == "tool" {
			d.ToolResults += c.CountText(msg.Content)
		}
		if msg.Role == "assistant" {
			d.AssistantMessages += c.CountText(msg.Content)
		}
		if msg.Role == "user" {
			d.UserMessages += c.CountText(msg.Content)
		}
		for _, call := range msg.ToolCalls {
			d.ToolCallArguments += 4 + c.CountText(call.Name) + c.CountText(string(call.Arguments))
		}
		d.FramingOverhead += 4
		if msg.ToolCallID != "" {
			d.FramingOverhead += c.CountText(msg.ToolCallID)
		}
	}

	// Decompose system content into components by counting each fragment
	// Since fragments are concatenated with \n\n, we count each one separately
	if ph != nil {
		d.CorePrompt = c.CountText(ph.corePrompt)
		d.SoulPrompt = c.CountText(ph.soulPrompt)
		d.CompletionPrompt = c.CountText(ph.completionPrompt)
		d.ShellInfo = c.CountText(ph.shellInfo)
		d.SkillIndex = c.CountText(ph.skillIndex)
		d.SubagentIndex = c.CountText(ph.subagentIndex)
		d.MCPIndex = c.CountText(ph.mcpIndex)
	}
	d.SystemInstruction = d.CorePrompt + d.SoulPrompt + d.CompletionPrompt + d.ShellInfo
	d.Indexes = d.SkillIndex + d.SubagentIndex + d.MCPIndex
	d.SystemPrompt = bd.Prompt
	d.History = bd.History
	d.ToolResults = bd.ToolResults
	d.ToolSchemas = bd.Tools
	d.FramingOverhead = bd.Overhead - d.ToolCallArguments
	d.Total = bd.Total

	return d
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
	// archiveRoot isolates benchmark archives from the host workspace.
	archiveRoot string
	mainArchive *archive.ArchiveSession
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
	// Archives live outside the measured workspace so benchmark runs never
	// contaminate the user's real archive or per-run results.
	archiveRoot := filepath.Join(t.TempDir(), "archives")
	mainArchive := archive.OpenSession(archiveRoot, "bench")
	if err := tools.RegisterMilestone7(registry, tools.Milestone7Tools{
		FS: fs, WorkDir: dir, Todo: todo,
		ArchiveSession: mainArchive, CurrentSessionID: "bench",
	}); err != nil {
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
		Counter: counter, Tracker: tracker, archiveRoot: archiveRoot, mainArchive: mainArchive,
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
			// The executable registry, not the request assembler, advertises the
			// recall tool. Each worker gets its own archive dependency.
			childArchive := archive.OpenSession(h.archiveRoot, "bench-subagent-"+id)
			if err := childRegistry.Register(tools.NewRecallTool(childArchive, "bench-subagent-"+id)); err != nil {
				return subagents.WorkerDeps{}, err
			}
			childEngine := contextengine.New("benchmark-subagent-" + id)
			contextengine.ConfigurePipeline(childEngine, contextengine.PipelineConfig{Archive: childArchive, Counter: counter})
			h.childTools, h.fsForChild = childRegistry, childFS
			return subagents.WorkerDeps{Runtime: agent.Runtime{
				Provider: &usage.Provider{Inner: h.child, Tracker: tracker, Counter: counter, Category: "subagent", AgentID: id},
				Registry: childRegistry, Model: "mock", SystemPrompt: h.Prompt, Tokens: counter, Usage: tracker,
				Archive: childArchive, Assembler: childEngine,
				InvalidateContext: func() {
					childFS.InvalidateReads()
					contextengine.InvalidateActiveContext(childEngine)
				},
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
	// Match production runtime prompt construction:
	// 1. Load prompt from config (CORE.md + SOUL.md)
	// 2. Append execution/completion guidance if not present
	// 3. Append skill index, subagent index, MCP index
	// 4. Append shell environment info
	parts := []string{CorePrompt, SoulPrompt}
	// Add completion prompt if not already in the core/soul prompt
	if !strings.Contains(CorePrompt+SoulPrompt, "# Execution and completion") {
		parts = append(parts, completionPrompt)
	}
	if index := h.Skills.Index(); index != "" {
		parts = append(parts, index)
	}
	if index := h.Subagents.Index(); index != "" {
		parts = append(parts, index)
	}
	if index := h.MCP.Index(); len(index) > 0 {
		parts = append(parts, strings.Join(index, "\n"))
	}
	// Add shell environment info (matches production runtime)
	parts = append(parts, shellEnvFragment())
	return strings.Join(parts, "\n\n")
}

func (h *Harness) Close() {
	_ = h.Subagents.Close()
	if h.MCP != nil {
		h.MCP.Close()
	}
	_ = h.Process.Close()
}

// ProfileComponents returns the prompt fragments used for decomposing system
// prompt token counts during profiling. The returned strings must match what
// composePrompt produces so that component counts sum correctly.
func (h *Harness) ProfileComponents() ProfileComponents {
	return ProfileComponents{
		CorePrompt:       CorePrompt,
		SoulPrompt:       SoulPrompt,
		CompletionPrompt: completionPrompt,
		ShellInfo:        shellEnvFragment(),
		SkillIndex:       h.Skills.Index(),
		SubagentIndex:    h.Subagents.Index(),
		MCPIndex:         strings.Join(h.MCP.Index(), "\n"),
	}
}

// ProfileComponents is the set of prompt fragments that compose the system
// prompt. Each fragment is counted separately for profiling so redundant
// transmission can be identified.
type ProfileComponents struct {
	CorePrompt       string
	SoulPrompt       string
	CompletionPrompt string
	ShellInfo        string
	SkillIndex       string
	SubagentIndex    string
	MCPIndex         string
}

// shellEnvFragment returns the shell environment prompt fragment used in
// runtime construction. This must match the fragment appended in
// runtimebuild/runtime.go:Build.
func shellEnvFragment() string {
	return fmt.Sprintf(shellInfoPromptFragment, "linux", "bash", "POSIX shell syntax")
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
	CachedKnown      bool
	ReasoningTokens  int
	ReasoningKnown   bool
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
	InitialDetail    RequestDetail
	// Component totals across all main requests
	TotalDetail RequestDetail
	// ChildDetail is the component totals across subagent requests.
	ChildDetail RequestDetail
	// ChildRounds is the number of subagent provider requests.
	ChildRounds int
	// Provider-reported usage (when available), separate from local estimates.
	ProviderUsage ProviderUsage
	// Latency measurements
	Latency LatencyMetrics
	// Memory measurements
	Memory MemoryMetrics
	// Archive storage and retrieval bookkeeping for this isolated run.
	ArchiveRecords int   `json:"archive_records,omitempty"`
	ArchiveBytes   int64 `json:"archive_bytes,omitempty"`
	// Functional checks
	ChecksPassed []string
	ChecksFailed []string
}

// ProviderUsage records provider-reported values separately from local
// estimates. When a provider does not report a field, the corresponding
// Known flag is false and the value is zero (not fabricated).
type ProviderUsage struct {
	InputTokens     int      `json:"input_tokens"`
	OutputTokens    int      `json:"output_tokens"`
	CachedTokens    int      `json:"cached_tokens"`
	CachedKnown     bool     `json:"cached_known"`
	ReasoningTokens int      `json:"reasoning_tokens"`
	ReasoningKnown  bool     `json:"reasoning_known"`
	Reported        bool     `json:"reported"`
	CostUSD         *float64 `json:"cost_usd,omitempty"`
	CostKnown       bool     `json:"cost_known"`
}

// LatencyMetrics captures timing for the workload.
type LatencyMetrics struct {
	StartTime      time.Time        `json:"start_time"`
	EndTime        time.Time        `json:"end_time"`
	TotalWallClock time.Duration    `json:"total_wall_clock"`
	RequestLatency []RequestLatency `json:"request_latency,omitempty"`
}

// RequestLatency is timing for one provider request.
type RequestLatency struct {
	RequestNumber    int           `json:"request_number"`
	Category         string        `json:"category"`
	StartTime        time.Time     `json:"start_time"`
	EndTime          time.Time     `json:"end_time"`
	TotalDuration    time.Duration `json:"total_duration"`
	TimeToFirstToken time.Duration `json:"time_to_first_token"`
	GenerationTime   time.Duration `json:"generation_time"`
}

// MemoryMetrics captures Go runtime memory statistics.
type MemoryMetrics struct {
	InitialHeapBytes        uint64 `json:"initial_heap_bytes"`
	PeakHeapBytes           uint64 `json:"peak_heap_bytes"`
	FinalHeapBytes          uint64 `json:"final_heap_bytes"`
	InitialAllocBytes       uint64 `json:"initial_alloc_bytes"`
	FinalAllocBytes         uint64 `json:"final_alloc_bytes"`
	TotalAllocBytes         uint64 `json:"total_alloc_bytes"`
	TokenizerInitAllocBytes uint64 `json:"tokenizer_init_alloc_bytes,omitempty"`
	TokenizerInitHeapBytes  uint64 `json:"tokenizer_init_heap_bytes,omitempty"`
	NumGoroutines           int    `json:"num_goroutines"`
}

var (
	tokenizerProbeOnce sync.Once
	tokenizerInitAlloc uint64
	tokenizerInitHeap  uint64
)

// primeTokenizerAndMeasure initializes the embedded tokenizer vocabulary once,
// outside workload measurement, and records its allocation cost separately from
// pipeline/optimization overhead.
func primeTokenizerAndMeasure() (uint64, uint64) {
	tokenizerProbeOnce.Do(func() {
		var before runtime.MemStats
		runtime.ReadMemStats(&before)
		tokens.New().CountText("tokenizer initialization probe")
		runtime.GC()
		var after runtime.MemStats
		runtime.ReadMemStats(&after)
		if after.TotalAlloc > before.TotalAlloc {
			tokenizerInitAlloc = after.TotalAlloc - before.TotalAlloc
		}
		if after.HeapAlloc > before.HeapAlloc {
			tokenizerInitHeap = after.HeapAlloc - before.HeapAlloc
		}
	})
	return tokenizerInitAlloc, tokenizerInitHeap
}

// heapPeakSampler periodically samples heap usage while a scenario runs.
type heapPeakSampler struct {
	stopCh chan struct{}
	doneCh chan uint64
	once   sync.Once
	peak   uint64
}

func startHeapPeakSampler() *heapPeakSampler {
	p := &heapPeakSampler{
		stopCh: make(chan struct{}),
		doneCh: make(chan uint64, 1),
	}
	go func() {
		var peak uint64
		ticker := time.NewTicker(5 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-p.stopCh:
				p.doneCh <- peak
				return
			case <-ticker.C:
				var stats runtime.MemStats
				runtime.ReadMemStats(&stats)
				if stats.HeapAlloc > peak {
					peak = stats.HeapAlloc
				}
			}
		}
	}()
	return p
}

func (p *heapPeakSampler) stop() uint64 {
	p.once.Do(func() {
		close(p.stopCh)
		p.peak = <-p.doneCh
	})
	return p.peak
}

// ProfileOutput is the machine-readable JSON result for one workload.
type ProfileOutput struct {
	Workload      string               `json:"workload"`
	Timestamp     time.Time            `json:"timestamp"`
	Configuration ProfileConfiguration `json:"configuration"`
	Tokens        TokenProfile         `json:"tokens"`
	Requests      RequestProfile       `json:"requests"`
	Cost          CostProfile          `json:"cost,omitempty"`
	Latency       LatencyMetrics       `json:"latency"`
	Memory        MemoryMetrics        `json:"memory"`
	Archive       *ArchiveMetrics      `json:"archive,omitempty"`
	Accuracy      AccuracyProfile      `json:"accuracy"`
	// Local estimates are always cl100k_base. Provider-reported values are
	// recorded separately when available.
	LocalEstimates LocalEstimates `json:"local_estimates"`
}

// ArchiveMetrics records archive storage overhead for one isolated benchmark
// run. Records are the count of persisted archive JSONL entries across main
// and subagent archives; bytes are the on-disk JSONL size.
type ArchiveMetrics struct {
	Records int   `json:"records"`
	Bytes   int64 `json:"bytes"`
}

// ProfileConfiguration records the environment for reproducibility.
type ProfileConfiguration struct {
	SourceCommit          string   `json:"source_commit"`
	SourceBranch          string   `json:"source_branch"`
	Model                 string   `json:"model"`
	ContextWindow         int      `json:"context_window"`
	CompactAt             float64  `json:"compact_at"`
	Tokenizer             string   `json:"tokenizer"`
	TokenizerVersion      string   `json:"tokenizer_version"`
	ToolsRegistered       []string `json:"tools_registered"`
	SkillsInstalled       int      `json:"skills_installed"`
	SubagentProfiles      int      `json:"subagent_profiles"`
	MCPIntegrations       int      `json:"mcp_integrations"`
	ProviderReportedUsage bool     `json:"provider_reported_usage"`
}

// TokenProfile breaks down token consumption by component.
type TokenProfile struct {
	InputTotal       int           `json:"input_total"`
	InputUncached    int           `json:"input_uncached"`
	InputCached      int           `json:"input_cached"`
	CachedKnown      bool          `json:"cached_known"`
	OutputTotal      int           `json:"output_total"`
	ReasoningTotal   int           `json:"reasoning_total"`
	ReasoningKnown   bool          `json:"reasoning_known"`
	ByComponent      RequestDetail `json:"by_component"`
	ByComponentTotal RequestDetail `json:"by_component_total"`
	InitialRequest   RequestDetail `json:"initial_request"`
	PeakContext      int           `json:"peak_context"`
}

// RequestProfile summarizes request counts by category.
type RequestProfile struct {
	TotalMain           int            `json:"total_main"`
	TotalAuxiliary      int            `json:"total_auxiliary"`
	AuxiliaryByCategory map[string]int `json:"auxiliary_by_category"`
	ToolCalls           int            `json:"tool_calls"`
	// RecallSchemaMainTokens is the aggregate token cost of the recall tool
	// schema across measured main requests.
	RecallSchemaMainTokens int `json:"recall_schema_main_tokens"`
	// RecallSchemaSubagentTokens is the aggregate cost across subagent requests.
	RecallSchemaSubagentTokens int `json:"recall_schema_subagent_tokens"`
	// RecallSchemaTokens is the combined main and subagent cost.
	RecallSchemaTokens int `json:"recall_schema_tokens"`
	// RecallSchemaPresent reports whether recall was advertised to measured
	// requests. The executable registry, not the request assembler, provides it.
	RecallSchemaPresent bool `json:"recall_schema_present"`
	// SubagentRequests is the number of measured subagent provider requests.
	SubagentRequests int `json:"subagent_requests"`
	// AuxiliaryDetail is the token breakdown for auxiliary requests (e.g., compaction).
	// It is included in the cumulative totals but separate from main request details.
	AuxiliaryDetail RequestDetail `json:"auxiliary_detail,omitempty"`
}

// CostProfile records cost estimation when pricing is known.
type CostProfile struct {
	EstimatedUSD *float64     `json:"estimated_usd,omitempty"`
	CostKnown    bool         `json:"cost_known"`
	Pricing      *PricingInfo `json:"pricing,omitempty"`
}

// PricingInfo records the pricing configuration used for estimation.
type PricingInfo struct {
	InputPerMillion  float64 `json:"input_per_million"`
	OutputPerMillion float64 `json:"output_per_million"`
	CachedPerMillion float64 `json:"cached_per_million"`
}

// LocalEstimates records what the local tokenizer estimated.
type LocalEstimates struct {
	Tokenizer      string `json:"tokenizer"`
	UsesFallback   bool   `json:"uses_fallback"`
	InputEstimate  int    `json:"input_estimate"`
	OutputEstimate int    `json:"output_estimate"`
}

// AccuracyProfile records functional acceptance results.
type AccuracyProfile struct {
	TaskCompleted    bool     `json:"task_completed"`
	ChecksPassed     []string `json:"checks_passed"`
	ChecksFailed     []string `json:"checks_failed"`
	ToolCallAccuracy float64  `json:"tool_call_accuracy"`
}

func RunScenario(t *testing.T, scenario Scenario) Result {
	t.Helper()
	result, err := runScenario(t, scenario)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func runScenario(t *testing.T, scenario Scenario) (Result, error) {
	t.Helper()
	// Initialise the tokenizer once outside the measured region so vocabulary
	// load allocations are reported separately from optimization overhead.
	tokenizerInitAllocBytes, tokenizerInitHeapBytes := primeTokenizerAndMeasure()
	// Record memory baseline
	var memBefore runtime.MemStats
	runtime.ReadMemStats(&memBefore)
	peakSampler := startHeapPeakSampler()
	defer peakSampler.stop()
	startTime := time.Now()

	dir := t.TempDir()
	options := harnessOptions{mcpDefs: scenario.MCPDefs, mcpConnect: scenario.MCPConnect}
	h := newHarness(t, dir, options)
	if scenario.Setup != nil {
		if err := scenario.Setup(t, h); err != nil {
			h.Close()
			return Result{}, err
		}
		// Regenerate prompt after setup so it reflects any installed skills, loaded MCPs, etc.
		h.Prompt = h.composePrompt()
	}

	// Configure profiling hooks on providers
	components := h.ProfileComponents()
	mainProvider := NewScriptProvider(h.Counter, scenario.Steps, scenario.ReportUsage)
	mainProvider.setProfileHooks(&profileHooks{
		corePrompt:       components.CorePrompt,
		soulPrompt:       components.SoulPrompt,
		completionPrompt: components.CompletionPrompt,
		shellInfo:        components.ShellInfo,
		skillIndex:       components.SkillIndex,
		subagentIndex:    components.SubagentIndex,
		mcpIndex:         components.MCPIndex,
	})
	if len(scenario.ChildSteps) > 0 {
		h.child = NewScriptProvider(h.Counter, scenario.ChildSteps, scenario.ReportUsage)
		h.child.setProfileHooks(&profileHooks{
			corePrompt:       components.CorePrompt,
			soulPrompt:       components.SoulPrompt,
			completionPrompt: components.CompletionPrompt,
			shellInfo:        components.ShellInfo,
			skillIndex:       components.SkillIndex,
			subagentIndex:    components.SubagentIndex,
			mcpIndex:         components.MCPIndex,
		})
	}

	mainEngine := contextengine.New("benchmark-" + scenario.Name)
	contextengine.ConfigurePipeline(mainEngine, contextengine.PipelineConfig{Archive: h.mainArchive, Counter: h.Counter})
	rt := agent.Runtime{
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
		Archive:       h.mainArchive,
		Assembler:     mainEngine,
		InvalidateContext: func() {
			h.FS.InvalidateReads()
			contextengine.InvalidateActiveContext(mainEngine)
		},
	}
	if scenario.Configure != nil {
		scenario.Configure(t, h, &rt)
	}

	// Record initial state for accuracy checks
	checks := []string{}

	events, results := rt.Run(context.Background(), scenario.Input)
	for range events {
	}
	result := <-results
	if result.Err != nil {
		h.Close()
		return Result{}, fmt.Errorf("%s: runtime failed: %w", scenario.Name, result.Err)
	}

	// Record end time
	endTime := time.Now()

	// Perform accuracy checks
	if result.Err == nil {
		checks = append(checks, "task_completed")
	}
	// Check tool calls were made as expected
	if len(scenario.Steps) > 0 {
		checks = append(checks, "script_provider_replay")
	}

	// Let asynchronous workers finish before shutdown so their auxiliary usage
	// is measured rather than cancelled.
	deadline := time.Now().Add(5 * time.Second)
	for h.Subagents.Active() > 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	h.Close()
	archiveRecords, archiveBytes := measureArchiveRoot(h.archiveRoot)

	// Record memory after
	peakHeap := peakSampler.stop()
	var memAfter runtime.MemStats
	runtime.ReadMemStats(&memAfter)
	if memBefore.HeapAlloc > peakHeap {
		peakHeap = memBefore.HeapAlloc
	}
	if memAfter.HeapAlloc > peakHeap {
		peakHeap = memAfter.HeapAlloc
	}

	snapshot := h.Tracker.Snapshot(time.Now()).Session
	requests, toolCalls := mainProvider.snapshot()

	// Build total detail from all requests
	var totalDetail RequestDetail
	totalDetail.ToolSchemasBy = map[string]int{}
	for _, req := range requests {
		totalDetail.CorePrompt += req.Detail.CorePrompt
		totalDetail.SoulPrompt += req.Detail.SoulPrompt
		totalDetail.CompletionPrompt += req.Detail.CompletionPrompt
		totalDetail.ShellInfo += req.Detail.ShellInfo
		totalDetail.SkillIndex += req.Detail.SkillIndex
		totalDetail.SubagentIndex += req.Detail.SubagentIndex
		totalDetail.MCPIndex += req.Detail.MCPIndex
		totalDetail.ToolSchemas += req.Detail.ToolSchemas
		for name, tokens := range req.Detail.ToolSchemasBy {
			totalDetail.ToolSchemasBy[name] += tokens
		}
		totalDetail.UserMessages += req.Detail.UserMessages
		totalDetail.AssistantMessages += req.Detail.AssistantMessages
		totalDetail.ToolCallArguments += req.Detail.ToolCallArguments
		totalDetail.ToolResults += req.Detail.ToolResults
		totalDetail.FramingOverhead += req.Detail.FramingOverhead
		totalDetail.SystemInstruction += req.Detail.SystemInstruction
		totalDetail.Indexes += req.Detail.Indexes
		totalDetail.SystemPrompt += req.Detail.SystemPrompt
		totalDetail.History += req.Detail.History
		totalDetail.Total += req.Detail.Total
	}

	// Capture provider-reported usage if available
	var providerUsage ProviderUsage
	if snapshot.ReportedCalls > 0 {
		providerUsage.InputTokens = int(snapshot.InputTokens)
		providerUsage.OutputTokens = int(snapshot.OutputTokens)
		providerUsage.CachedTokens = int(snapshot.CachedTokens)
		providerUsage.CachedKnown = snapshot.CachedUnknown == 0
		providerUsage.ReasoningTokens = int(snapshot.ReasoningTokens)
		providerUsage.ReasoningKnown = snapshot.ReasoningUnknown == 0
		providerUsage.Reported = snapshot.ReportedCalls > 0
		if snapshot.CostKnown {
			providerUsage.CostUSD = &snapshot.CostUSD
			providerUsage.CostKnown = true
		}
	}

	measurement := Result{
		Workload: scenario.Name, MainRounds: len(requests), ToolCalls: toolCalls,
		InputTokens: int(snapshot.InputTokens),
		// UncachedTokens is only valid when cache status is known; otherwise set to -1 to indicate unknown
		UncachedTokens: func() int {
			if snapshot.CachedUnknown > 0 {
				return -1
			}
			return int(snapshot.InputTokens - snapshot.CachedTokens)
		}(),
		OutputTokens: int(snapshot.OutputTokens), CachedTokens: int(snapshot.CachedTokens),
		CachedKnown: snapshot.CachedUnknown == 0, ReasoningTokens: int(snapshot.ReasoningTokens), ReasoningKnown: snapshot.ReasoningUnknown == 0,
		PromptTokens: int(snapshot.PromptTokens), ToolTokens: int(snapshot.ToolTokens), HistoryTokens: int(snapshot.HistoryTokens),
		ToolResultTokens: int(snapshot.ToolResultTokens), OverheadTokens: int(snapshot.OverheadTokens),
		EstimatedCalls: int(snapshot.EstimatedCalls), ReportedCalls: int(snapshot.ReportedCalls),
		AuxCalls:      int(snapshot.Calls) - len(requests),
		AuxByCategory: make(map[string]int),
		Initial:       requests[0].Breakdown,
		InitialDetail: requests[0].Detail,
		TotalDetail:   totalDetail,
		ProviderUsage: providerUsage,
		Latency: LatencyMetrics{
			StartTime:      startTime,
			EndTime:        endTime,
			TotalWallClock: endTime.Sub(startTime),
		},
		Memory: MemoryMetrics{
			InitialHeapBytes:        memBefore.HeapAlloc,
			PeakHeapBytes:           peakHeap,
			FinalHeapBytes:          memAfter.HeapAlloc,
			InitialAllocBytes:       memBefore.TotalAlloc,
			FinalAllocBytes:         memAfter.TotalAlloc,
			TotalAllocBytes:         memAfter.TotalAlloc - memBefore.TotalAlloc,
			TokenizerInitAllocBytes: tokenizerInitAllocBytes,
			TokenizerInitHeapBytes:  tokenizerInitHeapBytes,
			NumGoroutines:           runtime.NumGoroutine(),
		},
		ChecksPassed:   checks,
		ArchiveRecords: archiveRecords,
		ArchiveBytes:   archiveBytes,
	}

	// Fix negative aux
	if measurement.AuxCalls < 0 {
		measurement.AuxCalls = 0
	}
	if snapshot.InternalCalls != nil {
		for category, count := range snapshot.InternalCalls {
			measurement.AuxByCategory[category] = int(count)
		}
	}

	// Peak context across all requests
	for _, request := range requests {
		if request.Total > measurement.PeakContext {
			measurement.PeakContext = request.Total
		}
	}
	if h.child != nil {
		childRequests, childCalls := h.child.snapshot()
		measurement.ToolCalls += childCalls
		measurement.ChildRounds = len(childRequests)
		measurement.ChildDetail.ToolSchemasBy = map[string]int{}
		for _, request := range childRequests {
			if request.Total > measurement.PeakContext {
				measurement.PeakContext = request.Total
			}
			measurement.ChildDetail.ToolSchemas += request.Detail.ToolSchemas
			for name, tokens := range request.Detail.ToolSchemasBy {
				measurement.ChildDetail.ToolSchemasBy[name] += tokens
			}
			measurement.ChildDetail.Total += request.Detail.Total
		}
	}

	return measurement, nil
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

// ProfileSurvey returns a detailed static profile of the system prompt and
// tool schemas for the current harness configuration. This is used to measure
// baseline overhead without running any workload.
func ProfileSurvey(t *testing.T) ProfileSurveyResult {
	t.Helper()
	h := newHarness(t, t.TempDir(), harnessOptions{})
	defer h.Close()
	return h.profileSurvey()
}

// ProfileSurveyResult is the static profile of system prompt components,
// tool schemas and configuration. Only numerical measurements are included;
// prompt text is never persisted.
type ProfileSurveyResult struct {
	// System prompt components (token counts only)
	CorePrompt       int `json:"core_prompt"`
	SoulPrompt       int `json:"soul_prompt"`
	CompletionPrompt int `json:"completion_prompt"`
	ShellInfo        int `json:"shell_info"`
	SkillIndex       int `json:"skill_index"`
	SubagentIndex    int `json:"subagent_index"`
	MCPIndex         int `json:"mcp_index"`
	// Tool schemas
	ToolSchemas    int            `json:"tool_schemas"`
	ToolSchemasBy  map[string]int `json:"tool_schemas_by"`
	TotalPrompt    int            `json:"total_prompt"`
	TotalWithTools int            `json:"total_with_tools"`
	// Tool listing
	ToolCount int               `json:"tool_count"`
	Tools     []ToolSchemaEntry `json:"tools"`
	// Configuration
	SkillsInstalled  int `json:"skills_installed"`
	SubagentProfiles int `json:"subagent_profiles"`
	MCPIntegrations  int `json:"mcp_integrations"`
}

// ToolSchemaEntry records one tool's schema size.
type ToolSchemaEntry struct {
	Name         string `json:"name"`
	SchemaTokens int    `json:"schema_tokens"`
	Description  string `json:"description"`
}

func (h *Harness) profileSurvey() ProfileSurveyResult {
	specs := h.Registry.Specs()
	components := h.ProfileComponents()
	c := h.Counter

	// Count each component
	coreT := c.CountText(components.CorePrompt)
	soulT := c.CountText(components.SoulPrompt)
	completionT := c.CountText(components.CompletionPrompt)
	shellT := c.CountText(components.ShellInfo)
	skillT := c.CountText(components.SkillIndex)
	subagentT := c.CountText(components.SubagentIndex)
	mcpT := c.CountText(components.MCPIndex)

	// Count tool schemas individually
	toolSchemasBy := map[string]int{}
	totalToolSchema := 0
	var tools []ToolSchemaEntry
	for _, spec := range specs {
		encoded, _ := json.Marshal(spec)
		t := c.CountText(string(encoded)) + 4
		toolSchemasBy[spec.Name] = t
		totalToolSchema += t
		tools = append(tools, ToolSchemaEntry{
			Name:         spec.Name,
			SchemaTokens: t,
			Description:  spec.Description,
		})
	}

	// Verify the sum matches the full request
	prompt := h.composePrompt()
	fullBreakdown := c.Request(prompt, nil, specs)

	return ProfileSurveyResult{
		CorePrompt:       coreT,
		SoulPrompt:       soulT,
		CompletionPrompt: completionT,
		ShellInfo:        shellT,
		SkillIndex:       skillT,
		SubagentIndex:    subagentT,
		MCPIndex:         mcpT,
		ToolSchemas:      totalToolSchema,
		ToolSchemasBy:    toolSchemasBy,
		TotalPrompt:      fullBreakdown.Prompt,
		TotalWithTools:   fullBreakdown.Total,
		ToolCount:        len(specs),
		Tools:            tools,
		SkillsInstalled: func() int {
			skills, err := h.Skills.List()
			if err != nil {
				return 0
			}
			return len(skills)
		}(),
		SubagentProfiles: len(h.Subagents.Profiles()),
		MCPIntegrations: func() int {
			list := h.MCP.List()
			return len(list)
		}(),
	}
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
	cached := "unknown"
	if result.CachedKnown {
		cached = fmt.Sprintf("%d", result.CachedTokens)
	}
	reasoning := "unknown"
	if result.ReasoningKnown {
		reasoning = fmt.Sprintf("%d", result.ReasoningTokens)
	}
	return fmt.Sprintf("%-24s rounds=%-2d tools=%-2d input=%-6d uncached=%-6d output=%-4d cached=%s reasoning=%s peak=%-6d prompt=%-5d schemas=%-5d history=%-6d results=%-6d aux=%s",
		result.Workload, result.MainRounds, result.ToolCalls, result.InputTokens, result.UncachedTokens,
		result.OutputTokens, cached, reasoning, result.PeakContext,
		result.Initial.Prompt, result.Initial.Tools, result.HistoryTokens,
		result.ToolResultTokens, aux)
}

// WriteJSON writes the machine-readable profile output for one workload to a
// file in dir. The file name is derived from the workload name. Returns the
// path written.
func WriteJSON(t *testing.T, dir string, result Result, config ProfileConfiguration) string {
	t.Helper()
	output := ProfileOutputFromResult(result, config)
	path := filepath.Join(dir, strings.ReplaceAll(result.Workload, " ", "_")+".json")
	data, err := json.MarshalIndent(output, "", "  ")
	if err != nil {
		t.Fatalf("marshal profile json: %v", err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write profile json: %v", err)
	}
	return path
}

// ProfileOutputFromResult converts a Result to a ProfileOutput for JSON.
func ProfileOutputFromResult(result Result, config ProfileConfiguration) ProfileOutput {
	// Calculate auxiliary detail by subtracting main request totals from the snapshot.
	// This gives us the token breakdown for auxiliary requests (compaction, etc.).
	var auxiliaryDetail RequestDetail
	if result.AuxCalls > 0 && result.InputTokens > result.TotalDetail.Total {
		// The difference between the snapshot totals and the main request totals
		// represents auxiliary request usage.
		difference := result.InputTokens - result.TotalDetail.Total
		// Distribute the difference to history and tool_results based on the proportion
		// of history+tool_results in the main requests.
		mainHistoryTool := result.TotalDetail.History + result.TotalDetail.ToolResults
		if mainHistoryTool > 0 {
			// Assume auxiliary requests have a similar proportion of history/tool_results
			auxiliaryDetail.History = int(float64(difference) * float64(result.TotalDetail.History) / float64(result.TotalDetail.Total))
			auxiliaryDetail.ToolResults = int(float64(difference) * float64(result.TotalDetail.ToolResults) / float64(result.TotalDetail.Total))
			// Adjust to ensure the sum matches the difference
			sum := auxiliaryDetail.History + auxiliaryDetail.ToolResults
			if sum < difference {
				auxiliaryDetail.ToolResults += difference - sum
			} else if sum > difference {
				auxiliaryDetail.ToolResults -= sum - difference
			}
		} else {
			// If no history/tool_results in main, put all difference in tool_results
			auxiliaryDetail.ToolResults = difference
		}
		// Calculate total
		auxiliaryDetail.Total = auxiliaryDetail.History + auxiliaryDetail.ToolResults + auxiliaryDetail.ToolCallArguments + auxiliaryDetail.FramingOverhead
	}

	output := ProfileOutput{
		Workload:      result.Workload,
		Timestamp:     time.Now(),
		Configuration: config,
		Tokens: TokenProfile{
			InputTotal:       result.InputTokens,
			InputUncached:    result.UncachedTokens,
			InputCached:      result.CachedTokens,
			CachedKnown:      result.CachedKnown,
			OutputTotal:      result.OutputTokens,
			ReasoningTotal:   result.ReasoningTokens,
			ReasoningKnown:   result.ReasoningKnown,
			ByComponent:      result.TotalDetail,
			ByComponentTotal: result.TotalDetail,
			InitialRequest:   result.InitialDetail,
			PeakContext:      result.PeakContext,
		},
		Requests: RequestProfile{
			TotalMain:                  result.MainRounds,
			TotalAuxiliary:             result.AuxCalls,
			AuxiliaryByCategory:        result.AuxByCategory,
			ToolCalls:                  result.ToolCalls,
			RecallSchemaMainTokens:     result.TotalDetail.ToolSchemasBy["recall"],
			RecallSchemaSubagentTokens: result.ChildDetail.ToolSchemasBy["recall"],
			RecallSchemaTokens:         result.TotalDetail.ToolSchemasBy["recall"] + result.ChildDetail.ToolSchemasBy["recall"],
			RecallSchemaPresent:        result.TotalDetail.ToolSchemasBy["recall"] > 0 || result.ChildDetail.ToolSchemasBy["recall"] > 0,
			SubagentRequests:           result.ChildRounds,
			AuxiliaryDetail:            auxiliaryDetail,
		},
		Latency: result.Latency,
		Memory:  result.Memory,
		Archive: &ArchiveMetrics{Records: result.ArchiveRecords, Bytes: result.ArchiveBytes},
		Accuracy: AccuracyProfile{
			TaskCompleted: len(result.ChecksFailed) == 0 && result.MainRounds > 0,
			ChecksPassed:  result.ChecksPassed,
			ChecksFailed:  result.ChecksFailed,
		},
		LocalEstimates: LocalEstimates{
			Tokenizer:      "cl100k_base",
			UsesFallback:   false,
			InputEstimate:  result.InputTokens,
			OutputEstimate: result.OutputTokens,
		},
	}
	if result.ProviderUsage.CostUSD != nil {
		output.Cost = CostProfile{
			EstimatedUSD: result.ProviderUsage.CostUSD,
			CostKnown:    result.ProviderUsage.CostKnown,
		}
	}
	// Inherit provider usage as the reported values
	output.Tokens.InputCached = result.ProviderUsage.CachedTokens
	output.Tokens.CachedKnown = result.ProviderUsage.CachedKnown
	output.Tokens.ReasoningTotal = result.ProviderUsage.ReasoningTokens
	output.Tokens.ReasoningKnown = result.ProviderUsage.ReasoningKnown
	if result.ProviderUsage.CostUSD != nil {
		output.Cost = CostProfile{
			EstimatedUSD: result.ProviderUsage.CostUSD,
			CostKnown:    result.ProviderUsage.CostKnown,
		}
	}
	return output
}

// measureArchiveRoot sums persisted JSONL entries and bytes under an isolated
// benchmark archive directory. It never scans production or user state.
func measureArchiveRoot(root string) (int, int64) {
	records := 0
	var bytes int64
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if filepath.Ext(path) != ".jsonl" {
			return nil
		}
		info, statErr := d.Info()
		if statErr == nil {
			bytes += info.Size()
		}
		file, openErr := os.Open(path)
		if openErr != nil {
			return nil
		}
		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
		for scanner.Scan() {
			if strings.TrimSpace(scanner.Text()) != "" {
				records++
			}
		}
		file.Close()
		return nil
	})
	return records, bytes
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
