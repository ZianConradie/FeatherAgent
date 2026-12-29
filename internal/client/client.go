// Package client defines a client-neutral, value-only surface over Gateway.
package client

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/goal"
	"github.com/featheragent/featheragent/internal/mcp"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/tools"
)

type Session struct {
	ID, WorkingDir, Title string
	CreatedAt             time.Time
}
type ToolCall struct{ ID, Name, Arguments string }
type HistoryRecord struct {
	ID, Type                                     string
	TurnID                                       string
	At                                           time.Time
	Content                                      string
	Calls                                        []ToolCall
	ToolCallID, ToolName, Output, Error, AgentID string
	ToolResults                                  []ToolResult
	Duration                                     time.Duration
}
type ToolResult struct {
	ToolCallID, ToolName, Output, Error, AgentID string
	TurnID                                       string
	At                                           time.Time
	Duration                                     time.Duration
}
type Question struct {
	Question string
	Options  []string
}
type Interaction struct {
	ID, SessionID, TurnID, AgentID, Kind, ToolName, Reason string
	Arguments                                              string
	Questions                                              []Question
	CreatedAt                                              time.Time
}
type QueuedMessage = gateway.QueuedMessage
type QueueState = gateway.QueueState
type SideQuestion = gateway.SideQuestion
type QueueUpdate = gateway.QueueUpdate
type Goal = gateway.GoalView
type GoalUpdate = gateway.GoalUpdate

type Snapshot struct {
	Todo             *tools.TodoState
	ActiveTurnID     string
	ExecutionState   gateway.ExecutionState
	ActiveStreamText string
	MCP              []mcp.Status
	ContextUsage     gateway.ContextUsage
	Queue            QueueState
	SideQuestions    []SideQuestion
	Goal             *Goal
	Subagents        []Subagent
	Session          Session
	Messages         []Message
	Interactions     []Interaction
	Configuration    *Config
	Sequence         uint64
}
type Message struct {
	Role, Content    string
	ToolCalls        []ToolCall
	ToolCallID, Name string
}
type Event struct {
	SessionID, TurnID string
	Sequence          uint64
	Event             agent.Event
	Queue             *QueueUpdate
	SideQuestion      *gateway.SideQuestionUpdate
	Goal              *GoalUpdate
}
type Subscription struct {
	Snapshot         Snapshot
	Replay           []Event
	Events           <-chan Event
	RecoveryRequired bool
	close            func()
	done             <-chan struct{}
	closeOnce        sync.Once
}

// NewRemoteSubscription constructs a subscription for a non-in-process transport.
// The caller owns closing done after the stream terminates.
func NewRemoteSubscription(snapshot Snapshot, replay []Event, recovery bool, events <-chan Event, done <-chan struct{}, closeFn func()) *Subscription {
	return &Subscription{Snapshot: snapshot, Replay: replay, RecoveryRequired: recovery, Events: events, done: done, close: closeFn}
}

// Close detaches this subscriber without cancelling session work or releasing
// the gateway-owned runtime. It is safe to call repeatedly.
func (s *Subscription) Close() {
	if s != nil && s.close != nil {
		s.closeOnce.Do(s.close)
	}
}

// Done closes once the gateway has completed detaching this subscription.
func (s *Subscription) Done() <-chan struct{} {
	if s == nil {
		return nil
	}
	return s.done
}

type Turn struct {
	Events <-chan agent.Event
	Result <-chan agent.Result
}
type Compaction struct {
	ID     string
	Events <-chan agent.Event
	Result <-chan agent.Result
	Cancel func()
}
type Usage struct {
	SessionID                                                                     string
	Category                                                                      string
	InputTokens, OutputTokens, CachedTokens, CacheCreationTokens, ReasoningTokens int64
	AgentID, Model, Type                                                          string
	PromptTokens, ToolTokens, HistoryTokens, ToolResultTokens, OverheadTokens     int64
	CachedKnown, CacheCreationKnown, ReasoningKnown, Reported                     bool
	CostKnown                                                                     bool
	CostUSD                                                                       *float64
	ProviderCostUSD                                                               *float64
	EstimatedCacheSavingsUSD                                                      *float64
	EstimatedPreserveCostUSD                                                      *float64
	EstimatedRebuildCostUSD                                                       *float64
	EstimatedNetKeepaliveSavingsUSD                                               *float64
	CacheDecisionConfidence                                                       float64
	At                                                                            time.Time
}
type Config = gateway.ConfigView
type ConfigUpdate = gateway.ConfigUpdate
type Skill = gateway.Skill
type SkillContent = gateway.SkillContent
type Subagent = gateway.SubagentView
type SearchOptions = sessions.SearchOptions
type SearchMatch = sessions.SearchMatch
type TranscriptSearchAPI interface {
	SearchTranscript(context.Context, SearchOptions) ([]SearchMatch, error)
}

type API interface {
	Create(context.Context, string) (Session, error)
	Resume(context.Context, string) (Session, error)
	List(context.Context) ([]Session, error)
	Rename(context.Context, string, string) error
	Close(context.Context, string) error
	Start(context.Context, string, string) (Turn, error)
	Cancel(context.Context, string) error
	EmergencyStopComputerUse(context.Context, string) error
	Queue(context.Context, string, string) error
	PauseQueue(context.Context, string) error
	ResumeQueue(context.Context, string) error
	ClearQueue(context.Context, string) error
	Steer(context.Context, string, string) error
	StartGoal(context.Context, string, string) error
	GoalStatus(context.Context, string) (*Goal, error)
	StopGoal(context.Context, string) error
	SideQuestion(context.Context, string, string) (string, error)
	ProviderHealth(context.Context, string) (gateway.ProviderHealthReport, error)
	Subscribe(context.Context, string, uint64) (*Subscription, error)
	PendingInteractions(context.Context, string) ([]Interaction, error)
	RespondInteraction(context.Context, string, string, string, []string) error
	History(context.Context, string) ([]HistoryRecord, error)
	Config(context.Context, string, gateway.ConfigScope) (Config, error)
	UpdateConfig(context.Context, string, ConfigUpdate) error
	ListSkills(context.Context, string) ([]Skill, error)
	ReadSkill(context.Context, string, string, string) (SkillContent, error)
	InvokeSkill(context.Context, string, string, string) (Turn, error)
	Compact(context.Context, string) (Compaction, error)
	Usage(context.Context, string) ([]Usage, error)
	MCPStatus(context.Context, string) ([]mcp.Status, error)
	SetMCPEnabled(context.Context, string, string, bool) error
	ListSubagents(context.Context, string) ([]Subagent, error)
	GetSubagent(context.Context, string, string) (Subagent, error)
}
type GatewayAdapter struct {
	Gateway *gateway.Gateway
	Store   *sessions.Store
}

func NewGatewayAdapter(g *gateway.Gateway, s *sessions.Store) *GatewayAdapter {
	return &GatewayAdapter{Gateway: g, Store: s}
}
func meta(m sessions.Metadata) Session {
	return Session{ID: m.ID, WorkingDir: m.WorkingDir, Title: m.Title, CreatedAt: m.CreatedAt}
}
func (a *GatewayAdapter) Create(c context.Context, d string) (Session, error) {
	if e := c.Err(); e != nil {
		return Session{}, e
	}
	r, e := a.Gateway.Create(c, d)
	if e != nil {
		return Session{}, e
	}
	return meta(r.Session), nil
}
func (a *GatewayAdapter) Resume(c context.Context, id string) (Session, error) {
	if e := c.Err(); e != nil {
		return Session{}, e
	}
	r, e := a.Gateway.Resume(c, id)
	if e != nil {
		return Session{}, e
	}
	return meta(r.Session), nil
}
func (a *GatewayAdapter) Rename(c context.Context, id, title string) error {
	if e := c.Err(); e != nil {
		return e
	}
	if a.Store == nil {
		return errors.New("session store unavailable")
	}
	return a.Store.SetTitle(id, title)
}
func (a *GatewayAdapter) List(c context.Context) ([]Session, error) {
	if e := c.Err(); e != nil {
		return nil, e
	}
	if a.Store == nil {
		return nil, errors.New("session store unavailable")
	}
	ms, e := a.Store.List()
	if e != nil {
		return nil, e
	}
	out := make([]Session, 0, len(ms))
	for _, m := range ms {
		out = append(out, meta(m))
	}
	return out, nil
}
func (a *GatewayAdapter) Close(c context.Context, id string) error {
	if e := c.Err(); e != nil {
		return e
	}
	return a.Gateway.CloseSession(id)
}
func (a *GatewayAdapter) Start(c context.Context, id, input string) (Turn, error) {
	if e := c.Err(); e != nil {
		return Turn{}, e
	}
	h, e := a.Gateway.Start(c, id, input, nil)
	return Turn{h.Events, h.Result}, e
}
func (a *GatewayAdapter) Cancel(c context.Context, id string) error {
	if e := c.Err(); e != nil {
		return e
	}
	return a.Gateway.Cancel(id)
}
func (a *GatewayAdapter) EmergencyStopComputerUse(c context.Context, id string) error {
	if err := c.Err(); err != nil {
		return err
	}
	return a.Gateway.EmergencyStopComputerUse(id)
}
func (a *GatewayAdapter) Queue(c context.Context, id, input string) error {
	if e := c.Err(); e != nil {
		return e
	}
	return a.Gateway.Queue(id, input)
}
func (a *GatewayAdapter) PauseQueue(c context.Context, id string) error {
	if err := c.Err(); err != nil {
		return err
	}
	return a.Gateway.PauseQueue(id)
}
func (a *GatewayAdapter) ResumeQueue(c context.Context, id string) error {
	if err := c.Err(); err != nil {
		return err
	}
	return a.Gateway.ResumeQueue(id)
}
func (a *GatewayAdapter) ClearQueue(c context.Context, id string) error {
	if err := c.Err(); err != nil {
		return err
	}
	return a.Gateway.ClearQueue(id)
}
func (a *GatewayAdapter) Steer(c context.Context, id, input string) error {
	if err := c.Err(); err != nil {
		return err
	}
	return a.Gateway.Steer(id, input)
}
func (a *GatewayAdapter) StartGoal(c context.Context, id, objective string) error {
	if err := c.Err(); err != nil {
		return err
	}
	return a.Gateway.StartGoal(c, id, objective)
}
func (a *GatewayAdapter) GoalStatus(c context.Context, id string) (*Goal, error) {
	if err := c.Err(); err != nil {
		return nil, err
	}
	view, err := a.Gateway.GoalStatus(id)
	if err != nil || view == nil {
		return nil, err
	}
	return cloneGoal(view), nil
}

func cloneGoal(view *gateway.GoalView) *gateway.GoalView {
	if view == nil {
		return nil
	}
	out := *view
	out.Amendments = append([]goal.Amendment(nil), view.Amendments...)
	out.Judging = append([]goal.JudgeRecord(nil), view.Judging...)
	for i := range out.Judging {
		if view.Judging[i].Verdict != nil {
			v := *view.Judging[i].Verdict
			out.Judging[i].Verdict = &v
		}
	}
	if view.CompletedAt != nil {
		completed := *view.CompletedAt
		out.CompletedAt = &completed
	}
	return &out
}
func (a *GatewayAdapter) StopGoal(c context.Context, id string) error {
	if err := c.Err(); err != nil {
		return err
	}
	return a.Gateway.StopGoal(id)
}
func (a *GatewayAdapter) ProviderHealth(c context.Context, id string) (gateway.ProviderHealthReport, error) {
	if err := c.Err(); err != nil {
		return gateway.ProviderHealthReport{}, err
	}
	return a.Gateway.ProviderHealth(id)
}
func (a *GatewayAdapter) SideQuestion(c context.Context, id, q string) (string, error) {
	if err := c.Err(); err != nil {
		return "", err
	}
	return a.Gateway.SideQuestion(c, id, q)
}

type PresentationAPI interface {
	SubscribePresentation(context.Context, string, uint64) (*Subscription, error)
}

func SubscribePresentation(ctx context.Context, api API, id string, after uint64) (*Subscription, error) {
	if presentation, ok := api.(PresentationAPI); ok {
		return presentation.SubscribePresentation(ctx, id, after)
	}
	return api.Subscribe(ctx, id, after)
}

func (a *GatewayAdapter) Subscribe(c context.Context, id string, after uint64) (*Subscription, error) {
	return a.subscribe(c, id, after, false)
}

func (a *GatewayAdapter) SubscribePresentation(c context.Context, id string, after uint64) (*Subscription, error) {
	return a.subscribe(c, id, after, true)
}

func (a *GatewayAdapter) subscribe(c context.Context, id string, after uint64, presentation bool) (*Subscription, error) {
	if e := c.Err(); e != nil {
		return nil, e
	}
	subscribe := a.Gateway.Subscribe
	if presentation {
		subscribe = a.Gateway.SubscribePresentation
	}
	s, e := subscribe(id, after)
	if e != nil {
		return nil, e
	}
	streamCtx, stop := context.WithCancel(c)
	done := make(chan struct{})
	out := &Subscription{Snapshot: copySnapshot(s.Snapshot), RecoveryRequired: s.RecoveryRequired, done: done}
	out.close = func() { stop(); s.Close() }
	for _, x := range s.Replay {
		out.Replay = append(out.Replay, Event{SessionID: x.SessionID, TurnID: x.TurnID, Sequence: x.Sequence, Event: x.Event, Queue: x.Queue, SideQuestion: x.SideQuestion, Goal: x.Goal})
	}
	out.Events = convertEvents(s.Events, streamCtx.Done())
	go func() {
		select {
		case <-c.Done():
			out.Close()
		case <-s.Done():
			stop()
		}
		<-streamCtx.Done()
		<-s.Done()
		close(done)
	}()
	return out, nil
}
func convertEvents(in <-chan gateway.Event, done <-chan struct{}) <-chan Event {
	out := make(chan Event)
	go func() {
		defer close(out)
		for {
			select {
			case <-done:
				return
			case x, ok := <-in:
				if !ok {
					return
				}
				goalUpdate := x.Goal
				if goalUpdate != nil {
					cloned := *goalUpdate
					cloned.Goal = *cloneGoal(&goalUpdate.Goal)
					if goalUpdate.Verdict != nil {
						v := *goalUpdate.Verdict
						cloned.Verdict = &v
					}
					goalUpdate = &cloned
				}
				select {
				case out <- Event{SessionID: x.SessionID, TurnID: x.TurnID, Sequence: x.Sequence, Event: x.Event, Queue: x.Queue, SideQuestion: x.SideQuestion, Goal: goalUpdate}:
				case <-done:
					return
				}
			}
		}
	}()
	return out
}
func copySnapshot(s gateway.Snapshot) Snapshot {
	o := Snapshot{ActiveTurnID: s.ActiveTurnID, ExecutionState: s.ExecutionState, ActiveStreamText: s.ActiveStreamText, MCP: append([]mcp.Status(nil), s.MCP...), Session: meta(s.Session), Sequence: s.Sequence, ContextUsage: s.ContextUsage, Subagents: append([]Subagent(nil), s.Subagents...), Queue: QueueState{Paused: s.Queue.Paused, Messages: append([]QueuedMessage(nil), s.Queue.Messages...)}, SideQuestions: append([]SideQuestion(nil), s.SideQuestions...), Todo: s.Todo}
	o.Goal = cloneGoal(s.Goal)
	if s.Configuration != nil {
		cfg := *s.Configuration
		cfg.Providers = cloneProviderMap(cfg.Providers)
		cfg.Models = cloneStringMap(cfg.Models)
		cfg.Subagents = cloneSubagentMap(cfg.Subagents)
		cfg.MCP = cloneIntegrationMap(cfg.MCP)
		o.Configuration = &cfg
	}
	for _, m := range s.Messages {
		x := Message{Role: m.Role, Content: m.Content, ToolCallID: m.ToolCallID}
		for _, c := range m.ToolCalls {
			x.ToolCalls = append(x.ToolCalls, ToolCall{c.ID, c.Name, string(c.Arguments)})
		}
		o.Messages = append(o.Messages, x)
	}
	for _, i := range s.Interactions {
		o.Interactions = append(o.Interactions, convertInteraction(i))
	}
	return o
}
func cloneProviderMap(x map[string]config.Provider) map[string]config.Provider {
	y := map[string]config.Provider{}
	for k, v := range x {
		y[k] = v
	}
	return y
}
func cloneStringMap(x map[string]string) map[string]string {
	y := map[string]string{}
	for k, v := range x {
		y[k] = v
	}
	return y
}
func cloneSubagentMap(x map[string]config.Subagent) map[string]config.Subagent {
	y := map[string]config.Subagent{}
	for k, v := range x {
		y[k] = v
	}
	return y
}
func cloneIntegrationMap(x map[string]config.Integration) map[string]config.Integration {
	y := map[string]config.Integration{}
	for k, v := range x {
		v.Args = append([]string(nil), v.Args...)
		v.Env = cloneStringMap(v.Env)
		v.Headers = cloneStringMap(v.Headers)
		if v.Enabled != nil {
			enabled := *v.Enabled
			v.Enabled = &enabled
		}
		y[k] = v
	}
	return y
}
func convertInteraction(i gateway.Interaction) Interaction {
	o := Interaction{ID: i.ID, SessionID: i.SessionID, TurnID: i.TurnID, AgentID: i.AgentID, Kind: string(i.Kind), ToolName: i.ToolName, Reason: i.Reason, Arguments: i.Arguments, CreatedAt: i.CreatedAt}
	for _, q := range i.Questions {
		o.Questions = append(o.Questions, Question{q.Question, append([]string(nil), q.Choices...)})
	}
	return o
}
func (a *GatewayAdapter) PendingInteractions(c context.Context, id string) ([]Interaction, error) {
	if e := c.Err(); e != nil {
		return nil, e
	}
	xs, e := a.Gateway.PendingInteractions(id)
	if e != nil {
		return nil, e
	}
	out := make([]Interaction, 0, len(xs))
	for _, x := range xs {
		out = append(out, convertInteraction(x))
	}
	return out, nil
}
func (a *GatewayAdapter) RespondInteraction(c context.Context, id, turn, i string, answers []string) error {
	if err := c.Err(); err != nil {
		return err
	}
	xs, err := a.Gateway.PendingInteractions(id)
	if err != nil {
		return err
	}
	for _, p := range xs {
		if p.ID != i {
			continue
		}
		r := gateway.InteractionResponse{Kind: p.Kind, Answers: answers}
		if p.Kind == gateway.InteractionApproval {
			if len(answers) != 1 || (answers[0] != "true" && answers[0] != "false") {
				return gateway.ErrInteractionInvalid
			}
			r.Approved = answers[0] == "true"
		}
		return a.Gateway.RespondInteraction(id, turn, i, r)
	}
	return gateway.ErrInteractionNotFound
}

func (a *GatewayAdapter) History(c context.Context, id string) ([]HistoryRecord, error) {
	if e := c.Err(); e != nil {
		return nil, e
	}
	if a.Store == nil {
		return nil, errors.New("session store unavailable")
	}
	s, e := a.Store.Load(id)
	if e != nil {
		return nil, e
	}
	out := make([]HistoryRecord, 0, len(s.Records))
	resultsByRecord := make(map[string][]ToolResult)
	callTurns := make(map[string]string)
	callRecords := make(map[string]string)
	turnID := ""
	var rd gateway.ClientRedactor
	if a.Gateway != nil {
		rd = a.Gateway.ClientRedactor(id)
	}
	recordTurns := make(map[string]string, len(s.Records))
	for _, r := range s.Records {
		if r.Type == "user_message" {
			turnID = r.ID
		}
		recordTurns[r.ID] = turnID
		if r.Type == "tool_calls" || r.Type == "assistant" {
			for _, c := range r.Calls {
				callTurns[c.ID] = turnID
				callRecords[c.ID] = r.ID
			}
		}
		if r.Type == "tool_started" && r.Call != nil {
			callTurns[r.Call.ID] = turnID
			if callRecords[r.Call.ID] == "" {
				callRecords[r.Call.ID] = r.ID
			}
		}
		if r.Type == "tool_result" {
			key := r.ToolCallID
			if key == "" && r.Call != nil {
				key = r.Call.ID
			}
			owner := callRecords[key]
			if owner == "" {
				owner = r.ID
			}
			resultsByRecord[owner] = append(resultsByRecord[owner], ToolResult{ToolCallID: key, ToolName: rd.Text(r.ToolName), Output: rd.Text(r.Output), Error: rd.Text(r.Error), AgentID: r.AgentID, TurnID: callTurns[key], At: r.At, Duration: r.Duration})
		}
	}
	for _, r := range s.Records {
		x := HistoryRecord{ID: r.ID, Type: r.Type, TurnID: recordTurns[r.ID], At: r.At, Content: rd.Text(r.Content), ToolCallID: r.ToolCallID, ToolName: rd.Text(r.ToolName), Output: rd.Text(r.Output), Error: rd.Text(r.Error), AgentID: r.AgentID, Duration: r.Duration}
		for _, call := range r.Calls {
			x.Calls = append(x.Calls, ToolCall{call.ID, rd.Text(call.Name), rd.Arguments(call.Arguments)})
		}
		if r.Call != nil {
			x.Calls = append(x.Calls, ToolCall{r.Call.ID, rd.Text(r.Call.Name), rd.Arguments(r.Call.Arguments)})
		}
		x.ToolResults = append(x.ToolResults, resultsByRecord[r.ID]...)
		sort.Slice(x.ToolResults, func(i, j int) bool { return x.ToolResults[i].At.Before(x.ToolResults[j].At) })
		out = append(out, x)
	}
	return out, nil
}
func (a *GatewayAdapter) Config(c context.Context, id string, scope gateway.ConfigScope) (Config, error) {
	if e := c.Err(); e != nil {
		return Config{}, e
	}
	return a.Gateway.Config(id, scope)
}
func (a *GatewayAdapter) UpdateConfig(c context.Context, id string, u ConfigUpdate) error {
	if e := c.Err(); e != nil {
		return e
	}
	return a.Gateway.UpdateConfig(c, id, u)
}
func (a *GatewayAdapter) Usage(c context.Context, id string) ([]Usage, error) {
	if e := c.Err(); e != nil {
		return nil, e
	}
	es, e := a.Gateway.Usage(id)
	if e != nil {
		return nil, e
	}
	out := make([]Usage, 0, len(es))
	for _, x := range es {
		out = append(out, Usage{SessionID: x.SessionID, Category: x.Category, AgentID: x.AgentID, Type: x.Type, InputTokens: int64(x.InputTokens), OutputTokens: int64(x.OutputTokens), CachedTokens: int64(x.CachedTokens), CacheCreationTokens: int64(x.CacheCreationTokens), ReasoningTokens: int64(x.ReasoningTokens), PromptTokens: int64(x.PromptTokens), ToolTokens: int64(x.ToolTokens), HistoryTokens: int64(x.HistoryTokens), ToolResultTokens: int64(x.ToolResultTokens), OverheadTokens: int64(x.OverheadTokens), CachedKnown: x.CachedKnown, CacheCreationKnown: x.CacheCreationKnown, ReasoningKnown: x.ReasoningKnown, Reported: x.Reported, CostKnown: x.CostUSD != nil, Model: x.Model, CostUSD: x.CostUSD, ProviderCostUSD: x.ProviderCostUSD, EstimatedCacheSavingsUSD: x.CacheSavingsUSD, EstimatedPreserveCostUSD: x.PreserveCostUSD, EstimatedRebuildCostUSD: x.RebuildCostUSD, EstimatedNetKeepaliveSavingsUSD: x.EstimatedKeepaliveSavingsUSD, CacheDecisionConfidence: x.CacheConfidence, At: x.At})
	}
	return out, nil
}

var _ API = (*GatewayAdapter)(nil)

func (a *GatewayAdapter) ListSubagents(c context.Context, id string) ([]Subagent, error) {
	if e := c.Err(); e != nil {
		return nil, e
	}
	xs, err := a.Gateway.ListSubagents(id)
	out := make([]Subagent, len(xs))
	for i, x := range xs {
		out[i] = gateway.SubagentView{ID: x.ID, SessionID: x.SessionID, Profile: x.Profile, Task: x.Task, Status: x.Status, History: x.History, Result: x.Result}
	}
	return out, err
}
func (a *GatewayAdapter) GetSubagent(c context.Context, id, worker string) (Subagent, error) {
	if e := c.Err(); e != nil {
		return Subagent{}, e
	}
	x, err := a.Gateway.GetSubagent(id, worker)
	return gateway.SubagentView{ID: x.ID, SessionID: x.SessionID, Profile: x.Profile, Task: x.Task, Status: x.Status, History: x.History, Result: x.Result}, err
}
func (a *GatewayAdapter) ListSkills(c context.Context, id string) ([]Skill, error) {
	if err := c.Err(); err != nil {
		return nil, err
	}
	return a.Gateway.ListSkills(id)
}
func (a *GatewayAdapter) ReadSkill(c context.Context, id, name, file string) (SkillContent, error) {
	if err := c.Err(); err != nil {
		return SkillContent{}, err
	}
	return a.Gateway.ReadSkill(id, name, file)
}
func (a *GatewayAdapter) InvokeSkill(c context.Context, id, name, request string) (Turn, error) {
	if err := c.Err(); err != nil {
		return Turn{}, err
	}
	h, err := a.Gateway.InvokeSkill(c, id, name, request)
	return Turn{Events: h.Events, Result: h.Result}, err
}

func (a *GatewayAdapter) Compact(c context.Context, id string) (Compaction, error) {
	if err := c.Err(); err != nil {
		return Compaction{}, err
	}
	h, err := a.Gateway.Compact(c, id)
	return Compaction{ID: h.ID, Events: h.Events, Result: h.Result, Cancel: h.Cancel}, err
}

func (a *GatewayAdapter) MCPStatus(c context.Context, id string) ([]mcp.Status, error) {
	if err := c.Err(); err != nil {
		return nil, err
	}
	return a.Gateway.MCPStatus(id)
}
func (a *GatewayAdapter) SetMCPEnabled(c context.Context, id, name string, enabled bool) error {
	if err := c.Err(); err != nil {
		return err
	}
	return a.Gateway.SetMCPEnabled(id, name, enabled)
}
