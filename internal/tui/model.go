package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/interaction"
	"github.com/featheragent/featheragent/internal/mcp"
	"github.com/featheragent/featheragent/internal/permissions"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/skills"
	"github.com/featheragent/featheragent/internal/subagents"
	"github.com/featheragent/featheragent/internal/tools"
	"github.com/featheragent/featheragent/internal/tui/layout"
	"github.com/featheragent/featheragent/internal/usage"
)

type eventMsg struct{ event agent.Event }
type clientEventMsg struct {
	event        client.Event
	subscription *client.Subscription
}
type clientReconnectMsg struct {
	previous *client.Subscription
	next     *client.Subscription
}
type clientInteractionMsg struct{ item client.Interaction }
type clientStreamClosedMsg struct {
	subscription *client.Subscription
}
type clientSteerMsg struct {
	session string
	err     error
}
type clientResultMsg struct {
	session string
	result  agent.Result
}
type clientQueueActionMsg struct {
	session string
	action  string
	err     error
}
type clientUsageRefreshMsg struct {
	session string
	records []client.Usage
	err     error
}
type clientUsageMsg struct {
	session string
	records []client.Usage
	err     error
}
type clientRefreshMsg struct {
	session  string
	snapshot client.Snapshot
	err      error
}
type clientSkillMsg struct {
	session string
	list    []client.Skill
	skills  []client.SkillContent
	err     error
}
type clientSkillInvokeMsg struct {
	session string
	name    string
	turn    client.Turn
	err     error
}
type eventClosedMsg struct{}
type resultMsg struct{ result agent.Result }
type btwMsg struct {
	text     string
	err      error
	question string
}
type compactMsg struct {
	result agent.CompactionResult
	err    error
}
type clientCompactionStartedMsg struct {
	session string
	handle  client.Compaction
	err     error
}
type clientCompactionDoneMsg struct {
	session string
	result  agent.CompactionResult
	err     error
}
type approvalRequestMsg struct{ approval *permissions.Approval }
type approvalClosedMsg struct{}
type tickMsg time.Time

type Model struct {
	runtime                    *sessions.Runtime
	browserAPI                 client.API
	executionAPI               client.API
	executionSession           string
	clientWorkingDir           string
	attachment                 *client.Subscription
	clientAttachmentCtx        context.Context
	clientAttachmentCancel     context.CancelFunc
	clientReconnecting         *client.Subscription
	lastSequence               uint64
	clientTurnStarted          bool
	pendingClientInteraction   *client.Interaction
	clientPendingByAgent       map[string][]client.Interaction
	clientSubagentInteractions map[string]client.Interaction
	clientFocusPane            layout.ID
	clientTurnID               string
	clientPermissionMode       string
	clientModel                string
	clientExecutionMode        string
	clientUsageCost            string
	clientGoal                 *client.Goal
	goalChatKeys               map[string]struct{}
	input                      textarea.Model
	panes                      *PaneManager
	focus                      layout.ID
	callPanes                  map[string]layout.ID
	queued                     []string
	clientQueue                []gateway.QueuedMessage
	clientQueueTexts           map[string]string
	clientQueuePaused          bool
	clientSideQuestions        []client.SideQuestion
	clientSideQuestionsMu      sync.Mutex
	steering                   chan string
	turnCancel                 context.CancelFunc
	turnActive                 bool
	turnEvents                 <-chan agent.Event
	turnResult                 <-chan agent.Result
	snapshot                   []agent.Message
	// clientHistory tracks the bounded transcript window restored at attach
	// time. Older records stay reachable through loadOlderClientHistory, which
	// pages backwards through HistoryPage instead of ever materializing the
	// full transcript in memory. The generation counter plus session name
	// guard against a page fetched for one attachment being applied after the
	// user switched sessions.
	clientHistoryOffset  int
	clientHistoryTotal   int
	clientHistoryWindow  int
	clientHistoryBusy    bool
	clientHistoryGen     uint64
	clientHistorySession string
	// contextTokens caches the estimated prompt/context token count so status
	// refreshes do not re-tokenize the whole conversation.
	contextTokens      int
	contextTokensValid bool
	clientContext      gateway.ContextUsage
	clientUsage        []client.Usage
	mcpStatuses        []mcp.Status

	status         string
	overlay        string
	overlayOptions []string
	overlayIndex   int
	overlayApply   func(int)
	overlayTitle   string
	// form is the inline editor used by the interactive configuration menus.
	form *overlayForm
	// browser is the searchable session list opened by /sessions.
	browser            *sessionBrowser
	pendingSearchMatch *client.SearchMatch
	usageScroll        int
	usageLines         []string
	agentState         string
	spinnerFrame       int
	// todoLastUpdate tracks checklist activity for this client (the parent or
	// one nested subagent). Idle todo panes are hidden independently.
	todoLastUpdate time.Time
	history        []string
	historyAt      int
	lastEsc        time.Time
	width          int
	height         int
	chatFollow     bool
	initialPrompt  string
	permissions    *permissions.Manager
	approval       *permissions.Approval
	approvalChoice int

	clarifications *interaction.Broker
	skills         *skills.Manager

	clarification *interaction.Request
	clarIndex     int
	clarAnswers   []string
	pendingURL    string

	// Subagent clients attached to this model's panes.
	subagents     *subagents.Manager
	nested        map[string]*Model
	nestedPane    map[string]layout.ID
	nestedEvents  map[string]<-chan agent.Event
	nestedIDs     map[layout.ID]string
	clientID      string
	attached      *subagents.Worker
	attachManager *subagents.Manager

	// Mouse, selection and scrolling state.
	reassembler     sequenceReassembler // rejoins escape sequences split across reads
	inputBlockY     int                 // screen row of the chat input's top border
	inputYOffset    int                 // mirror of the textarea viewport offset
	inputStaleLines int                 // textarea viewport line count as of the last View
	inputSel        *selection          // selection inside the chat input
	dragKind        dragKind            // what a press is currently dragging
	dragBody        bodyDrag            // captured pane body geometry for the drag
	dragRect        inputDrag           // captured input text rectangle for the drag

	// chatAssistantClosed separates assistant text that follows a tool call or a
	// completed turn from an earlier assistant block during incremental rendering.
	chatAssistantClosed bool
}

// NewWithClientBrowsing keeps the existing runtime execution path but sources
// session-browser metadata/history from the client contract.
// NewClientModel creates a TUI presentation model backed exclusively by the
// client contract for turns. It does not accept or own a runtime.
func NewClientModel(api client.API, sessionID string) (*Model, error) {
	m := New(nil)
	m.browserAPI, m.executionAPI, m.executionSession = api, api, sessionID
	if session, err := api.Resume(context.Background(), sessionID); err == nil {
		m.clientWorkingDir = session.WorkingDir
	}
	if err := m.attachClientSession(); err != nil {
		return nil, err
	}
	return m, nil
}

// CloseClient detaches subscriptions without cancelling the gateway-owned turn.
func (m *Model) CloseClient() {
	if m.clientAttachmentCancel != nil {
		m.clientAttachmentCancel()
		m.clientAttachmentCancel = nil
	}
	m.clientAttachmentCtx = nil
	m.clientReconnecting = nil
	if m.attachment != nil {
		m.attachment.Close()
		m.attachment = nil
	}
}

func NewWithClientBrowsing(runtime *sessions.Runtime, api client.API) *Model {
	m := New(runtime)
	m.browserAPI = api
	return m
}

func New(runtime *sessions.Runtime) *Model {
	input := textarea.New()
	input.Placeholder = "Ask FeatherAgent…"
	input.ShowLineNumbers = false
	input.SetHeight(3)
	input.Focus()
	model := &Model{runtime: runtime, input: input, panes: NewPaneManager(80, 24), focus: ChatPaneID, callPanes: make(map[string]layout.ID), status: "ready", agentState: "READY", historyAt: -1, chatFollow: true, nested: map[string]*Model{}, nestedPane: map[string]layout.ID{}, nestedEvents: map[string]<-chan agent.Event{}, nestedIDs: map[layout.ID]string{}}
	if runtime != nil {
		if cfg, err := config.Load(runtime.Session.WorkingDir); err == nil && cfg.MaxPanes > 0 {
			model.panes.Max = cfg.MaxPanes
		}
		model.setSnapshot(runtime.Agent.History)
		model.restoreChatBlocks(runtime)
		if len(model.panes.Panes[ChatPaneID].Blocks) > 0 {
			model.panes.Panes[ChatPaneID].Scroll = -1
		}
		if manager, ok := runtime.Agent.Authorizer.(*permissions.Manager); ok {
			model.permissions = manager
		}
		model.clarifications = runtime.Clarifications
		model.skills = runtime.Skills
		if manager, ok := runtime.Subagents.(*subagents.Manager); ok {
			model.subagents = manager
		}
		if err := model.bindTodoSession(runtime); err != nil {
			model.status = "todo restore failed: " + err.Error()
		} else {
			model.restoreTodo()
		}
	}
	return model
}

// RunClient starts the TUI against a caller-owned API. It detaches on exit and does not close the gateway.
func RunClient(api client.API, sessionID string) error { return runClient(api, sessionID, "") }
func RunClientWithPrompt(api client.API, sessionID, prompt string) error {
	return runClient(api, sessionID, prompt)
}
func runClient(api client.API, sessionID, prompt string) error {
	m, err := NewClientModel(api, sessionID)
	if err != nil {
		return err
	}
	m.initialPrompt = prompt
	restore := enableEnhancedKeys()
	defer restore()
	p := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion())
	_, err = p.Run()
	m.CloseClient()
	return err
}

func Run(runtime *sessions.Runtime) error {
	return run(runtime, "")
}

func RunWithPrompt(runtime *sessions.Runtime, prompt string) error {
	return run(runtime, prompt)
}

func run(runtime *sessions.Runtime, prompt string) error {
	model := New(runtime)
	model.initialPrompt = prompt
	restoreEnhancedKeys := enableEnhancedKeys()
	defer restoreEnhancedKeys()
	program := tea.NewProgram(model, tea.WithAltScreen(), tea.WithMouseCellMotion())
	_, err := program.Run()
	if model.turnCancel != nil {
		model.turnCancel()
		if prompt != "" && model.turnResult != nil {
			<-model.turnResult
		}
	}
	if runtime != nil && runtime.Agent.Close != nil {
		if closeErr := runtime.Agent.Close(); err == nil {
			err = closeErr
		}
	}
	return err
}

func (m *Model) attachClientSession() error {
	if m.executionAPI == nil {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	sub, err := client.SubscribePresentation(ctx, m.executionAPI, m.executionSession, 0)
	if err != nil {
		cancel()
		return err
	}
	m.clientAttachmentCtx = ctx
	m.clientAttachmentCancel = cancel
	m.attachment = sub
	m.lastSequence = sub.Snapshot.Sequence
	m.clientContext = sub.Snapshot.ContextUsage
	m.contextTokensValid = false
	m.clientGoal = nil
	m.goalChatKeys = nil
	if sub.Snapshot.Goal != nil {
		m.showGoal(sub.Snapshot.Goal)
	}
	m.clientModel, m.clientExecutionMode, m.clientPermissionMode, m.clientUsageCost = "unknown", "gateway", "unknown", "unknown"
	if cfg := sub.Snapshot.Configuration; cfg != nil {
		m.clientModel = cfg.SessionModel
		m.clientPermissionMode = cfg.SessionPermission
		m.clientExecutionMode = "gateway"
	}
	for _, replay := range sub.Replay {
		m.consumeClientEvent(replay)
	}
	var messages []agent.Message
	for _, msg := range sub.Snapshot.Messages {
		x := agent.Message{Role: msg.Role, Content: msg.Content, ToolCallID: msg.ToolCallID}
		for _, call := range msg.ToolCalls {
			x.ToolCalls = append(x.ToolCalls, agent.ToolCall{ID: call.ID, Name: call.Name, Arguments: json.RawMessage(call.Arguments)})
		}
		messages = append(messages, x)
	}
	m.setSnapshot(messages)
	m.clientQueue = append([]gateway.QueuedMessage(nil), sub.Snapshot.Queue.Messages...)
	m.rememberQueueMessages(m.clientQueue)
	m.clientQueuePaused = sub.Snapshot.Queue.Paused
	m.applyExecutionSnapshot(client.Snapshot{ActiveTurnID: sub.Snapshot.ActiveTurnID, ExecutionState: sub.Snapshot.ExecutionState})
	// Restore only a bounded tail of the transcript. Older records stay
	// reachable through loadOlderClientHistory paging; the full history is
	// never materialized in client memory.
	history, historyErr := m.boundedClientHistoryTail(context.Background())
	if historyErr == nil {
		p := m.panes.Panes[ChatPaneID]
		p.Blocks = nil
		p.Content = ""
		m.goalChatKeys = nil
		m.chatAssistantClosed = false
		m.restoreClientHistoryRecords(p, history)
		if sub.Snapshot.Goal != nil {
			m.applyGoal(sub.Snapshot.Goal)
		}
	} else {
		m.restoreClientChat(messages[max(0, len(messages)-clientHistoryPageSize):])
		if sub.Snapshot.Goal != nil {
			m.applyGoal(sub.Snapshot.Goal)
		}
	}
	if records, usageErr := m.executionAPI.Usage(context.Background(), m.executionSession); usageErr == nil {
		m.clientUsage = records
		m.updateClientUsageCost(records)
	}
	pending, err := m.executionAPI.PendingInteractions(context.Background(), m.executionSession)
	if err != nil {
		m.CloseClient()
		return err
	}
	m.applyExecutionSnapshot(sub.Snapshot)
	m.finalizePanesForSnapshot(sub.Snapshot)
	if sub.Snapshot.Todo != nil {
		m.renderTodo(*sub.Snapshot.Todo)
	}
	m.clientSideQuestionsMu.Lock()
	m.clientSideQuestions = append([]client.SideQuestion(nil), sub.Snapshot.SideQuestions...)
	m.clientSideQuestionsMu.Unlock()
	if len(sub.Snapshot.Interactions) > 0 {
		for _, item := range sub.Snapshot.Interactions {
			m.showClientInteraction(item)
		}
	} else if len(pending) > 0 {
		m.showClientInteraction(pending[0])
	}
	return nil
}

func (m *Model) restoreClientChat(messages []agent.Message) {
	if m.panes == nil {
		return
	}
	m.panes.Panes[ChatPaneID].Blocks = nil
	m.chatAssistantClosed = false
	for _, msg := range messages {
		if strings.EqualFold(strings.TrimSpace(msg.Role), "system") {
			continue
		}
		role := msg.Role
		if role == "tool" {
			role = "notice"
		}
		m.addChatMessage(role, msg.Content)
		for _, call := range msg.ToolCalls {
			m.addChatMessage("notice", fmt.Sprintf("[tool call] %s %s", call.Name, string(call.Arguments)))
		}
	}
}

// restoreToolPanesFromHistory reconstructs tool pane state from authoritative
// execution records in the snapshot, distinguishing active, completed, failed,
// cancelled and interrupted tools. It uses the gateway's execution state plus
// persisted lifecycle events rather than defaulting historical calls to
// PaneCompleted.
func (m *Model) restoreToolPanesFromHistory(messages []client.Message) {
	if m.panes == nil {
		return
	}
	type outcome struct {
		Output string
		Err    string
		Failed bool
		Status PaneStatus
		At     time.Time
	}
	toolResults := make(map[string]outcome)

	// Replay authoritative lifecycle records chronologically so completed,
	// failed and cancelled calls all settle, including calls that were never
	// started or whose terminal event was interrupted.
	if m.executionAPI != nil && m.executionSession != "" {
		history, err := m.executionAPI.History(context.Background(), m.executionSession)
		if err == nil {
			pending := map[string]bool{}
			settlePending := func(status PaneStatus, reason string, at time.Time) {
				for key := range pending {
					if _, ok := toolResults[key]; !ok {
						failed := status == PaneFailed
						toolResults[key] = outcome{Failed: failed, Err: reason, Status: status, At: at}
					}
					delete(pending, key)
				}
			}
			applyResult := func(key, output, errText string, at time.Time, failed bool) {
				if key == "" {
					return
				}
				tr := toolResults[key]
				// The first terminal outcome recorded chronologically wins.
				// Late completion or failure records must not rewrite a pane
				// already marked cancelled, failed or completed.
				if tr.Status == PaneCancelled || tr.Status == PaneFailed || tr.Status == PaneCompleted {
					delete(pending, key)
					return
				}
				if output != "" {
					tr.Output = output
				}
				if errText != "" {
					tr.Failed = true
					tr.Err = errText
					tr.Status = PaneFailed
				} else if failed {
					tr.Failed = true
					if tr.Err == "" {
						tr.Err = "tool failed"
					}
					tr.Status = PaneFailed
				} else if tr.Status != PaneFailed {
					tr.Status = PaneCompleted
				}
				if !at.IsZero() {
					tr.At = at
				}
				toolResults[key] = tr
				delete(pending, key)
			}
			for _, rec := range history {
				switch rec.Type {
				case "tool_calls", "tool_started":
					for _, c := range rec.Calls {
						if c.ID != "" {
							pending[c.ID] = true
						}
					}
					if rec.ToolCallID != "" {
						pending[rec.ToolCallID] = true
					}
				case "user_message":
					// Calls left unresolved by an earlier turn cannot still be
					// running once the next user turn starts.
					settlePending(PaneFailed, "tool interrupted: previous turn ended", rec.At)
				case "turn_cancelled":
					settlePending(PaneCancelled, "tool interrupted: turn cancelled", rec.At)
				case "turn_failed":
					settlePending(PaneFailed, "tool interrupted: turn failed", rec.At)
				case "turn_completed":
					settlePending(PaneFailed, "tool interrupted: turn completed without tool result", rec.At)
				}
				key := rec.ToolCallID
				if key == "" && len(rec.Calls) > 0 {
					key = rec.Calls[0].ID
				}
				if key != "" && (rec.Type == "tool_result" || rec.Type == "tool_completed" || rec.Type == "tool_failed") {
					applyResult(key, rec.Output, rec.Error, rec.At, rec.Type == "tool_failed")
				}
				// Nested ToolResults may be attached to the owning call record.
				for _, tr := range rec.ToolResults {
					applyResult(tr.ToolCallID, tr.Output, tr.Error, tr.At, false)
				}
			}
		}
	}

	// Fall back to snapshot messages only if no tool results were found from
	// the execution API. This preserves behavior when the API is unavailable
	// (e.g., during tests with synthetic snapshots).
	if len(toolResults) == 0 {
		for _, msg := range messages {
			if msg.Role != "tool" || msg.ToolCallID == "" {
				continue
			}
			tr := outcome{Output: msg.Content, Status: PaneCompleted, At: time.Now()}
			if strings.HasPrefix(msg.Content, "not executed:") || strings.Contains(msg.Content, "previous turn interrupted") || strings.Contains(msg.Content, "tool interrupted") {
				tr.Status, tr.Failed = PaneFailed, true
				if strings.TrimSpace(tr.Output) == "" {
					tr.Output = "tool interrupted"
				}
			}
			toolResults[msg.ToolCallID] = tr
		}
	}

	now := m.panes.now()
	for callID, result := range toolResults {
		pane := m.panes.pane(layout.ID(callID))
		if pane == nil || pane.Status != PaneRunning {
			// Only advance panes that are still running; terminal panes keep
			// their state and retention start time.
			continue
		}
		at := result.At
		if at.IsZero() {
			at = now
		}
		if result.Status == PaneCancelled {
			m.panes.finalizePane(pane, PaneCancelled, "tool interrupted: turn cancelled", at)
			continue
		}
		if result.Status == 0 {
			result.Status = PaneCompleted
		}
		if result.Output != "" {
			pane.Content = result.Output
			if pane.Kind == "websearch" {
				pane.URLs = paneURLs(result.Output)
			}
		}
		if result.Failed {
			detail := pane.Content
			if result.Err != "" && !strings.Contains(detail, result.Err) {
				detail = failedToolContent(detail, errors.New(result.Err))
			}
			if detail != "" {
				pane.Content = detail
			}
		}
		pane.Status = result.Status
		pane.UpdatedAt = at
		pane.VisibleAt = at
	}
	m.panes.drainQueue()
}

// finalizePanesForSnapshot settles ordinary tool panes that can no longer be
// running because the gateway reports an idle session. Active turns keep their
// genuinely running panes untouched.
func (m *Model) finalizePanesForSnapshot(snapshot client.Snapshot) {
	if snapshot.ExecutionState == gateway.ExecutionRunning || snapshot.ExecutionState == gateway.ExecutionCancelling {
		return
	}
	for _, p := range append([]*Pane(nil), m.panes.Sorted()...) {
		m.panes.finalizePane(p, PaneFailed, "tool interrupted: previous turn ended", m.panes.now())
	}
	for i := range m.panes.Queue {
		m.panes.finalizePane(&m.panes.Queue[i].Pane, PaneFailed, "tool interrupted: previous turn ended", m.panes.now())
	}
}

func (m *Model) activeFromGateway(_ uint64) bool { return false }

func (m *Model) waitClientEvent() tea.Cmd {
	sub := m.attachment
	if sub == nil || m.clientReconnecting == sub {
		return nil
	}
	return func() tea.Msg {
		select {
		case ev, ok := <-sub.Events:
			if !ok {
				return clientStreamClosedMsg{subscription: sub}
			}
			return clientEventMsg{event: ev, subscription: sub}
		case <-sub.Done():
			return clientStreamClosedMsg{subscription: sub}
		}
	}
}

func (m *Model) startClientTurn(text string) tea.Cmd {
	if m.clientTurnStarted || m.turnActive {
		m.status = "turn already active"
		return nil
	}
	if m.attachment == nil {
		if err := m.attachClientSession(); err != nil {
			m.status = "attach failed: " + err.Error()
			return nil
		}
	}
	// Admit the turn before rendering the prompt as accepted. Start returns as
	// soon as the gateway has admitted the turn, before provider generation.
	api, id := m.executionAPI, m.executionSession
	turn, err := api.Start(context.Background(), id, text)
	if err != nil {
		m.status = err.Error()
		_ = m.setInputValue(text)
		return nil
	}
	return m.acceptClientTurn(text, turn)
}

func (m *Model) acceptClientTurn(text string, turn client.Turn) tea.Cmd {
	id := m.executionSession
	m.clearCompletedPanes()
	m.addChatMessage("user", text)
	if chatPane := m.panes.Panes[ChatPaneID]; chatPane != nil {
		chatPane.Scroll = -1
	}
	m.clientTurnStarted = true
	m.turnActive = true
	m.status = "working"
	m.agentState = "THINKING"
	return func() tea.Msg {
		for range turn.Events { // authoritative rendering comes only through subscription
		}
		if turn.Result == nil {
			return clientResultMsg{session: id}
		}
		return clientResultMsg{session: id, result: <-turn.Result}
	}
}

func (m *Model) staleClientSession(session string) bool {
	return session != "" && session != m.executionSession
}

func (m *Model) consumeClientEvent(wrapped client.Event) tea.Cmd {
	if wrapped.SessionID != m.executionSession || wrapped.Sequence <= m.lastSequence {
		return nil
	}
	// Do not silently skip missing gateway events. Missing events may contain
	// tool completions, assistant messages, permission requests, or execution
	// state transitions. When a gap is detected, trigger reconnection to
	// obtain an authoritative snapshot that includes any missed events.
	if wrapped.Sequence != m.lastSequence+1 {
		return m.reattachClient()
	}
	m.lastSequence = wrapped.Sequence
	if wrapped.Queue != nil {
		m.rememberQueueMessages(wrapped.Queue.State.Messages)
		if wrapped.Queue.Action == "scheduled" && wrapped.Queue.MessageID != "" {
			if text, ok := m.clientQueueTexts[wrapped.Queue.MessageID]; ok {
				delete(m.clientQueueTexts, wrapped.Queue.MessageID)
				m.addChatMessage("user", text)
			}
		}
		if wrapped.Queue.Action == "cleared" {
			m.clientQueueTexts = nil
			m.rememberQueueMessages(wrapped.Queue.State.Messages)
		}
		m.clientQueue = append([]gateway.QueuedMessage(nil), wrapped.Queue.State.Messages...)
		m.clientQueuePaused = wrapped.Queue.State.Paused
	}
	if wrapped.SideQuestion != nil {
		m.applySideQuestionUpdate(*wrapped.SideQuestion)
	}
	if wrapped.Goal != nil {
		m.applyGoalUpdate(*wrapped.Goal)
	}
	if wrapped.Queue != nil && wrapped.Queue.Action == "paused" && m.clientTurnID != "" {
		m.status = "cancelling"
	}
	ev := wrapped.Event
	if ev.ContextUsage != nil {
		m.clientContext = *ev.ContextUsage
		m.contextTokensValid = false
	}
	if ev.Type == agent.EventSubagent && m.executionAPI != nil {
		m.handleClientSubagentEvent(wrapped)
		return nil
	}
	if strings.Contains(wrapped.TurnID, "compact-") && (ev.Type == agent.EventStarted || ev.Type == agent.EventCompleted || ev.Type == agent.EventCancelled || ev.Type == agent.EventFailed) {
		if ev.Type == agent.EventStarted {
			m.turnActive = true
			m.status = "compacting context"
			m.overlay = "Compacting context…"
		} else {
			m.turnActive = false
			if ev.Type == agent.EventCompleted {
				m.overlay = "Context compacted"
			} else {
				m.overlay = "Compaction failed; context was preserved"
				if ev.Err != nil {
					m.overlay += ": " + ev.Err.Error()
				}
			}
		}
	}
	if ev.Type == agent.EventContextCompacted {
		m.setSnapshot(ev.Messages)
		m.restoreClientChat(ev.Messages)
		m.contextTokensValid = false
		m.overlay = "Context compacted\n\n" + ev.Text
	}
	if ev.Type == agent.EventTodoUpdated && m.executionAPI != nil {
		var state tools.TodoState
		if json.Unmarshal(ev.Data, &state) == nil {
			m.renderTodo(state)
		}
		return nil
	}
	if ev.Type == agent.EventUsage && m.executionAPI != nil {
		api, id := m.executionAPI, m.executionSession
		return func() tea.Msg {
			u, e := api.Usage(context.Background(), id)
			return clientUsageRefreshMsg{session: id, records: u, err: e}
		}
	}
	if ev.Type == "mcp.changed" && m.executionAPI != nil {
		// Update internal MCP state without opening an unsolicited overlay.
		// The MCP overlay should only open in response to explicit user
		// interaction (/mcp command) or a genuinely actionable event.
		// Background MCP status updates must not interrupt the user's workflow.
		if statuses, err := m.executionAPI.MCPStatus(context.Background(), m.executionSession); err == nil {
			m.mcpStatuses = statuses
		}
	}
	if ev.Type == agent.EventCancelled || ev.Type == agent.EventFailed {
		reason := "turn cancelled"
		if ev.Type == agent.EventFailed {
			reason = "tool interrupted: turn failed"
			m.panes.FailRunning(reason)
		} else {
			m.panes.CancelRunning("tool interrupted: turn cancelled")
		}
		m.turnActive, m.clientTurnStarted, m.clientTurnID = false, false, ""
		if ev.Type == agent.EventFailed {
			m.agentState = "FAILED"
		} else {
			m.agentState = "CANCELLED"
		}
		m.status = reason
		if ev.Type == agent.EventCancelled && m.executionAPI != nil {
			m.clientQueuePaused = true
		}
	} else if ev.Type == agent.EventCompleted {
		m.turnActive, m.clientTurnStarted, m.clientTurnID = false, false, ""
		m.agentState, m.status = "COMPLETED", "ready"
		m.panes.FailRunning("tool interrupted: turn completed without tool result")
	}
	if ev.Type == agent.EventConfigChanged && m.executionAPI != nil {
		m.refreshClientConfiguration()
	}
	if ev.Type == agent.EventStarted {
		if wrapped.TurnID != "" {
			m.clientTurnID = wrapped.TurnID
		}
		m.turnActive = true
		m.status = "working"
		m.agentState = "THINKING"
	}
	if ev.Type == agent.EventInteractionRequested {
		var wire struct {
			ID        string `json:"id"`
			SessionID string `json:"session_id"`
			TurnID    string `json:"turn_id"`
			AgentID   string `json:"agent_id"`
			Kind      string `json:"kind"`
			ToolName  string `json:"tool_name"`
			Reason    string `json:"reason"`
			Arguments string `json:"arguments"`
			Questions []struct {
				Question string   `json:"question"`
				Choices  []string `json:"choices"`
			}
		}
		if json.Unmarshal(ev.Data, &wire) == nil {
			item := client.Interaction{ID: wire.ID, SessionID: wire.SessionID, TurnID: wire.TurnID, AgentID: wire.AgentID, Kind: wire.Kind, ToolName: wire.ToolName, Reason: wire.Reason, Arguments: wire.Arguments}
			for _, q := range wire.Questions {
				item.Questions = append(item.Questions, client.Question{Question: q.Question, Options: q.Choices})
			}
			m.showClientInteraction(item)
		}
		return nil
	}
	if ev.Type == agent.EventInteractionResolved {
		var wire struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(ev.Data, &wire)
		for worker, list := range m.clientPendingByAgent {
			kept := list[:0]
			for _, item := range list {
				if item.ID != wire.ID {
					kept = append(kept, item)
				}
			}
			if len(kept) == 0 {
				delete(m.clientPendingByAgent, worker)
			} else {
				m.clientPendingByAgent[worker] = kept
			}
		}
		return nil
	}
	m.handleEvent(ev)
	if ev.Type == agent.EventCompleted || ev.Type == agent.EventCancelled || ev.Type == agent.EventFailed {
		m.turnActive = false
		m.clientTurnStarted = false
		m.clientTurnID = ""
		m.turnCancel = nil
	}
	return nil
}

func busyAgentState(state string) bool {
	switch state {
	case "THINKING", "WORKING", "STREAMING", "GENERATING TOOL CALL", "WAITING":
		return true
	}
	return false
}

func (m *Model) applyExecutionSnapshot(snapshot client.Snapshot) {
	m.clientTurnID = snapshot.ActiveTurnID
	m.turnActive = snapshot.ExecutionState == gateway.ExecutionRunning || snapshot.ExecutionState == gateway.ExecutionCancelling
	m.clientTurnStarted = m.turnActive
	if m.turnActive {
		if snapshot.ExecutionState == gateway.ExecutionCancelling {
			m.status = "cancelling"
			if !busyAgentState(m.agentState) && m.agentState != "COMPLETED" && m.agentState != "CANCELLED" && m.agentState != "FAILED" {
				m.agentState = "THINKING"
			}
			return
		}
		// A snapshot refresh during an active turn must not erase finer-grained
		// provider/tool activity state (STREAMING, WORKING, WAITING, etc.) or
		// retry guidance; otherwise repeated refreshes flash THINKING/ERROR.
		if !busyAgentState(m.agentState) && m.agentState != "FAILED" && m.agentState != "CANCELLED" {
			m.agentState = "THINKING"
		}
		switch m.status {
		case "", "ready", "event stream closed", "turn complete", "turn cancelled":
			m.status = "working"
		}
		return
	}
	if busyAgentState(m.agentState) || m.agentState == "" {
		m.agentState = "READY"
		m.status = "ready"
		return
	}
	// Preserve terminal state and its actionable status (for example the
	// provider failure message) when a trailing idle snapshot refresh arrives.
	if m.status == "" {
		m.status = "ready"
	}
}

func (m *Model) applyClientSnapshot(snapshot client.Snapshot) {
	m.applyClientSnapshotState(snapshot, true)
}

func (m *Model) applyClientSnapshotState(snapshot client.Snapshot, restoreHistory bool) {
	// Update MCP status internally without opening an unsolicited overlay.
	// Background MCP status updates must not interrupt the user's workflow.
	m.mcpStatuses = snapshot.MCP
	m.clientContext = snapshot.ContextUsage
	m.contextTokensValid = false
	if snapshot.Todo != nil {
		m.renderTodo(*snapshot.Todo)
	}
	m.renderClientSubagents(snapshot.Subagents)
	m.clientModel, m.clientExecutionMode, m.clientPermissionMode, m.clientUsageCost = "unknown", "gateway", "unknown", "unknown"
	if snapshot.Configuration != nil {
		m.clientExecutionMode = "gateway"
		m.clientPermissionMode = snapshot.Configuration.SessionPermission
		m.clientModel = snapshot.Configuration.SessionModel
		m.clientExecutionMode = "gateway"
	}
	m.clientUsageCost = "unknown"
	if m.executionAPI != nil {
		if records, err := m.executionAPI.Usage(context.Background(), m.executionSession); err == nil {
			m.clientUsage = records
			var total float64
			known := false
			for _, record := range records {
				if record.CostKnown && record.CostUSD != nil {
					total += *record.CostUSD
					known = true
				}
			}
			if known {
				m.clientUsageCost = fmt.Sprintf("$%.4f", total)
			}
		}
	}
	if m.executionAPI == nil {
		m.clientModel, m.clientPermissionMode, m.clientExecutionMode, m.clientUsageCost = "unknown", "unknown", "unknown", "unknown"
	}
	if restoreHistory {
		m.lastSequence = snapshot.Sequence
	}
	var messages []agent.Message
	for _, msg := range snapshot.Messages {
		x := agent.Message{Role: msg.Role, Content: msg.Content, ToolCallID: msg.ToolCallID}
		for _, call := range msg.ToolCalls {
			x.ToolCalls = append(x.ToolCalls, agent.ToolCall{ID: call.ID, Name: call.Name, Arguments: json.RawMessage(call.Arguments)})
		}
		messages = append(messages, x)
	}
	m.setSnapshot(messages)
	if restoreHistory && m.executionAPI != nil {
		m.clientHistoryGen++
		m.clientHistoryBusy = false
		m.goalChatKeys = nil

		oldOffset, oldTotal := m.clientHistoryOffset, m.clientHistoryTotal
		history, err := m.boundedClientHistoryTail(context.Background())
		if err == nil {
			p := m.panes.Panes[ChatPaneID]
			p.Blocks = nil
			p.Content = ""
			p.renderCache = nil
			m.chatAssistantClosed = false

			m.restoreClientHistoryRecords(p, trimHistoryToSnapshotStream(history, snapshot))
			if m.chatFollow {
				p.Scroll = -1
			}
		} else {
			m.clientHistoryOffset, m.clientHistoryTotal = oldOffset, oldTotal
			if len(m.panes.Panes[ChatPaneID].Blocks) == 0 {
				m.restoreClientChat(messages[max(0, len(messages)-clientHistoryPageSize):])
			}
		}
	}
	if snapshot.Goal != nil {
		m.applyGoal(snapshot.Goal)
		m.showGoal(snapshot.Goal)
	} else {
		m.clientGoal = nil
	}
	// Apply execution snapshot BEFORE restoring tool panes from history,
	// so we can properly distinguish active vs completed tools.
	m.applyExecutionSnapshot(snapshot)

	// Restore tool panes from history records in the snapshot.
	// This ensures completed tools are properly marked as completed,
	// not left in RUNNING state when reconnecting.
	if m.executionAPI != nil && restoreHistory {
		m.restoreToolPanesFromHistory(snapshot.Messages)
	}
	m.finalizePanesForSnapshot(snapshot)

	m.clientQueue = append([]gateway.QueuedMessage(nil), snapshot.Queue.Messages...)
	m.rememberQueueMessages(m.clientQueue)
	m.clientQueuePaused = snapshot.Queue.Paused
	m.clientSideQuestionsMu.Lock()
	m.clientSideQuestions = append([]client.SideQuestion(nil), snapshot.SideQuestions...)
	m.clientSideQuestionsMu.Unlock()
	for _, item := range snapshot.Interactions {
		m.showClientInteraction(item)
	}
}

// trimHistoryToSnapshotStream removes text records that were persisted before
// their corresponding gateway event advanced the snapshot sequence. A history
// read can race that publish, so the same delta may otherwise appear in both
// the restored transcript and the stream that follows this snapshot.
func trimHistoryToSnapshotStream(records []client.HistoryRecord, snapshot client.Snapshot) []client.HistoryRecord {
	if (snapshot.ExecutionState != gateway.ExecutionRunning && snapshot.ExecutionState != gateway.ExecutionCancelling) || snapshot.ActiveTurnID == "" {
		return records
	}
	streamPrefix := snapshot.ActiveStreamText
	if streamPrefix == "" {
		return records
	}
	turnKey := ""
	for _, record := range records {
		if record.Type == "user_message" {
			turnKey = record.ID
		}
	}
	if turnKey == "" {
		return records
	}
	start := 0
	for i, record := range records {
		if record.TurnID == turnKey && (record.Type == "response_reset" || record.Type == "tool_calls" || record.Type == "compaction") {
			start = i + 1
		}
	}
	var persisted strings.Builder
	for _, record := range records[start:] {
		if record.TurnID == turnKey && record.Type == "assistant_delta" {
			persisted.WriteString(record.Content)
		}
	}
	if persisted.Len() <= len(streamPrefix) || !strings.HasPrefix(persisted.String(), streamPrefix) {
		return records
	}

	remaining := len(streamPrefix)
	trimmed := make([]client.HistoryRecord, 0, len(records))
	for i, record := range records {
		if i < start || record.TurnID != turnKey || record.Type != "assistant_delta" {
			trimmed = append(trimmed, record)
			continue
		}
		if remaining >= len(record.Content) {
			remaining -= len(record.Content)
			trimmed = append(trimmed, record)
			continue
		}
		if remaining > 0 {
			record.Content = record.Content[:remaining]
			trimmed = append(trimmed, record)
			remaining = 0
		}
	}
	return trimmed
}

func (m *Model) showClientInteraction(item client.Interaction) {
	if item.SessionID != "" && item.SessionID != m.executionSession {
		return
	}
	if item.AgentID != "" {
		list := m.clientPendingByAgent[item.AgentID]
		for _, old := range list {
			if old.ID == item.ID {
				return
			}
		}
		m.clientPendingByAgent[item.AgentID] = append(list, item)
		if m.nestedIDs[m.focus] != item.AgentID {
			return
		}
		m.presentClientInteraction(item)
		return
	}
	m.presentClientInteraction(item)
}
func (m *Model) presentClientInteraction(item client.Interaction) {
	m.pendingClientInteraction = &item
	switch item.Kind {
	case string(gateway.InteractionApproval):
		approval := &permissions.Approval{Info: permissions.ApprovalInfo{ToolName: item.ToolName, Arguments: item.Arguments, Reason: item.Reason}}
		m.approval = approval
		m.overlay = approvalOverlay(approval, 0)
		m.approvalChoice = 0
		m.status = "waiting for permission"
	case string(gateway.InteractionClarification):
		req := &interaction.Request{Questions: make([]interaction.Question, 0, len(item.Questions))}
		for _, q := range item.Questions {
			req.Questions = append(req.Questions, interaction.Question{Question: q.Question, Choices: q.Options})
		}
		focused := m.focus
		m.startClarification(req)
		if item.AgentID != "" {
			m.focus = focused
		}
	}
}

func (m *Model) handleClientInteractionKey(msg tea.KeyMsg) (bool, tea.Cmd) {
	item := m.pendingClientInteraction
	if item == nil {
		return false, nil
	}
	if item.SessionID != "" && item.SessionID != m.executionSession {
		return true, nil
	}
	if item.AgentID != "" && item.AgentID != m.nestedIDs[m.focus] {
		return true, nil
	}
	answers := []string{}
	if item.Kind == string(gateway.InteractionApproval) {
		switch msg.String() {
		case "up", "left", "shift+tab":
			m.approvalChoice = 0
			return true, nil
		case "down", "right", "tab":
			m.approvalChoice = 1
			return true, nil
		case "y", "Y":
			answers = []string{"true"}
		case "n", "N", "esc":
			answers = []string{"false"}
		case "enter":
			if m.approvalChoice == 0 {
				answers = []string{"true"}
			} else {
				answers = []string{"false"}
			}
		default:
			return true, nil
		}
	} else {
		if msg.String() == "esc" {
			return true, m.cancelClientTurn()
		}
		if msg.String() != "enter" {
			return false, nil
		}
		text := strings.TrimSpace(m.input.Value())
		if text == "" {
			m.status = "type an answer before submitting"
			return true, nil
		}
		answers = append(answers, text)
	}
	m.pendingClientInteraction = nil
	m.approval = nil
	m.clearClarification()
	m.overlay = ""
	api, id := m.executionAPI, m.executionSession
	return true, func() tea.Msg {
		err := api.RespondInteraction(context.Background(), id, item.TurnID, item.ID, answers)
		if err != nil {
			return clientResultMsg{session: id, result: agent.Result{Err: err}}
		}
		return nil
	}
}

func (m *Model) cancelClientTurn() tea.Cmd {
	if m.executionAPI == nil || !m.turnActive || m.clientTurnID == "" {
		m.status = "no active client turn"
		return nil
	}
	api, id := m.executionAPI, m.executionSession
	return func() tea.Msg {
		err := api.Cancel(context.Background(), id)
		if err != nil {
			return clientResultMsg{session: id, result: agent.Result{Err: err}}
		}
		return nil
	}
}

func (m *Model) finishClientTurn(result agent.Result) {
	m.turnActive = false
	m.clientTurnStarted = false
	m.pendingClientInteraction = nil
	m.turnCancel = nil
	if result.Err != nil {
		if errors.Is(result.Err, context.Canceled) || errors.Is(result.Err, context.DeadlineExceeded) {
			m.status = "turn cancelled"
			m.agentState = "CANCELLED"
			m.panes.CancelRunning("tool interrupted: turn cancelled")
		} else {
			m.status = result.Err.Error()
			m.agentState = "FAILED"
			m.panes.FailRunning("tool interrupted: turn failed")
		}
	} else {
		m.status = "ready"
		if m.agentState != "CANCELLED" {
			m.agentState = "COMPLETED"
		}
		m.panes.FailRunning("tool interrupted: turn completed without tool result")
	}
}
func (m *Model) clientStreamEnded() {
	if m.attachment != nil && m.executionAPI != nil {
		m.status = "event stream closed"
	}
}
func (m *Model) refreshClientSnapshot() tea.Cmd {
	api, id := m.executionAPI, m.executionSession
	return func() tea.Msg {
		sub, err := client.SubscribePresentation(context.Background(), api, id, 0)
		if err != nil {
			return clientRefreshMsg{session: id, err: err}
		}
		defer sub.Close()
		return clientRefreshMsg{session: id, snapshot: sub.Snapshot}
	}
}
func (m *Model) reattachClient() tea.Cmd {
	if m.executionAPI == nil ||
		m.attachment == nil ||
		m.clientAttachmentCtx == nil {
		return nil
	}

	old := m.attachment
	if m.clientReconnecting == old {
		return nil
	}

	m.clientReconnecting = old
	m.status = "reconnecting to gateway"

	api := m.executionAPI
	id := m.executionSession
	ctx := m.clientAttachmentCtx

	return func() tea.Msg {
		for ctx.Err() == nil {
			sub, err := client.SubscribePresentation(ctx, api, id, 0)
			if err == nil {
				if ctx.Err() != nil {
					sub.Close()
					return nil
				}
				return clientReconnectMsg{
					previous: old,
					next:     sub,
				}
			}

			select {
			case <-ctx.Done():
				return nil
			case <-time.After(500 * time.Millisecond):
			}
		}
		return nil
	}
}

func (m *Model) Init() tea.Cmd {
	if m.initialPrompt != "" {
		prompt := m.initialPrompt
		m.initialPrompt = ""
		return tea.Batch(tickCmd(tickIntervalFor(true)), m.waitApproval(), m.waitClarification(), m.startTurn(prompt), m.waitSubagentEvent(), m.waitParentMessages(), m.waitClientEvent())
	}
	return tea.Batch(tickCmd(tickIntervalFor(false)), m.waitApproval(), m.waitClarification(), m.waitSubagentEvent(), m.waitParentMessages(), m.waitClientEvent())
}

// waitApproval blocks in a tea command until the runtime asks for permission.
func (m *Model) waitApproval() tea.Cmd {
	if m.permissions == nil {
		return nil
	}
	requests := m.permissions.Broker().Requests()
	return func() tea.Msg {
		approval, ok := <-requests
		if !ok {
			return approvalClosedMsg{}
		}
		return approvalRequestMsg{approval: approval}
	}
}

func tickCmd(interval time.Duration) tea.Cmd {
	return tea.Tick(interval, func(now time.Time) tea.Msg { return tickMsg(now) })
}

// tickIntervalFor avoids forcing a full render every second while the client
// is idle. Expiry and spinner timing still run at 1 Hz during a turn.
func tickIntervalFor(active bool) time.Duration {
	if active {
		return time.Second
	}
	return 5 * time.Second
}

func (m *Model) isActive() bool {
	if m.turnActive || len(m.nested) > 0 {
		return true
	}
	switch m.agentState {
	case "THINKING", "WORKING", "WAITING", "STREAMING", "GENERATING TOOL CALL":
		return true
	}
	for _, pane := range m.panes.Panes {
		if pane.Status == PaneRunning {
			return true
		}
	}
	return len(m.panes.Queue) > 0
}

func waitEvent(events <-chan agent.Event) tea.Cmd {
	return func() tea.Msg {
		event, ok := <-events
		if !ok {
			return eventClosedMsg{}
		}
		return eventMsg{event}
	}
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if _, isKey := msg.(tea.KeyMsg); !isKey {
		// Only back-to-back key messages can be two halves of one split
		// escape sequence; any other message ends the hold.
		m.reassembler.releaseEscHold()
	}
	if key, ok := msg.(tea.KeyMsg); ok && m.attached == nil && m.approval == nil && m.clarification == nil {
		if m.overlay == "" {
			if child, _, _, inside := m.focusedNested(); inside && key.String() != "ctrl+tab" && (key.String() != "ctrl+c" || child.hasTextSelection()) {
				if nestedChildAcceptsUserKey(child, key) {
					_, cmd := child.Update(key)
					return m, cmd
				}
				m.status = "subagents are managed by the main agent; observation only"
				return m, nil
			}
		}
	}
	if mouse, ok := msg.(tea.MouseMsg); ok && m.attached == nil {
		if child, _, rect, inside := m.nestedAt(mouse.X, mouse.Y); inside {
			local := mouse
			local.X -= rect.X
			local.Y -= rect.Y
			_, cmd := child.Update(local)
			return m, cmd
		}
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.panes.Resize(msg.Width, max(1, msg.Height-7))
		if m.usageLines != nil {
			m.renderUsageOverlay()
		}
		m.input.SetWidth(max(1, msg.Width-4))
		m.resizeNested()
		return m, m.repositionInput()
	case tickMsg:
		if m.agentState == "THINKING" || m.agentState == "WORKING" ||
			m.agentState == "STREAMING" || m.agentState == "GENERATING TOOL CALL" {
			m.spinnerFrame = (m.spinnerFrame + 1) % len(agentSpinnerFrames)
		}
		m.expireTodoPane(time.Time(msg))
		m.panes.Expire(time.Time(msg))
		m.cleanupNested()
		cmds := m.syncSubagents()
		for _, child := range m.nested {
			_, _ = child.Update(msg)
		}
		return m, tea.Batch(append(cmds, tickCmd(tickIntervalFor(m.isActive())))...)
	case subagentEventMsg:
		cmd := m.handleSubagentEvent(msg.event)
		return m, tea.Batch(cmd, m.waitSubagentEvent())
	case parentMessagesReadyMsg:
		if msg.session != m.sessionID() {
			return m, nil
		}
		if m.attached != nil || m.turnActive {
			m.subagents.NotifyParentMessages()
			return m, nil
		}
		if !m.subagents.HasMessages() {
			return m, m.waitParentMessages()
		}
		// Start a neutral continuation; Runtime drains the mailbox into context.
		return m, m.resumeSubagentTurn()
	case nestedEventMsg:
		return m, m.handleNestedEvent(msg)
	case nestedEventClosedMsg:
		delete(m.nestedEvents, msg.id)
		return m, nil
	case nestedApprovalMsg:
		if child := m.nested[msg.id]; child != nil {
			child.approval = msg.approval
			child.approvalChoice = 0
			child.overlay = approvalOverlay(msg.approval, 0)
			child.status = "waiting for permission"
		}
		return m, m.waitNestedApproval(msg.id)
	case nestedApprovalClosedMsg:
		return m, nil
	case nestedClarificationMsg:
		if child := m.nested[msg.id]; child != nil {
			child.startClarification(msg.request)
		}
		return m, m.waitNestedClarification(msg.id)
	case sessionSearchMsg:
		if m.browser == nil || msg.generation != m.browser.generation || msg.query != m.browser.query {
			return m, nil
		}
		m.browser.matches = msg.matches
		if msg.err != nil {
			m.browser.notice = msg.err.Error()
		} else if len(msg.matches) > 0 {
			m.browser.notice = fmt.Sprintf("%d transcript matches · select a result and press Enter", len(msg.matches))
		} else {
			m.browser.notice = "No transcript matches"
		}
		m.renderSessionsBrowser()
		return m, nil
	case sessionHistoryMsg:
		if m.browser == nil || msg.generation != m.browser.generation {
			return m, nil
		}
		for _, loaded := range msg.entries {
			for i := range m.browser.entries {
				if m.browser.entries[i].ID == loaded.ID {
					m.browser.entries[i].Preview = loaded.Preview
					if m.browser.entries[i].Title == m.browser.entries[i].ID && loaded.Title != "" {
						m.browser.entries[i].Title = loaded.Title
					}
					break
				}
			}
		}
		m.renderSessionsBrowser()
		return m, nil
	case sessionPreviewMsg:
		if m.browser == nil || msg.generation != m.browser.previewGeneration {
			return m, nil
		}
		for i := range m.browser.entries {
			if m.browser.entries[i].ID == msg.entry.ID {
				m.browser.entries[i].Preview = msg.entry.Preview
				if m.browser.entries[i].Title == m.browser.entries[i].ID {
					m.browser.entries[i].Title = msg.entry.Title
				}
				break
			}
		}
		m.renderSessionsBrowser()
		return m, nil
	case sessionSearchAroundMsg:
		if msg.generation != browserGeneration.Load() {
			return m, nil
		}
		m.jumpToSearchMatch(msg)
		return m, nil
	case clientGoalMsg:
		if m.staleClientSession(msg.session) {
			return m, nil
		}
		if msg.err != nil {
			m.status = "goal status failed: " + msg.err.Error()
		} else {
			m.applyGoal(msg.goal)
			m.showGoal(msg.goal)
		}
		return m, nil
	case clientGoalActionMsg:
		if m.staleClientSession(msg.session) {
			return m, nil
		}
		if msg.err != nil {
			m.status = "goal action failed: " + msg.err.Error()
			return m, nil
		}
		api := m.executionAPI
		return m, func() tea.Msg {
			g, err := api.GoalStatus(context.Background(), msg.session)
			return clientGoalMsg{session: msg.session, goal: g, err: err}
		}
	case clientEventMsg:
		if msg.subscription == nil || msg.subscription != m.attachment {
			return m, nil
		}
		cmd := m.consumeClientEvent(msg.event)
		return m, tea.Batch(cmd, m.waitClientEvent())
	case clientInteractionMsg:
		m.showClientInteraction(msg.item)
		return m, nil
	case clientSubagentsMsg:
		if m.staleClientSession(msg.session) {
			return m, nil
		}
		if msg.err != nil {
			m.status = msg.err.Error()
		} else {
			m.renderClientSubagents(msg.items)
		}
		return m, nil
	case clientUsageRefreshMsg:
		if m.staleClientSession(msg.session) {
			return m, nil
		}
		if msg.err == nil {
			m.clientUsage = msg.records
			m.updateClientUsageCost(msg.records)
			if m.usageLines != nil {
				m.usageLines = strings.Split(clientUsageOverlay(msg.records, m.executionSession, m.clientContext), "\n")
				m.renderUsageOverlay()
			}
		}
		return m, nil
	case clientUsageMsg:
		if m.staleClientSession(msg.session) {
			return m, nil
		}
		if msg.err != nil {
			m.status = "usage query failed: " + msg.err.Error()
		} else {
			m.clientUsage = msg.records
			m.updateClientUsageCost(msg.records)
			m.usageLines = strings.Split(clientUsageOverlay(msg.records, m.executionSession, m.clientContext), "\n")
			m.renderUsageOverlay()
		}
		return m, nil
	case clientMCPMsg:
		if m.staleClientSession(msg.session) {
			return m, nil
		}
		if msg.err != nil {
			m.status = msg.err.Error()
		} else {
			m.overlay = mcpClientOverlay(msg.statuses)
		}
		return m, nil
	case clientMCPSetMsg:
		if m.staleClientSession(msg.session) {
			return m, nil
		}
		if msg.err != nil {
			m.status = msg.err.Error()
			return m, nil
		}
		return m, m.clientMCPStatus()
	case clientSkillMsg:
		if m.staleClientSession(msg.session) {
			return m, nil
		}
		if msg.err != nil {
			m.status = msg.err.Error()
			return m, nil
		}
		if msg.skills != nil {
			if len(msg.skills) == 0 {
				m.overlay = "Skill unavailable"
			} else {
				m.overlay = "Skill: " + msg.skills[0].Skill.Name + "\n\n" + msg.skills[0].Content
			}
			return m, nil
		}
		if len(msg.list) == 0 {
			m.overlay = "No Agent Skills installed.\n\nGlobal: ~/.config/featheragent/skills\nProject: .featheragent/skills"
			return m, nil
		}
		var body strings.Builder
		body.WriteString("Agent Skills\n\n")
		for _, skill := range msg.list {
			fmt.Fprintf(&body, "%-24s %-8s %s\n", "/"+skill.Name, skill.Scope, skill.Description)
		}
		body.WriteString("\nUse /skills <name> to view instructions, or /<name> to invoke a skill.")
		m.overlay = body.String()
		return m, nil
	case clientSkillInvokeMsg:
		if m.staleClientSession(msg.session) {
			return m, nil
		}
		if msg.err != nil {
			m.status = msg.err.Error()
			return m, nil
		}
		if msg.turn.Events == nil && msg.turn.Result == nil {
			m.status = "queued skill " + msg.name
			return m, m.refreshClientSnapshot()
		}
		m.status = "working · skill " + msg.name
		m.turnActive = true
		m.clientTurnStarted = true
		sessionID := m.executionSession
		return m, func() tea.Msg {
			for range msg.turn.Events {
			}
			result := <-msg.turn.Result
			return clientResultMsg{session: sessionID, result: result}
		}
	case clientResultMsg:
		if m.executionAPI != nil && msg.session != m.executionSession {
			return m, nil
		}
		m.finishClientTurn(msg.result)
		if m.executionAPI != nil {
			return m, m.refreshClientSnapshot()
		}
		return m, nil
	case clientSteerMsg:
		if m.staleClientSession(msg.session) {
			return m, nil
		}
		if msg.err != nil {
			m.status = "steering failed: " + msg.err.Error()
		} else {
			m.status = "steering accepted by gateway"
		}
		return m, nil
	case clientQueueActionMsg:
		if m.staleClientSession(msg.session) {
			return m, nil
		}
		if msg.err != nil {
			m.status = msg.err.Error()
		} else {
			m.status = "queue " + msg.action + " requested"
		}
		return m, m.refreshClientSnapshot()
	case clientRefreshMsg:
		if m.staleClientSession(msg.session) {
			return m, nil
		}
		if msg.err != nil {
			m.status = "snapshot refresh failed: " + msg.err.Error()
		} else {
			// Only apply snapshot if it's newer than our current state.
			// This prevents stale snapshots from regressing newer valid state.
			if msg.snapshot.Sequence > m.lastSequence {
				m.applyClientSnapshotState(msg.snapshot, false)
			} else if msg.snapshot.Sequence == m.lastSequence {
				// Same sequence: only apply if execution state is newer (running vs idle)
				// or if our view has not yet rendered the assistant response for the
				// current turn. Applying a same-sequence snapshot otherwise rebuilds the
				// chat pane from bounded history and duplicates the completed assistant
				// block.
				if msg.snapshot.ExecutionState == gateway.ExecutionRunning && m.clientTurnID == "" {
					// Snapshot shows running but we think we're idle - apply it.
					m.applyClientSnapshotState(msg.snapshot, false)
				} else if msg.snapshot.ExecutionState == gateway.ExecutionIdle && m.clientTurnID == "" && m.agentState != "COMPLETED" {
					// We have not finished the turn locally yet; apply the idle snapshot
					// so the client sees completion.
					m.applyClientSnapshotState(msg.snapshot, false)
				}
			}
		}
		return m, nil
	case clientReconnectMsg:
		if msg.previous != m.attachment ||
			msg.previous != m.clientReconnecting {
			msg.next.Close()
			return m, nil
		}

		m.attachment.Close()
		m.attachment = msg.next
		m.clientReconnecting = nil
		m.applyClientSnapshot(msg.next.Snapshot)
		return m, m.waitClientEvent()

	case clientStreamClosedMsg:
		if msg.subscription == nil || msg.subscription != m.attachment {
			return m, nil
		}
		m.clientStreamEnded()
		return m, m.reattachClient()
	case clientOlderHistoryMsg:
		m.applyClientOlderHistory(msg)
		return m, nil
	case eventMsg:
		m.handleEvent(msg.event)
		if m.turnEvents != nil {
			return m, waitEvent(m.turnEvents)
		}
		return m, nil
	case eventClosedMsg:
		m.finishReasoning()
		m.turnEvents = nil
		if m.turnResult != nil {
			return m, func() tea.Msg { return resultMsg{<-m.turnResult} }
		}
		return m, nil
	case resultMsg:
		m.finishReasoning()
		m.turnActive = false
		m.turnCancel = nil
		m.turnResult, m.steering = nil, nil
		if msg.result.Err != nil && (errors.Is(msg.result.Err, context.Canceled) || errors.Is(msg.result.Err, context.DeadlineExceeded)) {
			// The terminal event can be dropped while the turn is being torn
			// down. The result is the last word, so finalize any tool pane that
			// never received its own completion event.
			m.panes.CancelRunning("tool interrupted: turn cancelled")
		} else if msg.result.Err != nil {
			m.panes.FailRunning("tool interrupted: turn failed")
		} else {
			m.panes.FailRunning("tool interrupted: turn completed without tool result")
		}
		if msg.result.Err != nil {
			if errors.Is(msg.result.Err, context.Canceled) || errors.Is(msg.result.Err, context.DeadlineExceeded) {
				if m.agentState != "CANCELLED" {
					m.agentState = "CANCELLED"
				}
				m.status = "turn cancelled"
			} else {
				m.status = msg.result.Err.Error()
				if m.agentState != "CANCELLED" {
					m.agentState = "FAILED"
				}
			}
		} else {
			m.status = "ready"
			m.agentState = "COMPLETED"
		}
		if m.subagents != nil && m.subagents.HasMessages() {
			if errors.Is(msg.result.Err, context.Canceled) || errors.Is(msg.result.Err, context.DeadlineExceeded) {
				return m, m.waitParentMessages()
			}
			return m, m.resumeSubagentTurn()
		}
		if len(m.queued) > 0 {
			next := m.queued[0]
			m.queued = m.queued[1:]
			return m, m.startTurn(next)
		}
		return m, nil
	case btwMsg:
		if msg.err != nil {
			m.overlay = "Side question failed: " + msg.err.Error()
		} else {
			m.overlay = "Side question (not added to main context)\n\n" + msg.text
		}
		if m.executionAPI != nil && msg.question != "" {
			m.clientSideQuestionsMu.Lock()
			for _, q := range m.clientSideQuestions {
				if q.Question == msg.question && q.Completed {
					if q.Error != "" {
						m.overlay = "Side question failed: " + q.Error
					} else {
						m.overlay = "Side question (not added to main context)\n\n" + q.Answer
					}
					break
				}
			}
			m.clientSideQuestionsMu.Unlock()
		}
		return m, nil
	case clientCompactionStartedMsg:
		if m.staleClientSession(msg.session) {
			return m, nil
		}
		if msg.err != nil {
			m.overlay = "Compaction failed; context was preserved: " + msg.err.Error()
			return m, nil
		}
		m.status = "compacting context"
		m.overlay = "Compacting context…"
		m.turnActive = true
		session := m.executionSession
		return m, func() tea.Msg {
			for range msg.handle.Events {
			}
			if msg.handle.Result == nil {
				return clientCompactionDoneMsg{session: session}
			}
			r := <-msg.handle.Result
			return clientCompactionDoneMsg{session: session, err: r.Err}
		}
	case clientCompactionDoneMsg:
		if m.staleClientSession(msg.session) {
			return m, nil
		}
		m.turnActive = false
		m.clientTurnStarted = false
		if msg.err != nil {
			m.overlay = "Compaction failed; context was preserved: " + msg.err.Error()
		} else {
			m.overlay = "Context compacted\n\n" + msg.result.Summary
		}
		return m, m.refreshClientSnapshot()
	case compactMsg:
		if msg.err != nil {
			m.overlay = "Compaction failed; context was preserved: " + msg.err.Error()
		} else if msg.result.Removed == 0 {
			m.overlay = "Compaction skipped: no older context to summarize."
		} else {
			m.setSnapshot(msg.result.Context)
			m.overlay = "Context compacted\n\n" + msg.result.Summary
		}
		return m, nil
	case approvalRequestMsg:
		m.approval = msg.approval
		m.approvalChoice = 0
		m.overlay = approvalOverlay(msg.approval, m.approvalChoice)
		m.status = "waiting for permission"
		return m, nil
	case clarificationRequestMsg:
		m.startClarification(msg.request)
		return m, m.waitClarification()
	case approvalClosedMsg:
		return m, nil
	case inputPasteMsg:
		if msg.err != nil {
			m.status = "clipboard unavailable: " + msg.err.Error()
			return m, nil
		}
		return m, m.insertInputText(msg.text)
	case clipboardResultMsg:
		if msg.err != nil {
			m.status = "clipboard unavailable: " + msg.err.Error()
		} else {
			m.status = msg.note
		}
		return m, nil
	case tea.MouseMsg:
		if m.usageLines != nil {
			switch msg.Button {
			case tea.MouseButtonWheelUp:
				m.handleUsageKey("up")
			case tea.MouseButtonWheelDown:
				m.handleUsageKey("down")
			}
			return m, nil
		}
		return m, m.handleMouseEvent(mouseFromMsg(msg))
	case tea.KeyMsg:
		if m.pendingClientInteraction != nil {
			if m.pendingClientInteraction.AgentID != "" && m.pendingClientInteraction.AgentID != m.nestedIDs[m.focus] { /* preserve focused worker ownership */
			} else if handled, cmd := m.handleClientInteractionKey(msg); handled {
				return m, cmd
			}
		}
		if m.clarification != nil {
			if handled, cmd := m.handleClarificationKey(msg); handled {
				return m, cmd
			}
		}
		if handled, cmd := m.handleApprovalKey(msg); handled {
			return m, cmd
		}
		if m.form != nil {
			return m, m.handleFormKey(msg)
		}
		if m.browser != nil {
			return m, m.handleSessionsKey(msg)
		}
		if m.overlayOptions != nil {
			cmd := m.handleOverlayOptionsKey(msg)
			if m.overlayOptions != nil && m.overlayTitle != "" {
				m.overlay = sessionsOverlayLines(stripOverlayHighlight(m.overlay), m.overlayOptions, m.overlayIndex)
			}
			return m, cmd
		}
		if m.usageLines != nil {
			if msg.String() == "esc" {
				m.overlay = ""
				m.usageLines = nil
				return m, nil
			}
			m.handleUsageKey(msg.String())
			return m, nil
		}
		if m.overlay != "" {
			if m.usageLines != nil {
				if msg.String() == "esc" {
					m.overlay = ""
					m.usageLines = nil
					return m, nil
				}
				m.handleUsageKey(msg.String())
				return m, nil
			}
			if msg.String() == "esc" {
				m.overlay = ""
			}
			return m, nil
		}

		frag := m.reassembler.consume(msg)
		var flushCmd tea.Cmd
		if len(frag.flush) > 0 {
			// Held-back text is inserted first so message order is kept.
			flushCmd = m.insertInputText(string(frag.flush))
		}
		switch frag.kind {
		case fragmentHeld:
			return m, flushCmd
		case fragmentMouse:
			return m, m.handleMouseEvent(frag.mouse)
		case fragmentCSI:
			return m, m.handleCSIKey(frag.key)
		default:
			return m, tea.Batch(flushCmd, m.handleKeyMsg(msg))
		}
	default:
		// Whole escape sequences bubbletea reported but did not decode
		// (modifyOtherKeys / CSI-u) arrive as messages this package cannot
		// name; they are recognised by their string shape. While an overlay
		// is open they are keys like any other and are swallowed.
		if key, ok := keyFromUnknownCSI(msg); ok {
			if m.overlay != "" {
				if m.overlayOptions != nil {
					return m, nil
				}
				return m, nil
			}
			return m, m.handleCSIKey(key)
		}
		return m, m.updateInput(msg)
	}
}

// handleKeyMsg routes a keyboard message: input-selection keys first, then
// the pane-level shortcuts, then the textarea itself.
func (m *Model) handleKeyMsg(msg tea.KeyMsg) tea.Cmd {
	_ = msg.String()
	if handled, cmd := m.handleInputSelectionKey(msg); handled {
		return cmd
	}
	switch msg.String() {
	case "alt+c", "ctrl+shift+c":
		return m.copySelection()
	case "ctrl+c":
		if m.hasTextSelection() {
			return m.copySelection()
		}
		if m.executionAPI != nil && m.turnActive {
			return m.cancelClientTurn()
		}
		if m.turnCancel != nil {
			m.turnCancel()
		}
		return tea.Quit
	case "esc":
		if (m.turnCancel != nil || m.subagents != nil || (m.executionAPI != nil && m.turnActive)) && time.Since(m.lastEsc) < 400*time.Millisecond {
			if m.executionAPI != nil && m.turnActive {
				return m.cancelClientTurn()
			}
			if m.turnCancel != nil {
				m.turnCancel()
			}
			if m.subagents != nil {
				m.subagents.CancelAll()
			}
			m.status = "cancelling"
			m.lastEsc = time.Time{}
		} else {
			m.lastEsc = time.Now()
			m.status = "press Esc again to cancel"
		}
		return nil
	case "ctrl+tab":
		m.focusNext()
		return nil
	case "tab":
		if strings.HasPrefix(m.input.Value(), "/") {
			matches := commandMatches(m.input.Value())
			if len(matches) > 0 {
				return m.setInputValue(matches[0])
			}
		} else {
			m.focusNext()
		}
		return nil
	case "ctrl+enter", "shift+enter":
		_, selCmd := m.deleteInputSelection()
		return tea.Batch(selCmd, m.mutateInput(func() { m.input.InsertString("\n") }))
	case "left", "right":
		if pane := m.panes.Panes[m.focus]; pane != nil && pane.Kind != "chat" {
			if msg.String() == "right" {
				pane.ScrollX++
			} else {
				pane.ScrollX = max(0, pane.ScrollX-1)
			}
			return nil
		}
	case "enter":
		text := strings.TrimSpace(m.input.Value())
		if text != "" {
			m.resetInput()
			return m.handleInput(text)
		}
		return nil
	case "up":
		if m.overlayOptions != nil {
			return m.handleOverlayOptionsKey(msg)
		}
		if pane := m.panes.Panes[m.focus]; pane != nil && pane.ID != ChatPaneID {
			return m.scrollPane(pane, -1)
		}
		if m.input.Value() == "" && len(m.history) > 0 {
			if m.historyAt < 0 {
				m.historyAt = len(m.history)
			}
			if m.historyAt > 0 {
				m.historyAt--
			}
			return m.setInputValue(m.history[m.historyAt])
		}
	case "down":
		if m.overlayOptions != nil {
			return m.handleOverlayOptionsKey(msg)
		}
		if pane := m.panes.Panes[m.focus]; pane != nil && pane.ID != ChatPaneID {
			return m.scrollPane(pane, 1)
		}
		if m.historyAt >= 0 {
			m.historyAt++
			if m.historyAt >= len(m.history) {
				m.historyAt = -1
				m.resetInput()
				return nil
			}
			return m.setInputValue(m.history[m.historyAt])
		}
	case "pgup", "ctrl+up":
		if pane := m.panes.Panes[m.focus]; pane != nil {
			return m.scrollPanePage(pane, -1)
		}
		return nil
	case "pgdown", "ctrl+down":
		if pane := m.panes.Panes[m.focus]; pane != nil {
			return m.scrollPanePage(pane, 1)
		}
		return nil
	}
	if inputCursorKeys[msg.String()] {
		// The cursor is about to move: the selection it was anchored to is
		// no longer active.
		m.inputSel = nil
	}
	return m.updateInput(msg)
}

// handleInputSelectionKey applies the chat input's selection semantics before
// a key reaches the textarea. It reports whether the message was fully
// handled; when it was not, processing continues with the message itself.
func (m *Model) handleInputSelectionKey(msg tea.KeyMsg) (bool, tea.Cmd) {
	key := msg.String()
	// Plain typing replaces an active selection.
	if len(msg.Runes) > 0 && !msg.Alt {
		if m.inputSel.empty() {
			return false, nil
		}
		_, cmd := m.deleteInputSelection()
		return false, cmd
	}
	if !m.inputSel.empty() {
		if inputDeleteKeys[key] {
			_, cmd := m.deleteInputSelection()
			return true, cmd
		}
		if key == "ctrl+v" {
			// Delete the selection, then let the textarea paste over it.
			_, cmd := m.deleteInputSelection()
			return false, cmd
		}
	}
	switch key {
	case "ctrl+a":
		return true, m.selectAllInput()
	}
	if _, ok := shiftSelectionKeys[key]; ok {
		return true, m.extendInputSelection(key)
	}
	return false, nil
}

// handleCSIKey dispatches a key that arrived as a decoded escape sequence.
// Bindings that must never collapse into a plain control key (such as
// ctrl+shift+c, which would otherwise quit the app) are matched first.
func (m *Model) handleCSIKey(key csiKey) tea.Cmd {
	switch key.binding() {
	case "ctrl+shift+c":
		return m.copySelection()
	case "ctrl+shift+x":
		return m.cutInputSelection()
	case "ctrl+shift+v":
		return m.pasteInputCmd()
	case "ctrl+enter", "shift+enter", "ctrl+shift+enter":
		_, selCmd := m.deleteInputSelection()
		return tea.Batch(selCmd, m.mutateInput(func() { m.input.InsertString("\n") }))
	}
	msg, ok := key.keyMsg()
	if !ok {
		return nil
	}
	return m.handleKeyMsg(msg)
}

func (m *Model) handleInput(text string) tea.Cmd {
	if m.attached != nil {
		m.status = "subagents are managed by the main agent; observation only"
		return nil
	}
	m.history = append(m.history, text)
	m.historyAt = -1
	switch {
	case strings.HasPrefix(text, "/goal") && (text == "/goal" || strings.HasPrefix(text, "/goal ")):
		return m.goalCommand(strings.TrimSpace(strings.TrimPrefix(text, "/goal")))
	case text == "/copy":
		for i := len(m.snapshot) - 1; i >= 0; i-- {
			msg := m.snapshot[i]
			if msg.Role == "assistant" && strings.TrimSpace(msg.Content) != "" {
				return m.copyToClipboard(msg.Content, "latest assistant message copied")
			}
		}
		m.status = "no assistant message to copy"
		return nil
	case text == "/help":
		m.overlay = commandHelpText()
	case text == "/instructions":
		if m.runtime == nil || m.runtime.Agent.RefreshInstructions == nil {
			m.status = "Ask the agent to use the project_instructions tool to inspect active project guidance"
			break
		}
		content, files, _, err := m.runtime.Agent.RefreshInstructions()
		if err != nil {
			m.overlay = "Could not inspect project instructions: " + err.Error()
			break
		}
		if len(files) == 0 {
			m.overlay = "No project instruction files are active."
			break
		}
		var out strings.Builder
		out.WriteString("Active project instruction files:\n")
		for _, file := range files {
			out.WriteString("- " + file + "\n")
		}
		out.WriteString("\n" + content)
		m.overlay = out.String()
	case text == "/new":
		if m.executionAPI != nil {
			previous := m.attachment
			m.startNewClientSession()
			if m.attachment != nil && m.attachment != previous {
				return m.waitClientEvent()
			}
		} else {
			m.startNewSession()
		}
	case text == "/sessions":
		return m.openSessionsOverlay()
	case text == "/model":
		m.openModelOverlay()
	case text == "/providers":
		m.openProvidersOverlay()
	case text == "/settings":
		m.openSettingsOverlay()
	case text == "/clear":
		removed := m.clearPanes()
		if m.executionAPI != nil {
			return m.clientQueueAction("clear")
		}
		m.status = fmt.Sprintf("cleared %d pane(s)", removed)
	case text == "/queue pause":
		if m.executionAPI != nil {
			return m.clientQueueAction("pause")
		}
		m.status = "queue controls require client-backed session"
	case text == "/queue resume":
		if m.executionAPI != nil {
			return m.clientQueueAction("resume")
		}
		m.status = "queue controls require client-backed session"
	case text == "/queue clear":
		if m.executionAPI != nil {
			return m.clientQueueAction("clear")
		}
		m.status = "queue controls require client-backed session"
	case strings.HasPrefix(text, "/permissions"):
		m.handlePermissions(strings.TrimSpace(strings.TrimPrefix(text, "/permissions")))
	case text == "/quit":
		return tea.Quit
	case text == "/subagent" || strings.HasPrefix(text, "/subagent "):
		m.status = "direct subagent control is unavailable; ask the main agent to manage subagents"
	case text == "/cancel":
		if m.executionAPI != nil {
			m.status = "cancelling"
			return m.cancelClientTurn()
		}
		if m.turnCancel != nil {
			m.turnCancel()
		}
		if m.subagents != nil {
			m.subagents.CancelAll()
		}
	case text == "/compact":
		if m.executionAPI != nil {
			if m.turnActive {
				m.status = "wait for the active turn before compacting"
			} else {
				api, id := m.executionAPI, m.executionSession
				return func() tea.Msg {
					c, e := api.Compact(context.Background(), id)
					return clientCompactionStartedMsg{session: id, handle: c, err: e}
				}
			}
		} else if m.turnActive {
			m.status = "wait for the active turn before compacting"
		} else if m.runtime == nil || m.runtime.Agent.Compactor == nil {
			m.status = "compaction is not configured for this runtime"
		} else {
			return m.compactContext()
		}
	case text == "/usage":
		m.usageScroll = 0
		if m.executionAPI != nil {
			api, id := m.executionAPI, m.executionSession
			return func() tea.Msg {
				u, e := api.Usage(context.Background(), id)
				return clientUsageMsg{session: id, records: u, err: e}
			}
		} else {
			m.usageLines = strings.Split(usageOverlay(m.runtimeUsage(), m.sessionID(), m.contextTokenCount(), m.contextWindow()), "\n")
		}
		m.renderUsageOverlay()
	case text == "/mcp":
		if m.executionAPI != nil {
			return m.clientMCPStatus()
		}
		m.overlay = mcpOverlay(m.runtime)
	case strings.HasPrefix(text, "/mcp enable "):
		name := strings.TrimSpace(strings.TrimPrefix(text, "/mcp enable "))
		if m.executionAPI != nil {
			return m.clientMCPSet(name, true)
		}
		if err := setMCPIntegration(m.runtime, name, true); err != nil {
			m.status = err.Error()
		} else {
			m.contextTokensValid = false
			m.overlay = mcpOverlay(m.runtime)
		}
	case strings.HasPrefix(text, "/mcp disable "):
		name := strings.TrimSpace(strings.TrimPrefix(text, "/mcp disable "))
		if m.executionAPI != nil {
			return m.clientMCPSet(name, false)
		}
		if err := setMCPIntegration(m.runtime, name, false); err != nil {
			m.status = err.Error()
		} else {
			m.contextTokensValid = false
			m.overlay = mcpOverlay(m.runtime)
		}
	case text == "/skills" || strings.HasPrefix(text, "/skills "):
		return m.handleSkills(strings.TrimSpace(strings.TrimPrefix(text, "/skills")))
	case strings.HasPrefix(text, "/btw "):
		question := strings.TrimSpace(strings.TrimPrefix(text, "/btw "))
		if question == "" {
			m.status = "usage: /btw <prompt>"
		} else {
			return m.askSideQuestion(question)
		}
	case strings.HasPrefix(text, "/steer "):
		guidance := strings.TrimSpace(strings.TrimPrefix(text, "/steer "))
		if guidance == "" {
			m.status = "usage: /steer <prompt>"
		} else if m.executionAPI != nil {
			if !m.turnActive {
				m.status = "no active turn to steer"
			} else {
				api, id := m.executionAPI, m.executionSession
				m.status = "sending steering guidance"
				return func() tea.Msg {
					return clientSteerMsg{session: id, err: api.Steer(context.Background(), id, guidance)}
				}
			}
		} else if m.turnActive && guidance != "" {
			select {
			case m.steering <- guidance:
				m.status = "steering queued for next model round"
			default:
				m.status = "steering queue full"
			}
		} else {
			m.status = "no active turn to steer"
		}
	case strings.HasPrefix(text, "/"):
		name, argument := strings.TrimPrefix(text, "/"), ""
		if space := strings.IndexAny(name, " \t"); space >= 0 {
			argument = strings.TrimSpace(name[space+1:])
			name = name[:space]
		}
		if m.executionAPI != nil {
			return m.invokeSkill(strings.ToLower(name), argument)
		}
		if m.skills != nil {
			if _, ok := m.skills.Get(strings.ToLower(name)); ok {
				return m.invokeSkill(strings.ToLower(name), argument)
			}
		}
		m.status = "unknown command · /help"
	default:
		if m.executionAPI != nil {
			api, id := m.executionAPI, m.executionSession
			m.status = "submitting message to gateway queue"
			return func() tea.Msg {
				return clientQueueActionMsg{session: id, action: "submit", err: api.Queue(context.Background(), id, text)}
			}
		}
		if m.turnActive {
			m.queued = append(m.queued, text)
			m.status = fmt.Sprintf("queued %d message(s)", len(m.queued))
		} else {
			return m.startTurn(text)
		}
	}
	return nil
}

func (m *Model) clientQueueAction(action string) tea.Cmd {
	api, id := m.executionAPI, m.executionSession
	return func() tea.Msg {
		var err error
		switch action {
		case "pause":
			err = api.PauseQueue(context.Background(), id)
		case "resume":
			err = api.ResumeQueue(context.Background(), id)
		case "clear":
			err = api.ClearQueue(context.Background(), id)
		}
		return clientQueueActionMsg{session: id, action: action, err: err}
	}
}

func (m *Model) startTurn(text string) tea.Cmd {
	if m.attached != nil {
		m.status = "subagents are managed by the main agent; observation only"
		return nil
	}
	// Completed and failed panes belong to the turn that just ended. Clear
	// them before the new user turn adds its own activity, and let queued
	// messages wait until they actually start.
	m.clearCompletedPanes()
	if m.executionAPI != nil {
		return m.startClientTurn(text)
	}
	if m.runtime == nil {
		m.status = "session runtime is unavailable"
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.turnCancel = cancel
	m.steering = make(chan string, 16)
	m.turnEvents, m.turnResult = m.runtime.RunWithSteering(ctx, text, m.steering)
	m.turnActive = true
	m.status = "working"
	m.agentState = "THINKING"
	m.addChatMessage("user", text)
	return waitEvent(m.turnEvents)
}

func (m *Model) resumeSubagentTurn() tea.Cmd {
	if m.runtime == nil || m.turnActive || m.subagents == nil {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.turnCancel = cancel
	m.steering = nil
	m.turnEvents, m.turnResult = m.runtime.ResumeMailbox(ctx)
	m.turnActive = true
	m.status = "working"
	m.agentState = "THINKING"
	return waitEvent(m.turnEvents)
}

func (m *Model) compactContext() tea.Cmd {
	runtime := m.runtime
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		result, err := runtime.Compact(ctx)
		return compactMsg{result: result, err: err}
	}
}

func (m *Model) runtimeUsage() *usage.Tracker {
	if m.runtime == nil {
		return nil
	}
	return m.runtime.Usage
}

func (m *Model) sessionID() string {
	if m.executionAPI != nil {
		return m.executionSession
	}
	if m.runtime == nil {
		return ""
	}
	return m.runtime.Session.ID
}

func (m *Model) contextWindow() int {
	if m.executionAPI != nil {
		return m.clientContext.WindowTokens
	}
	if m.runtime == nil {
		return 0
	}
	return m.runtime.Agent.ContextWindow
}

func (m *Model) contextTokenCount() int {
	if m.contextTokensValid {
		return m.contextTokens
	}
	if m.executionAPI != nil {
		m.contextTokens = m.clientContext.UsedTokens
		m.contextTokensValid = true
		return m.contextTokens
	}
	if m.runtime == nil || m.runtime.Agent.Tokens == nil {
		return 0
	}
	var tools []agent.ToolSpec
	if m.runtime.Agent.Registry != nil {
		tools = m.runtime.Agent.Registry.Specs()
	}
	m.contextTokens = m.runtime.Agent.Tokens.CountRequest("", m.snapshot, tools)
	m.contextTokensValid = true
	return m.contextTokens
}

// setSnapshot replaces the context snapshot and invalidates the cached token
// estimate. Snapshot changes are the only time the full context needs to be
// tokenized again.
func (m *Model) setSnapshot(messages []agent.Message) {
	m.snapshot = append([]agent.Message(nil), messages...)
	m.contextTokens = 0
	m.contextTokensValid = false
}

// clearCompletedPanes removes panes left over from the previous turn while
// preserving running work, subagents, the chat pane and persistent panes.
func (m *Model) clearCompletedPanes() {
	if m.panes == nil {
		return
	}
	for _, id := range m.panes.ClearCompleted() {
		for call, pane := range m.callPanes {
			if pane == id {
				delete(m.callPanes, call)
			}
		}
	}
}

func (m *Model) clearPanes() int {
	if m.panes == nil {
		return 0
	}
	removed := m.panes.ClearCompleted()
	for call, pane := range m.callPanes {
		for _, id := range removed {
			if pane == id {
				delete(m.callPanes, call)
				break
			}
		}
	}
	if m.panes.Panes[m.focus] == nil {
		m.focus = ChatPaneID
	}
	if m.inputSel != nil {
		m.inputSel = nil
	}
	return len(removed)
}

func (m *Model) applySideQuestionUpdate(update gateway.SideQuestionUpdate) {
	m.clientSideQuestionsMu.Lock()
	defer m.clientSideQuestionsMu.Unlock()
	for i := range m.clientSideQuestions {
		if m.clientSideQuestions[i].ID == update.Question.ID {
			m.clientSideQuestions[i] = update.Question
			if update.Question.Completed && update.Question.Error == "" {
				m.overlay = "Side question (not added to main context)\n\n" + update.Question.Answer
			}
			return
		}
	}
	m.clientSideQuestions = append(m.clientSideQuestions, update.Question)
	if update.Question.Completed && update.Question.Error == "" {
		m.overlay = "Side question (not added to main context)\n\n" + update.Question.Answer
	}
}

func (m *Model) askSideQuestion(question string) tea.Cmd {
	if m.executionAPI != nil {
		api, id := m.executionAPI, m.executionSession
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		return func() tea.Msg {
			defer cancel()
			answer, err := api.SideQuestion(ctx, id, question)
			return btwMsg{text: answer, err: err, question: question}
		}
	}
	if m.runtime == nil || m.runtime.Agent.Provider == nil {
		m.status = "session provider is unavailable"
		return nil
	}
	snapshot := append([]agent.Message(nil), m.snapshot...)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	stream, errorsOut := m.runtime.AskSideQuestion(ctx, snapshot, question)
	return func() tea.Msg {
		defer cancel()
		var response strings.Builder
		finished := false
		for stream != nil || errorsOut != nil {
			select {
			case event, ok := <-stream:
				if !ok {
					stream = nil
					continue
				}
				response.WriteString(event.TextDelta)
				finished = finished || event.Finish
			case err, ok := <-errorsOut:
				if !ok {
					errorsOut = nil
				} else if err != nil {
					return btwMsg{err: err}
				}
			case <-ctx.Done():
				return btwMsg{err: ctx.Err()}
			}
		}
		if !finished {
			return btwMsg{err: fmt.Errorf("provider ended side question without a completed response")}
		}
		return btwMsg{text: response.String()}
	}
}

// rememberQueueMessages records queued message text by stable message ID so a
// later "scheduled" update renders the user's prompt exactly once without
// relying on text equality between distinct turns.
func (m *Model) rememberQueueMessages(messages []gateway.QueuedMessage) {
	if m.clientQueueTexts == nil {
		m.clientQueueTexts = make(map[string]string)
	}
	for _, message := range messages {
		if message.ID != "" {
			m.clientQueueTexts[message.ID] = message.Text
		}
	}
}

func (m *Model) addChatMessage(role, text string) {
	p := m.panes.Panes[ChatPaneID]
	p.Blocks = append(p.Blocks, ChatBlock{Kind: "message", Role: role, Content: text})
	m.chatAssistantClosed = false
	if m.chatFollow {
		p.Scroll = -1
	}
}

func (m *Model) appendReasoning(text string) {
	if text == "" {
		return
	}
	pane := m.panes.Panes[ChatPaneID]
	if len(pane.Blocks) > 0 && pane.Blocks[len(pane.Blocks)-1].Kind == "reasoning" && !pane.Blocks[len(pane.Blocks)-1].Finished {
		pane.Blocks[len(pane.Blocks)-1].Content += text
	} else {
		pane.Blocks = append(pane.Blocks, ChatBlock{Kind: "reasoning", Content: text, Expanded: true, StartedAt: time.Now()})
	}
	if m.chatFollow {
		pane.Scroll = -1
	}
}

func (m *Model) finishReasoning() {
	pane := m.panes.Panes[ChatPaneID]
	if len(pane.Blocks) == 0 {
		return
	}
	b := &pane.Blocks[len(pane.Blocks)-1]
	if b.Kind != "reasoning" || b.Finished {
		return
	}
	b.Finished = true
	if !b.StartedAt.IsZero() {
		b.Duration = time.Since(b.StartedAt).Round(100 * time.Millisecond)
	}
	if !b.Manual {
		m.changeBlockExpansion(pane, len(pane.Blocks)-1, false)
	}
}

// reasoningBodyRowCount mirrors how chatBodyRows expands a reasoning block, so
// viewport anchoring uses the same wrapping and the real viewport width.
func reasoningBodyRowCount(b ChatBlock, width int) int {
	if !b.Expanded {
		return 0
	}
	rendered := strings.TrimRight(renderMarkdown(b.Content, width), "\n")
	return len(wrapDisplayLines(rendered, width))
}

func paneReasoningBodyRowCount(p *Pane, index int, b ChatBlock, width int) int {
	if !b.Expanded {
		return 0
	}
	return len(cachedReasoningRows(p.blockCache(index, width), b.Content, width, true))
}

// changeBlockExpansion expands or collapses one block and keeps the content
// under the viewport top stable. Rows above the viewport are unchanged; rows
// below the block shift by the removed or added body rows.
func (m *Model) changeBlockExpansion(p *Pane, index int, expanded bool) {
	if index < 0 || index >= len(p.Blocks) {
		return
	}
	width, height, _ := m.paneMetrics(p)
	beforeRows := paneBodySource(p, width)
	scroll := p.Scroll
	top := resolveScroll(scroll, len(beforeRows), height)
	heading := -1
	for i, row := range beforeRows {
		if row.thoughtIndex == index {
			heading = i
			break
		}
	}
	b := &p.Blocks[index]
	oldBody := paneReasoningBodyRowCount(p, index, *b, width)
	b.Expanded = expanded
	newBody := paneReasoningBodyRowCount(p, index, *b, width)
	afterRows := paneBodySource(p, width)
	if scroll < 0 || heading < 0 {
		return
	}
	newTop := top
	if top > heading {
		if top <= heading+oldBody {
			// The top of the viewport was inside the block body that is going
			// away; keep the heading in place instead.
			newTop = heading
		} else {
			newTop = top - oldBody + newBody
		}
	}
	maxScroll := max(0, len(afterRows)-height)
	if maxScroll == 0 || newTop >= maxScroll {
		p.Scroll = -1
		return
	}
	p.Scroll = clampInt(newTop, 0, maxScroll)
}

func (m *Model) restoredToolCall(id, name, arguments string) *agent.ToolCall {
	if id == "" {
		return nil
	}
	if strings.TrimSpace(arguments) == "" {
		arguments = "{}"
	}
	return &agent.ToolCall{ID: id, Name: name, Arguments: json.RawMessage(arguments)}
}

// ensureRestoredToolPane materializes a historical tool pane without replaying
// live status transitions or resetting a pane that already reached a terminal
// state.
func (m *Model) ensureRestoredToolPane(call *agent.ToolCall) layout.ID {
	if call == nil || call.ID == "" || m.panes == nil {
		return ""
	}
	if m.callPanes == nil {
		m.callPanes = make(map[string]layout.ID)
	}
	if existing := m.callPanes[call.ID]; existing != "" && m.panes.Panes[existing] != nil {
		return existing
	}
	id := layout.ID(call.ID)
	if m.panes.Panes[id] != nil {
		m.callPanes[call.ID] = id
		return id
	}
	for i := range m.panes.Queue {
		if m.panes.Queue[i].Pane.ID == id {
			m.callPanes[call.ID] = id
			return id
		}
	}
	if !paneCreatesNormalPane(call.Name, call.Arguments) {
		return ""
	}
	pane := paneForTool(id, call.Name, call.Arguments, time.Now())
	visibleID, queued := m.panes.Add(pane)
	if queued {
		m.callPanes[call.ID] = id
		return id
	}
	if visibleID != "" {
		m.callPanes[call.ID] = visibleID
		return visibleID
	}
	return ""
}

func (m *Model) applyRestoredToolResult(call *agent.ToolCall, output, errText string) {
	if call == nil {
		return
	}
	id := m.ensureRestoredToolPane(call)
	if id == "" {
		return
	}
	if errText != "" {
		detail := output
		if strings.TrimSpace(detail) == "" || !strings.Contains(detail, errText) {
			detail = failedToolContent(detail, errors.New(errText))
		}
		m.panes.Complete(id, detail, true, nil)
		return
	}
	m.panes.Complete(id, output, false, nil)
}

// restoreClientHistory reconstructs goal records, reasoning blocks and tool
// panes from persisted history records without replaying chat message blocks,
// which are restored by restoreChatRecords. Paged history records carry tool
// calls and separate tool_result records (not nested results on the tool_calls
// record), so every lifecycle record type is replayed to ensure completed or
// failed tools never remain or revert to RUNNING.
func (m *Model) restoreClientHistory(records []client.HistoryRecord) {
	if m.panes == nil || m.panes.Panes[ChatPaneID] == nil {
		return
	}
	m.restoreClientHistoryRecordsMode(m.panes.Panes[ChatPaneID], records, false)
}

// restoreClientHistoryRecords replays chat messages, reasoning blocks, goal
// verdicts and tool lifecycle records in their persisted chronological order.
func (m *Model) restoreClientHistoryRecords(p *Pane, records []client.HistoryRecord) {
	m.restoreClientHistoryRecordsMode(p, records, true)
}

func (m *Model) restoreClientHistoryRecordsMode(p *Pane, records []client.HistoryRecord, restoreChat bool) {
	assistantOpen := false
	for _, r := range records {
		if r.Type == "goal_verdict" {
			m.restoreGoalHistory([]client.HistoryRecord{r})
			p.renderCache = nil
			assistantOpen = false
			continue
		}
		switch r.Type {
		case "user_message", "steering_message", "agent_message":
			if restoreChat {
				p.Blocks = append(p.Blocks, ChatBlock{Kind: "message", Role: "user", Content: r.Content})
			}
			assistantOpen = false
		case "assistant", "assistant_delta":
			if restoreChat {
				if assistantOpen && len(p.Blocks) > 0 && p.Blocks[len(p.Blocks)-1].Kind == "message" && p.Blocks[len(p.Blocks)-1].Role == "assistant" {
					p.Blocks[len(p.Blocks)-1].Content += r.Content
				} else {
					p.Blocks = append(p.Blocks, ChatBlock{Kind: "message", Role: "assistant", Content: r.Content})
					assistantOpen = true
				}
			}
		case "reasoning_delta", "reasoning_summary":
			assistantOpen = false
			if restoreChat {
				if len(p.Blocks) > 0 && p.Blocks[len(p.Blocks)-1].Kind == "reasoning" && !p.Blocks[len(p.Blocks)-1].Finished {
					p.Blocks[len(p.Blocks)-1].Content += r.Content
				} else {
					p.Blocks = append(p.Blocks, ChatBlock{Kind: "reasoning", Content: r.Content})
				}
			}
		case "reasoning_block":
			assistantOpen = false
			p.Blocks = append(p.Blocks, ChatBlock{Kind: "reasoning", Content: r.Content, Duration: r.Duration, Finished: true})
		case "response_reset":
			if restoreChat && len(p.Blocks) > 0 {
				last := p.Blocks[len(p.Blocks)-1]
				if (last.Kind == "message" && last.Role == "assistant") || (last.Kind == "reasoning" && !last.Finished) {
					p.Blocks = p.Blocks[:len(p.Blocks)-1]
				}
			}
			assistantOpen = false
		case "tool_calls", "tool_started", "tool_result", "tool_completed", "tool_failed", "process_completed", "process_failed", "turn_completed", "turn_cancelled", "turn_failed":
			assistantOpen = false
		}
		switch r.Type {
		case "tool_calls":
			for _, c := range r.Calls {
				call := m.restoredToolCall(c.ID, c.Name, c.Arguments)
				m.ensureRestoredToolPane(call)
				for _, result := range r.ToolResults {
					if result.ToolCallID == c.ID {
						m.applyRestoredToolResult(call, result.Output, result.Error)
					}
				}
			}
		case "tool_started":
			for _, c := range r.Calls {
				m.ensureRestoredToolPane(m.restoredToolCall(c.ID, c.Name, c.Arguments))
			}
			if len(r.Calls) == 0 {
				m.ensureRestoredToolPane(m.restoredToolCall(r.ToolCallID, r.ToolName, ""))
			}
		case "tool_result", "tool_completed", "tool_failed":
			if len(r.Calls) == 0 {
				call := m.restoredToolCall(r.ToolCallID, r.ToolName, "")
				m.applyRestoredToolResult(call, r.Output, r.Error)
			} else {
				for _, c := range r.Calls {
					call := m.restoredToolCall(c.ID, c.Name, c.Arguments)
					m.applyRestoredToolResult(call, r.Output, r.Error)
				}
			}
		case "turn_cancelled":
			m.panes.CancelRunning("tool interrupted: turn cancelled")
		case "turn_failed":
			m.panes.FailRunning("tool interrupted: turn failed")
		case "turn_completed":
			m.panes.FailRunning("tool interrupted: turn completed without tool result")
		case "user_message":
			// Any call left running before a new user turn was interrupted.
			m.panes.FailRunning("tool interrupted: previous turn ended")
		}
	}
	p.renderCache = nil
}

// clientHistoryPageSize bounds each transcript page fetched for the chat pane.
const clientHistoryPageSize = 500

// boundedClientHistoryTail loads the newest clientHistoryPageSize records of
// the attached session without ever materializing the full transcript. It
// prefers the paged API and falls back to the bounded preview API.
func (m *Model) boundedClientHistoryTail(ctx context.Context) ([]client.HistoryRecord, error) {
	api := m.executionAPI
	id := m.executionSession
	m.clientHistoryWindow = clientHistoryPageSize
	if paged, ok := api.(client.PagedHistoryAPI); ok {
		first, err := paged.HistoryPage(ctx, id, 0, 1)
		if err != nil {
			return nil, err
		}
		m.clientHistoryTotal = first.Total
		page, err := client.HistoryBefore(ctx, paged, id, first.Total, clientHistoryPageSize)
		if err != nil {
			return nil, err
		}
		m.clientHistoryOffset = page.Offset
		m.clientHistoryTotal = page.Total
		return page.Records, nil
	}
	if preview, ok := api.(client.TranscriptPreviewAPI); ok {
		records, err := preview.TranscriptPreview(ctx, id, clientHistoryPageSize)
		if err != nil {
			return nil, err
		}
		m.clientHistoryOffset, m.clientHistoryTotal = 0, len(records)
		return records, nil
	}
	return nil, errors.New("bounded history unavailable")
}

// clientOlderHistoryMsg delivers a page of older records fetched in a tea.Cmd.
type clientOlderHistoryMsg struct {
	records []client.HistoryRecord
	offset  int
	total   int
	gen     uint64
	session string
	err     error
}

// loadOlderClientHistory pages backwards through the transcript when the
// visible chat window reaches its top. Only one request may be in flight at a
// time; the response is discarded if the attachment changed while fetching.
func (m *Model) loadOlderClientHistory() tea.Cmd {
	api := m.executionAPI
	if api == nil || m.clientHistoryBusy {
		return nil
	}
	offset := m.clientHistoryOffset
	if offset <= 0 {
		return nil
	}
	paged, ok := api.(client.PagedHistoryAPI)
	if !ok {
		return nil
	}
	id := m.executionSession
	gen := m.clientHistoryGen
	m.clientHistoryGen++
	m.clientHistoryBusy = true
	return func() tea.Msg {
		page, err := client.HistoryBefore(context.Background(), paged, id, offset, clientHistoryPageSize)
		return clientOlderHistoryMsg{records: page.Records, offset: page.Offset, total: page.Total, gen: gen, session: id, err: err}
	}
}

func (m *Model) applyClientOlderHistory(msg clientOlderHistoryMsg) {
	if msg.session != m.executionSession {
		return
	}
	if msg.gen != m.clientHistoryGen-1 && msg.gen != m.clientHistoryGen {
		return
	}
	m.clientHistoryBusy = false
	if msg.err != nil {
		return
	}
	if len(msg.records) == 0 {
		return
	}
	p := m.panes.Panes[ChatPaneID]
	old := p.Blocks
	p.Blocks = nil
	p.renderCache = nil
	// Replay older records through the unified chronological path so chat,
	// reasoning, goal verdicts and tool panes are restored once each.
	m.restoreClientHistoryRecords(p, msg.records)
	if len(p.Blocks) > 0 && len(old) > 0 {
		p.Blocks = append(p.Blocks, old...)
	} else if len(old) > 0 && len(p.Blocks) == 0 {
		p.Blocks = old
	}
	m.clientHistoryOffset = msg.offset
	m.clientHistoryTotal = msg.total
}

func (m *Model) restoreChatBlocks(rt *sessions.Runtime) {
	p := m.panes.Panes[ChatPaneID]
	if p == nil {
		return
	}
	p.Blocks = nil
	p.Content = ""
	if rt == nil {
		return
	}
	var records []sessions.Record
	if rt.Store != nil && rt.Session.ID != "" {
		if session, err := rt.Store.Load(rt.Session.ID); err == nil {
			records = session.Records
		}
	}
	if restoreChatRecords(p, records) {
		return
	}
	// Sessions without persisted display records fall back to the runtime
	// history so an in-memory session is still visible.
	for _, message := range rt.Agent.History {
		if strings.EqualFold(strings.TrimSpace(message.Role), "system") {
			continue
		}
		if message.Role == "user" || message.Role == "assistant" {
			p.Blocks = append(p.Blocks, ChatBlock{Kind: "message", Role: message.Role, Content: message.Content})
		}
	}
}

// restoreChatRecords replays persisted records in order and reports whether
// they contained any display history. Reasoning blocks are restored as whole,
// already-finished blocks at their recorded chronological position.
func restoreChatRecords(p *Pane, records []sessions.Record) bool {
	found := false
	// assistantOpen tracks whether the most recent block is an assistant message
	// that subsequent assistant deltas may extend. Tool activity, reasoning,
	// terminal records and user prompts close the run so later assistant text
	// starts its own block instead of merging across distinct messages/turns.
	assistantOpen := false
	for _, r := range records {
		switch r.Type {
		case "system_message", "system_instruction":
			continue
		case "user_message", "steering_message", "agent_message":
			found = true
			p.Blocks = append(p.Blocks, ChatBlock{Kind: "message", Role: "user", Content: r.Content})
			assistantOpen = false
		case "assistant_delta", "assistant":
			found = true
			if assistantOpen && len(p.Blocks) > 0 && p.Blocks[len(p.Blocks)-1].Kind == "message" && p.Blocks[len(p.Blocks)-1].Role == "assistant" {
				p.Blocks[len(p.Blocks)-1].Content += r.Content
			} else {
				p.Blocks = append(p.Blocks, ChatBlock{Kind: "message", Role: "assistant", Content: r.Content})
				assistantOpen = true
			}
		case "response_reset":
			// A transient retry discards provisional text streamed before the
			// reset. Remove that trailing block and close the run so recovered
			// deltas start a fresh assistant block.
			if len(p.Blocks) > 0 {
				last := p.Blocks[len(p.Blocks)-1]
				if (last.Kind == "message" && last.Role == "assistant") || (last.Kind == "reasoning" && !last.Finished) {
					p.Blocks = p.Blocks[:len(p.Blocks)-1]
					p.renderCache = nil
				}
			}
			assistantOpen = false
		case "tool_calls", "tool_started", "tool_result", "tool_completed", "tool_failed",
			"process_completed", "process_failed", "turn_completed", "turn_cancelled", "turn_failed":
			assistantOpen = false
		case "reasoning_delta", "reasoning_summary":
			// Compatibility with older sessions that persisted reasoning
			// deltas individually rather than as complete blocks.
			found = true
			assistantOpen = false
			if len(p.Blocks) > 0 && p.Blocks[len(p.Blocks)-1].Kind == "reasoning" && !p.Blocks[len(p.Blocks)-1].Finished {
				p.Blocks[len(p.Blocks)-1].Content += r.Content
			} else {
				p.Blocks = append(p.Blocks, ChatBlock{Kind: "reasoning", Content: r.Content})
			}
		case "reasoning_block":
			found = true
			assistantOpen = false
			if len(p.Blocks) > 0 {
				b := &p.Blocks[len(p.Blocks)-1]
				if b.Kind == "reasoning" && !b.Finished {
					if r.Content != "" {
						b.Content = r.Content
					}
					b.Duration = r.Duration
					b.Finished = true
					b.Expanded = false
					p.renderCache = nil
					continue
				}
			}
			p.Blocks = append(p.Blocks, ChatBlock{Kind: "reasoning", Content: r.Content, Duration: r.Duration, Finished: true})
		}
	}
	return found
}

func (m *Model) resetProvisionalResponse() {
	p := m.panes.Panes[ChatPaneID]
	if p == nil {
		return
	}
	if len(p.Blocks) > 0 && p.Blocks[len(p.Blocks)-1].Kind == "message" && p.Blocks[len(p.Blocks)-1].Role == "assistant" {
		p.Blocks = p.Blocks[:len(p.Blocks)-1]
		p.renderCache = nil
	}
	if len(p.Blocks) > 0 && p.Blocks[len(p.Blocks)-1].Kind == "reasoning" && !p.Blocks[len(p.Blocks)-1].Finished {
		p.Blocks = p.Blocks[:len(p.Blocks)-1]
		p.renderCache = nil
	}
}

func (m *Model) appendChat(text string) {
	p := m.panes.Panes[ChatPaneID]
	if len(p.Blocks) > 0 && p.Blocks[len(p.Blocks)-1].Kind == "reasoning" && !p.Blocks[len(p.Blocks)-1].Finished {
		m.finishReasoning()
	}
	if !m.chatAssistantClosed && len(p.Blocks) > 0 && p.Blocks[len(p.Blocks)-1].Kind == "message" && p.Blocks[len(p.Blocks)-1].Role == "assistant" {
		p.Blocks[len(p.Blocks)-1].Content += text
	} else {
		p.Blocks = append(p.Blocks, ChatBlock{Kind: "message", Role: "assistant", Content: text})
		m.chatAssistantClosed = false
	}
	if m.chatFollow {
		p.Scroll = -1
	}
}

func (m *Model) chatMetrics() (width, height, lines int) {
	pane := m.panes.Panes[ChatPaneID]
	if pane == nil {
		return 1, 1, 0
	}
	return m.paneMetrics(pane)
}

func (m *Model) paneMetrics(pane *Pane) (width, height, lines int) {
	rect, ok := m.panes.Tree.Find(pane.ID, m.panes.Width, m.panes.Height)
	if !ok {
		return 1, 1, 0
	}
	viewport := paneViewportFor(pane, rect.Width, rect.Height, m.panes.now(), m.panes.Timeout)
	width, height = viewport.contentWidth, viewport.bodyHeight
	if pane.Kind == "chat" {
		return width, height, chatLineCount(pane, width)
	}
	body := paneBodyAt(pane, width, int(^uint(0)>>1), 0, pane.ScrollX)
	if body == "" {
		return width, height, 0
	}
	return width, height, len(strings.Split(body, "\n"))
}

func (m *Model) chatLines() int {
	_, _, lines := m.chatMetrics()
	return lines
}

func (m *Model) chatMaxScroll() int {
	_, height, lines := m.chatMetrics()
	return max(0, lines-height)
}

// ensureTerminalEventPane resolves the pane for a tool terminal event. A
// terminal event may arrive before the matching start event (out-of-order
// delivery): in that case the pane is materialized so it can be finalized
// immediately. A pane that was deliberately removed is never recreated.
func (m *Model) ensureTerminalEventPane(call *agent.ToolCall, toolName string) layout.ID {
	if call == nil || call.ID == "" || m.panes == nil {
		return ""
	}
	if id := m.callPanes[call.ID]; id != "" {
		if m.panes.pane(id) != nil {
			return id
		}
		return ""
	}
	if id := layout.ID(call.ID); m.panes.pane(id) != nil {
		m.callPanes[call.ID] = id
		return id
	}
	if toolName == "" {
		toolName = call.Name
	}
	if !paneCreatesNormalPane(toolName, call.Arguments) {
		return ""
	}
	pane := paneForTool(layout.ID(call.ID), toolName, call.Arguments, time.Now())
	visibleID, queued := m.panes.Add(pane)
	if queued {
		m.callPanes[call.ID] = layout.ID(call.ID)
		return layout.ID(call.ID)
	}
	if visibleID != "" {
		m.callPanes[call.ID] = visibleID
		return visibleID
	}
	return ""
}

func (m *Model) handleEvent(event agent.Event) {
	switch event.Type {
	case agent.EventStarted:
		if strings.Contains(event.Text, "compaction") {
			m.status = "compacting context"
			m.overlay = "Compacting context…"
			return
		}
		m.agentState = "THINKING"
	case agent.EventProviderActivity:
		m.agentState = event.Activity
		if event.Activity == "GENERATING TOOL CALL" {
			m.status = fmt.Sprintf("%s %d bytes", event.ToolName, event.ByteCount)
		} else {
			m.status = ""
		}
	case agent.EventPermissionAsked:
		m.agentState = "WAITING"
	case agent.EventPermissionDone:
		if m.turnActive {
			m.agentState = "THINKING"
		}
	case agent.EventTextDelta:
		m.appendChat(event.Text)
	case agent.EventResponseReset:
		m.resetProvisionalResponse()
		m.chatAssistantClosed = false
	case agent.EventToolCalls:
		m.chatAssistantClosed = true
	case agent.EventReasoningDelta:
		m.appendReasoning(event.Text)
	case agent.EventReasoningSummary:
		m.appendReasoning(event.Text)
	case agent.EventReasoningDone, agent.EventReasoningBlockDone:
		m.finishReasoning()
	case agent.EventContextSnapshot:
		m.setSnapshot(event.Messages)
	case agent.EventUsage:
		// Usage is persisted by the tracker; /usage renders the aggregate.
	case agent.EventAgentMessage:
		m.addChatMessage("notice", "\n[agent message] "+event.Text+"\n")
	case agent.EventContextCompacted:
		m.setSnapshot(event.Messages)
		m.contextTokensValid = false
		m.addChatMessage("notice", "\n[context compacted]\n")
	case agent.EventRetry:
		m.agentState = "WAITING"
		m.status = event.Text
	case agent.EventRecovery:
		m.status = event.Text
	case agent.EventBudgetPaused:
		m.status = event.Text
	case agent.EventTodoUpdated:
		m.applyTodo(event.Data)
	case agent.EventClarification:
		m.agentState = "WAITING"
		// The broker request is the actionable event; this typed event keeps
		// non-TUI clients able to observe that a clarification was requested.
	case agent.EventToolStarted:
		m.finishReasoning()
		m.chatAssistantClosed = true
		m.agentState = "WORKING"
		if event.Call == nil || event.Call.ID == "" || !paneCreatesNormalPane(event.ToolName, event.Call.Arguments) {
			return
		}
		if m.callPanes[event.Call.ID] != "" {
			// Duplicate start, already completed out of order, or a stale
			// start for a removed pane: never reset or recreate the pane.
			return
		}
		id := layout.ID(event.Call.ID)
		pane := paneForTool(id, event.ToolName, event.Call.Arguments, time.Now())
		visibleID, queued := m.panes.Add(pane)
		if queued {
			m.status = "tool pane queued: " + event.ToolName
			m.callPanes[event.Call.ID] = id
		} else if visibleID != "" {
			m.callPanes[event.Call.ID] = visibleID
		}
	case agent.EventToolOutput:
		if event.Call != nil {
			m.panes.Append(m.callPanes[event.Call.ID], event.Output)
		}
	case agent.EventToolArtifact:
		if event.Call == nil {
			return
		}
		if m.callPanes[event.Call.ID] == "" && event.ToolName == "todo" {
			// The deterministic demo emits a todo artifact without the live
			// todo tool's typed state event, so give it its scripted pane.
			pane := paneForTool(layout.ID(event.Call.ID), event.ToolName, event.Call.Arguments, time.Now())
			if visibleID, _ := m.panes.Add(pane); visibleID != "" {
				m.callPanes[event.Call.ID] = visibleID
			}
		}
		id := m.callPanes[event.Call.ID]
		pane := m.panes.Panes[id]
		if pane == nil {
			for i := range m.panes.Queue {
				if m.panes.Queue[i].Pane.ID == id {
					pane = &m.panes.Queue[i].Pane
					break
				}
			}
		}
		if pane == nil || pane.Status != PaneRunning {
			return
		}
		var artifact struct {
			Path    string `json:"path"`
			Content string `json:"content"`
			Diff    string `json:"diff"`
		}
		if json.Unmarshal(event.Data, &artifact) == nil {
			if artifact.Path != "" {
				pane.Title = artifact.Path
			}
			if artifact.Content != "" {
				pane.Content = artifact.Content
			}
			if artifact.Diff != "" {
				pane.Content = artifact.Diff
			}
			if pane.Kind == "websearch" {
				pane.URLs = paneURLs(pane.Content)
			}
		}
	case agent.EventProcessExitOutput:
		if event.Call != nil {
			if pane := m.panes.pane(m.callPanes[event.Call.ID]); pane != nil && pane.Status == PaneRunning && event.Output != "" {
				pane.Content = event.Output
			}
		}
	case agent.EventProcessComplete, agent.EventProcessFailed:
		if event.Call != nil {
			id := m.ensureTerminalEventPane(event.Call, event.ToolName)
			if id == "" {
				return
			}
			var metadata struct {
				ExitCode int `json:"exit_code"`
			}
			_ = json.Unmarshal(event.Data, &metadata)
			detail := event.Output
			if event.Type == agent.EventProcessFailed {
				detail = failedToolContent(detail, fmt.Errorf("command failed with exit code %d", metadata.ExitCode))
			}
			m.panes.Complete(id, detail, event.Type == agent.EventProcessFailed, &metadata.ExitCode)
		}
	case agent.EventToolCompleted, agent.EventToolFailed:
		if event.Call != nil {
			id := m.ensureTerminalEventPane(event.Call, event.ToolName)
			if id == "" {
				return
			}
			detail := event.Output
			if event.Type == agent.EventToolFailed {
				detail = failedToolContent(detail, event.Err)
			}
			m.panes.Complete(id, detail, event.Type == agent.EventToolFailed, nil)
		}
	case agent.EventCompleted:
		m.chatAssistantClosed = true
		if strings.Contains(event.Text, "compaction") {
			m.turnActive = false
			m.status = "compaction complete"
			m.overlay = "Context compacted"
			return
		}
		m.finishReasoning()
		m.agentState = "COMPLETED"
		m.status = "turn complete"
		m.panes.FailRunning("tool interrupted: turn completed without tool result")
		m.clearClarification()
	case agent.EventCancelled:
		m.chatAssistantClosed = true
		if strings.Contains(event.Text, "compaction") {
			m.turnActive = false
			m.overlay = "Compaction cancelled; context was preserved"
			return
		}
		m.finishReasoning()
		m.agentState = "CANCELLED"
		m.status = "turn cancelled"
		m.panes.CancelRunning("tool interrupted: turn cancelled")
		m.clearClarification()
	case agent.EventFailed:
		m.chatAssistantClosed = true
		if strings.Contains(event.Text, "compaction") {
			m.turnActive = false
			m.overlay = "Compaction failed; context was preserved"
			if event.Err != nil {
				m.overlay += ": " + event.Err.Error()
			}
			return
		}
		m.finishReasoning()
		m.agentState = "FAILED"
		if event.Err != nil {
			m.status = event.Err.Error()
		}
		m.panes.FailRunning("tool interrupted: turn failed")
		m.clearClarification()
	case agent.EventSteerAdded:
		m.addChatMessage("notice", "\n[steered] "+event.Text+"\n")
	}
}

// failedToolContent makes a failed pane's error actionable without discarding
// streamed output that may already be visible. Tool failures carry the error
// in Event.Err, while some process failures only have output plus an exit code.
func failedToolContent(output string, err error) string {
	detail := strings.TrimRight(output, "\n")
	message := "tool failed"
	if err != nil && strings.TrimSpace(err.Error()) != "" {
		message = err.Error()
	}
	if detail == "" {
		return "error: " + message
	}
	return detail + "\n\nerror: " + message
}

func (m *Model) scrollPane(pane *Pane, direction int) tea.Cmd {
	return m.scrollPaneBy(pane, direction, 1)
}

func (m *Model) scrollPanePage(pane *Pane, direction int) tea.Cmd {
	_, bodyHeight, _ := m.paneMetrics(pane)
	return m.scrollPaneBy(pane, direction, max(1, bodyHeight-1))
}

func (m *Model) scrollPaneBy(pane *Pane, direction, step int) tea.Cmd {
	maxScroll := m.paneMaxScroll(pane)
	if pane.Scroll < 0 {
		pane.Scroll = maxScroll
	}
	pane.Scroll = min(maxScroll, max(0, pane.Scroll+direction*step))
	if pane.ID == ChatPaneID {
		m.chatFollow = pane.Scroll == maxScroll
	}
	if pane.Scroll == maxScroll {
		pane.Scroll = -1
	}
	if pane.ID == ChatPaneID && pane.Scroll == 0 && m.clientHistoryOffset > 0 {
		return m.loadOlderClientHistory()
	}
	return nil
}

func (m *Model) paneMaxScroll(pane *Pane) int {
	_, height, lines := m.paneMetrics(pane)
	return max(0, lines-height)
}

func (m *Model) focusNext() {
	panes := m.panes.Sorted()
	if len(panes) < 2 {
		return
	}
	for i, pane := range panes {
		if pane.ID == m.focus {
			m.focus = panes[(i+1)%len(panes)].ID
			m.activateFocusedClientInteraction()
			return
		}
	}
	m.focus = ChatPaneID
	m.activateFocusedClientInteraction()
}
func (m *Model) activateFocusedClientInteraction() {
	id := m.nestedIDs[m.focus]
	if id == "" {
		if m.pendingClientInteraction != nil && m.pendingClientInteraction.AgentID != "" {
			m.pendingClientInteraction = nil
			m.overlay = ""
			m.clearClarification()
		}
		return
	}
	list := m.clientPendingByAgent[id]
	if len(list) == 0 {
		return
	}
	item := list[0]
	m.pendingClientInteraction = nil
	m.presentClientInteraction(item)
}

func (m *Model) focusAt(x, y int) {
	for _, leaf := range m.panes.Tree.Leaves(m.panes.Width, m.panes.Height) {
		if x >= leaf.Rect.X && x < leaf.Rect.X+leaf.Rect.Width && y >= leaf.Rect.Y && y < leaf.Rect.Y+leaf.Rect.Height {
			m.focus = leaf.ID
			m.activateFocusedClientInteraction()
			return
		}
	}
}

type positionedLine struct {
	x    int
	text string
}

func (m *Model) View() string {
	if m.width < 1 || m.height < 1 {
		return "Starting FeatherAgent…"
	}
	rows := make([][]positionedLine, m.panes.Height)
	for _, leaf := range m.panes.Tree.Leaves(m.panes.Width, m.panes.Height) {
		pane := m.panes.Panes[leaf.ID]
		if pane == nil || leaf.Rect.Width < 4 || leaf.Rect.Height < 3 {
			continue
		}
		block := ""
		if pane.Kind == "subagent" {
			block = m.nestedView(m.nestedIDs[leaf.ID], leaf.Rect.Width, leaf.Rect.Height)
		}
		if block == "" {
			block = renderPaneAt(pane, leaf.Rect.Width, leaf.Rect.Height, leaf.ID == m.focus, m.panes.now(), m.panes.Timeout)
		}
		for row, line := range strings.Split(block, "\n") {
			if row >= leaf.Rect.Height {
				break
			}
			y := leaf.Rect.Y + row
			if y >= 0 && y < len(rows) {
				rows[y] = append(rows[y], positionedLine{x: leaf.Rect.X, text: fitCells(line, leaf.Rect.Width)})
			}
		}
	}
	var screen strings.Builder
	for _, row := range rows {
		sort.Slice(row, func(i, j int) bool { return row[i].x < row[j].x })
		x := 0
		for _, segment := range row {
			if segment.x > x {
				screen.WriteString(strings.Repeat(" ", segment.x-x))
			}
			screen.WriteString(segment.text)
			x = segment.x + ansi.StringWidth(segment.text)
		}
		screen.WriteByte('\n')
	}
	modelName, mode, permissionMode := "unknown", "unknown", "unknown"
	if m.executionAPI != nil {
		if m.clientModel != "" {
			modelName = m.clientModel
		}
		if m.clientExecutionMode != "" {
			mode = m.clientExecutionMode
		}
		if m.clientPermissionMode != "" {
			permissionMode = m.clientPermissionMode
		}
	} else if m.runtime != nil {
		if m.runtime.Agent.Model != "" {
			modelName = m.runtime.Agent.Model
		}
		if m.runtime.Agent.Provider != nil {
			switch {
			case strings.EqualFold(m.runtime.Agent.Model, "mock"):
				mode = "mock"
			case strings.EqualFold(m.runtime.Agent.Model, "demo"):
				mode = "demo"
			default:
				mode = "live"
			}
		} else {
			mode = "unknown"
		}
		if m.permissions != nil {
			permissionMode = m.permissions.Mode().String()
		}
	}
	cost := "cost unknown"
	if m.executionAPI != nil && m.clientUsageCost != "unknown" && m.clientUsageCost != "" {
		cost = "cost " + m.clientUsageCost
	}
	if tracker := m.runtimeUsage(); tracker != nil {
		totals := tracker.Snapshot(time.Now()).Session
		if totals.Calls > 0 && totals.CostKnown {
			cost = fmt.Sprintf("cost $%.4f", totals.CostUSD)
		}
	}
	goalText := ""
	if m.clientGoal != nil {
		goalText = goalStatusLine(m.clientGoal)
	}
	notification := m.status
	switch notification {
	case "ready", "working", "turn complete", "turn cancelled":
		notification = ""
	}
	if goalText != "" && notification == goalText {
		notification = ""
	}
	goalSegment := ""
	if goalText != "" {
		goalSegment = " · " + goalText
	}
	if notification != "" {
		notification = " · " + notification
	}
	details := statusStyle.Render(fmt.Sprintf("  %s · mode %s · permissions %s · ", modelName, mode, permissionMode)) +
		m.contextUsageStyle().Render(m.contextUsageLabel()) +
		statusStyle.Render(fmt.Sprintf(" · %s · panes %d/%d (%d tools) · queued %d%s%s ", cost, len(m.panes.Panes), m.panes.capacityLimit(), m.panes.toolCount(), m.queueCount(), goalSegment, notification))
	status := lipgloss.JoinHorizontal(lipgloss.Left, agentStatusIndicator(m.agentState, m.spinnerFrame), details)

	if value := m.input.Value(); strings.HasPrefix(value, "/") {
		if matches := commandMatches(value); len(matches) > 0 {
			status += "\n" + dimStyle.Render(strings.Join(matches, "  "))
		}
	}
	textView := m.input.View()
	// The textarea refreshes its viewport content inside View; remember the
	// line count it now works with so the offset mirror can clamp the same
	// way it does.
	m.inputStaleLines = m.inputContentLines()
	input := inputStyle.Width(max(1, m.width-4)).Render(m.highlightInputView(textView))
	if m.attached != nil && m.clarification == nil {
		input = dimStyle.Render(" Subagent managed by the main agent · observation only")
	}
	if m.overlay != "" {
		if m.usageLines != nil {
			return renderBoundedOverlay(m.width, m.height, m.overlay)
		}
		return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, overlayStyle.Width(max(1, m.width-8)).Render(m.overlay+"\n\nEnter/Esc close"))
	}
	final := lipgloss.JoinVertical(lipgloss.Left, strings.TrimRight(screen.String(), "\n"), status, input)
	m.recordInputBlock(final)
	return final
}

func (m *Model) updateClientUsageCost(records []client.Usage) {
	m.clientUsageCost = "unknown"
	total := 0.0
	known := false
	for _, r := range records {
		if r.CostKnown && r.CostUSD != nil {
			total += *r.CostUSD
			known = true
		}
	}
	if known {
		m.clientUsageCost = fmt.Sprintf("$%.4f", total)
	}
}

func (m *Model) queueCount() int {
	if m.executionAPI != nil {
		return len(m.clientQueue)
	}
	return len(m.queued)
}

func (m *Model) contextUsageLabel() string {
	used := m.contextTokenCount()
	window := m.contextWindow()
	if window <= 0 {
		return fmt.Sprintf("context %s tokens", contextTokenLabel(used))
	}
	percent := int(math.Round(float64(used) * 100 / float64(window)))
	return fmt.Sprintf("context %s/%s tokens (%d%%)", contextTokenLabel(used), contextTokenLabel(window), percent)
}

// contextTokenLabel shortens token counts for the status bar, keeping the
// familiar whole-thousand form shown by /usage.
func contextTokenLabel(value int) string {
	if value < 1000 {
		return fmt.Sprintf("%d", value)
	}
	return fmt.Sprintf("%.0fk", float64(value)/1000)
}

type contextUsageLevel int

const (
	contextUsageNormal contextUsageLevel = iota
	contextUsageWarning
	contextUsageCritical
)

// contextUsageLevel classifies the current context pressure for the status
// bar: default up to 75%, warning above 75%, critical above 90%.
func (m *Model) contextUsageLevel() contextUsageLevel {
	used, window := m.contextTokenCount(), m.contextWindow()
	if window <= 0 || used <= 0 {
		return contextUsageNormal
	}
	percent := float64(used) * 100 / float64(window)
	switch {
	case percent > 90:
		return contextUsageCritical
	case percent > 75:
		return contextUsageWarning
	default:
		return contextUsageNormal
	}
}

func (m *Model) contextUsageStyle() lipgloss.Style {
	switch m.contextUsageLevel() {
	case contextUsageCritical:
		return contextUsageCriticalStyle
	case contextUsageWarning:
		return contextUsageWarningStyle
	default:
		return statusStyle
	}
}
