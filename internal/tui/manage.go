package tui

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/permissions"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/subagents"
	"github.com/featheragent/featheragent/internal/tui/layout"
)

func firstUserMessage(messages []agent.Message) string {
	for _, message := range messages {
		if message.Role == "user" && message.Content != "" {
			return message.Content
		}
	}
	return ""
}

func timeZone() *time.Location {
	if loc, err := time.LoadLocation("local"); err == nil {
		return loc
	}
	return time.UTC
}

// sessionStore returns the store backing the current runtime, or the
// default store when the runtime has none.
func (m *Model) sessionStore() *sessions.Store {
	if m.runtime != nil && m.runtime.Store != nil {
		return m.runtime.Store
	}
	store, err := sessions.DefaultStore()
	if err != nil || store == nil {
		return nil
	}
	return store
}

// workingDir returns the current session working directory.
func (m *Model) workingDir() string {
	if m.clientWorkingDir != "" {
		return m.clientWorkingDir
	}
	if m.runtime != nil && m.runtime.Session.WorkingDir != "" {
		return m.runtime.Session.WorkingDir
	}
	if wd, err := os.Getwd(); err == nil {
		return wd
	}
	return ""
}

// sessionSwitchBlocked reports why switching sessions would be unsafe right
// now. Browsing /sessions stays available; only /new and resumption are
// gated, because both rebind todo ownership and subagent persistence.
func (m *Model) sessionSwitchBlocked() string {
	if m.executionAPI != nil {
		// Execution belongs to the gateway, not this view; switching detaches only.
		return ""
	}
	if m.turnActive {
		return "session switch blocked: the current turn is still active · wait for it to finish or /cancel"
	}
	manager := m.subagents
	if manager == nil && m.runtime != nil {
		manager, _ = m.runtime.Subagents.(*subagents.Manager)
	}
	if m.executionAPI != nil {
		for _, worker := range m.nested {
			if worker != nil && worker.attached != nil && !worker.attached.Done() {
				return "session switch blocked: subagent still active"
			}
		}
	}
	if manager != nil && manager.Active() > 0 {
		return fmt.Sprintf("session switch blocked: %d subagent(s) still active · wait for them to finish or /cancel", manager.Active())
	}
	return ""
}

// startNewSession creates a fresh session record and rebinds the model to
// the new runtime.
func (m *Model) startNewSession() {
	if m.executionAPI != nil {
		m.startNewClientSession()
		return
	}
	if blocked := m.sessionSwitchBlocked(); blocked != "" {
		m.status = blocked
		return
	}
	if m.runtime == nil {
		m.status = "no runtime to start a new session from"
		return
	}
	store := m.sessionStore()
	if store == nil {
		m.status = "session store is unavailable"
		return
	}
	dir := m.workingDir()
	if dir == "" {
		m.status = "working directory is unavailable"
		return
	}
	meta, err := store.Create(dir)
	if err != nil {
		m.status = "new session: " + err.Error()
		return
	}
	rt, err := sessions.Resume(store, meta.ID, m.runtime.Agent)
	if err != nil {
		m.status = "new session: " + err.Error()
		return
	}
	rt.Usage = m.runtime.Usage
	rt.SideProvider = m.runtime.SideProvider
	rt.Skills = m.runtime.Skills
	rt.Clarifications = m.runtime.Clarifications
	rt.Subagents = m.runtime.Subagents
	m.rebindRuntime(rt)
	m.status = "ready"
}

// resumeSession loads a stored session and rebinds the model to it.
func (m *Model) resumeSession(id string) {
	if m.executionAPI != nil {
		m.resumeClientSession(id)
		return
	}
	if blocked := m.sessionSwitchBlocked(); blocked != "" {
		m.status = blocked
		return
	}
	store := m.sessionStore()
	if store == nil {
		m.status = "session store is unavailable"
		return
	}
	var template agent.Runtime
	if m.runtime != nil {
		template = m.runtime.Agent
	}
	session, err := store.Load(id)
	if err != nil {
		m.status = "resume failed: " + err.Error()
		return
	}
	if session.Metadata.WorkingDir != "" {
		if err := os.Chdir(session.Metadata.WorkingDir); err != nil {
			m.status = "resume failed: restore working directory: " + err.Error()
			return
		}
	}
	rt, err := sessions.Resume(store, id, template)
	if err != nil {
		m.status = "resume failed: " + err.Error()
		return
	}
	rt.Usage = m.runtime.Usage
	rt.SideProvider = m.runtime.SideProvider
	rt.Skills = m.runtime.Skills
	rt.Clarifications = m.runtime.Clarifications
	rt.Subagents = m.runtime.Subagents
	m.rebindRuntime(rt)
	m.status = "ready"
}

// openModelOverlay lists configured model roles with their profile model
// and reasoning effort; selecting one applies it to the runtime agent.
func (m *Model) openModelOverlay() {
	if m.executionAPI != nil && m.executionSession != "" {
		m.openClientModelOverlay()
		return
	}
	cfg, err := config.Load(m.workingDir())
	if err != nil {
		m.overlay = "Model selection: " + err.Error()
		return
	}
	var roles []string
	for role := range cfg.Models {
		roles = append(roles, role)
	}
	sort.Strings(roles)
	var options []string
	var lines []string
	for _, role := range roles {
		profileName := cfg.Models[role]
		profile, ok := cfg.Subagents[profileName]
		if !ok {
			continue
		}
		options = append(options, role)
		lines = append(lines, fmt.Sprintf("%s -> %s (model %s, effort %s)", role, profileName, profile.Model, profile.Effort))
	}
	if len(options) == 0 {
		m.overlay = "No model profiles configured"
		return
	}
	index := 0
	if m.runtime != nil && m.runtime.Agent.Model != "" {
		for i, role := range options {
			if profile, ok := cfg.Subagents[cfg.Models[role]]; ok && profile.Model == m.runtime.Agent.Model {
				index = i
			}
		}
	}
	text := "Model and reasoning effort (↑/↓ select, Enter apply, Esc close)\n\n" + strings.Join(lines, "\n")
	m.openOverlayOptions(text, options, index, func(i int) {
		role := options[i]
		profile, ok := cfg.Subagents[cfg.Models[role]]
		if !ok || m.runtime == nil {
			m.status = "model selection failed"
			return
		}
		m.runtime.Agent.Model = profile.Model
		m.runtime.Agent.Effort = profile.Effort
		m.status = "model: " + profile.Model + " · effort " + profile.Effort
	})
}

// clearPreviousSessionState releases every client-scoped view resource that
// belongs to the session being left: subagent subscriptions, nested clients,
// pane-to-call bookkeeping and focus. Finished workers are removed from the
// manager too, so a late lifecycle event or the periodic sync cannot recreate
// their panes in the new session.
func (m *Model) clearPreviousSessionState() {
	m.clientContext = gateway.ContextUsage{}
	m.contextTokensValid = false
	m.clientUsage = nil
	m.clientUsageCost = "unknown"
	m.clientGoal = nil
	m.goalChatKeys = nil
	m.clientQueue = nil
	m.clientQueuePaused = false
	m.pendingClientInteraction = nil
	m.clientSideQuestionsMu.Lock()
	m.clientSideQuestions = nil
	m.clientSideQuestionsMu.Unlock()
	for id, stream := range m.nestedEvents {
		if stream == nil || m.subagents == nil {
			continue
		}
		if worker, ok := m.subagents.Worker(id); ok {
			worker.Unsubscribe(stream)
		}
	}
	for _, child := range m.nested {
		if child != nil {
			child.attached = nil
		}
	}
	m.nested = map[string]*Model{}
	m.nestedPane = map[string]layout.ID{}
	m.nestedEvents = map[string]<-chan agent.Event{}
	m.nestedIDs = map[layout.ID]string{}
	m.callPanes = make(map[string]layout.ID)
	m.focus = ChatPaneID
	m.queued = nil
	m.lastEsc = time.Time{}
	if m.subagents != nil {
		m.subagents.ClearFinished()
	}
}

// rebindRuntime rebuilds model state from a runtime (used by /new and
// session resume).
func (m *Model) rebindRuntime(rt *sessions.Runtime) {
	if rt == nil {
		return
	}
	m.clearPreviousSessionState()
	m.runtime = rt
	if manager, ok := rt.Subagents.(*subagents.Manager); ok {
		if manager.SessionID() != rt.Session.ID {
			manager.DiscardMessages()
		}
		m.subagents = manager
		manager.SetSessionID(rt.Session.ID)
	}
	m.panes = NewPaneManager(m.width, max(1, m.height-7))
	m.setSnapshot(rt.Agent.History)
	m.restoreChatBlocks(rt)
	if pane := m.panes.Panes[ChatPaneID]; len(pane.Blocks) > 0 {
		pane.Scroll = -1
	}
	if manager, ok := rt.Agent.Authorizer.(*permissions.Manager); ok {
		m.permissions = manager
	}
	m.clarifications = rt.Clarifications
	m.skills = rt.Skills
	if manager, ok := rt.Subagents.(*subagents.Manager); ok {
		m.subagents = manager
		if rt.Store != nil {
			manager.SetPersist(func(event subagents.PersistedEvent) error {
				return rt.Store.Append(rt.Session.ID, sessions.Record{
					Type: event.Type, Content: event.Content, Output: event.Output, AgentID: event.AgentID,
				})
			})
		}
	}
	m.turnActive = false
	m.turnCancel = nil
	m.turnEvents = nil
	m.turnResult = nil
	m.agentState = "READY"
	m.status = "ready"
	if err := m.bindTodoSession(rt); err != nil {
		m.status = "todo restore failed: " + err.Error()
	} else {
		m.restoreTodo()
	}
}
