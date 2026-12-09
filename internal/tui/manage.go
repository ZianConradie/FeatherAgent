package tui

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/permissions"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/subagents"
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
	if m.turnActive {
		return "session switch blocked: the current turn is still active · wait for it to finish or /cancel"
	}
	manager := m.subagents
	if manager == nil && m.runtime != nil {
		manager, _ = m.runtime.Subagents.(*subagents.Manager)
	}
	if manager != nil && manager.Active() > 0 {
		return fmt.Sprintf("session switch blocked: %d subagent(s) still active · wait for them to finish or /cancel", manager.Active())
	}
	return ""
}

// startNewSession creates a fresh session record and rebinds the model to
// the new runtime.
func (m *Model) startNewSession() {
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

// openSessionsOverlay lists stored sessions and allows resuming one.
func (m *Model) openSessionsOverlay() {
	store := m.sessionStore()
	if store == nil {
		m.overlay = "No session store is available"
		return
	}
	metas, err := store.List()
	if err != nil {
		m.overlay = "Sessions: " + err.Error()
		return
	}
	loc := timeZone()
	var options []string
	var lines []string
	var selectedID string
	for _, meta := range metas {
		if session, loadErr := store.Load(meta.ID); loadErr == nil {
			if firstUserMessage(session.Messages) != "" {
				if session.Metadata.ID == (m.runtime.Session.ID) {
					selectedID = session.Metadata.ID
				}
				options = append(options, meta.ID)
				title := firstUserMessage(session.Messages)
				if title == "" {
					title = "empty"
				}
				lines = append(lines, fmt.Sprintf("%s  %s  %s  %s", meta.ID, meta.WorkingDir, title, meta.CreatedAt.In(loc).Format("2006-01-02 15:04:05")))
			}
		}
	}
	if len(options) == 0 {
		m.overlay = "No sessions found"
		return
	}
	index := 0
	for i, id := range options {
		if id == selectedID {
			index = i
			break
		}
	}
	text := "Sessions (↑/↓ select, Enter resume, Esc close)\n\n" + strings.Join(lines, "\n")
	m.overlay = text
	m.openOverlayOptions(text, options, index, func(i int) { m.resumeSession(options[i]) })
	m.overlayTitle = "Sessions ("
	m.overlay = sessionsOverlayLines(m.overlay, options, m.overlayIndex)
}

// openModelOverlay lists configured model roles with their profile model
// and reasoning effort; selecting one applies it to the runtime agent.
func (m *Model) openModelOverlay() {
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

// openProvidersOverlay lists configured providers and whether their
// credential environment variable is present. Secret values are never
// displayed.
func (m *Model) openProvidersOverlay() {
	cfg, err := config.Load(m.workingDir())
	if err != nil {
		m.overlay = "Providers: " + err.Error()
		return
	}
	if len(cfg.Providers) == 0 {
		m.overlay = "No providers configured"
		return
	}
	names := make([]string, 0, len(cfg.Providers))
	for name := range cfg.Providers {
		names = append(names, name)
	}
	sort.Strings(names)
	var lines []string
	for _, name := range names {
		provider := cfg.Providers[name]
		credential := "none"
		if provider.APIKeyEnv != "" {
			if _, ok := os.LookupEnv(provider.APIKeyEnv); ok {
				credential = "loaded"
			} else {
				credential = "missing env " + provider.APIKeyEnv
			}
		}
		lines = append(lines, fmt.Sprintf("%s  %s  api_key_env=%s  credential=%s", name, provider.BaseURL, provider.APIKeyEnv, credential))
	}
	text := "Providers (credentials live in credentials.sh)\n\n" + strings.Join(lines, "\n")
	m.overlay = text
}

// openSettingsOverlay lists the effective application settings.
func (m *Model) openSettingsOverlay() {
	cfg, err := config.Load(m.workingDir())
	if err != nil {
		m.overlay = "Settings: " + err.Error()
		return
	}
	mode := cfg.PermissionMode()
	if mode == "" {
		mode = "manual"
	}
	var lines []string
	lines = append(lines, "Settings")
	lines = append(lines, fmt.Sprintf("permissions.mode: %s (change with /permissions)", mode))
	lines = append(lines, fmt.Sprintf("web.provider: %s", cfg.Web.Provider))
	if cfg.Web.Python != "" {
		lines = append(lines, fmt.Sprintf("web.python: %s", cfg.Web.Python))
	}
	if cfg.Web.TimeoutSeconds > 0 {
		lines = append(lines, fmt.Sprintf("web.timeout_seconds: %d", cfg.Web.TimeoutSeconds))
	}
	if cfg.Web.CacheSeconds > 0 {
		lines = append(lines, fmt.Sprintf("web.cache_seconds: %d", cfg.Web.CacheSeconds))
	}
	lines = append(lines, fmt.Sprintf("rtk.enabled: %t", cfg.RTKEnabled()))
	if cfg.RTK.Path != "" {
		lines = append(lines, fmt.Sprintf("rtk.path: %s", cfg.RTK.Path))
	}
	lines = append(lines, fmt.Sprintf("budget.max_tokens: %d", cfg.Budget.MaxTokens))
	lines = append(lines, fmt.Sprintf("budget.max_cost_usd: %v", cfg.Budget.MaxCostUSD))
	lines = append(lines, fmt.Sprintf("context.window_tokens: %d", cfg.Context.WindowTokens))
	lines = append(lines, fmt.Sprintf("subagent_concurrency: %d", cfg.SubagentConcurrency))
	text := strings.Join(lines, "\n")
	m.overlay = text
}

// rebindRuntime rebuilds model state from a runtime (used by /new and
// session resume).
func (m *Model) rebindRuntime(rt *sessions.Runtime) {
	if rt == nil {
		return
	}
	m.runtime = rt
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
		manager.SetSessionID(rt.Session.ID)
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
