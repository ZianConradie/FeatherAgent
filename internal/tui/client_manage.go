package tui

import (
	"context"
	"github.com/featheragent/featheragent/internal/client"
)

// rebindClientSession detaches this view without closing the gateway-owned runtime.
func (m *Model) rebindClientSession(id string) error {
	if m.executionAPI == nil {
		return nil
	}
	if m.attachment != nil {
		m.attachment.Close()
		m.attachment = nil
	}
	m.clearPreviousSessionState()
	m.executionSession = id
	m.pendingClientInteraction = nil
	m.clientPendingByAgent = map[string][]client.Interaction{}
	m.panes = NewPaneManager(m.width, max(1, m.height-7))
	m.focus = ChatPaneID
	return m.attachClientSession()
}
func (m *Model) startNewClientSession() {
	if blocked := m.sessionSwitchBlocked(); blocked != "" {
		m.status = blocked
		return
	}
	dir := m.clientWorkingDir
	if dir == "" {
		m.status = "working directory is unavailable"
		return
	}
	s, e := m.executionAPI.Create(context.Background(), dir)
	if e != nil {
		m.status = "new session: " + e.Error()
		return
	}
	if e = m.rebindClientSession(s.ID); e != nil {
		m.status = "new session: " + e.Error()
		return
	}
	m.clientWorkingDir = s.WorkingDir
	m.status = "ready"
}
func (m *Model) resumeClientSession(id string) {
	if blocked := m.sessionSwitchBlocked(); blocked != "" {
		m.status = blocked
		return
	}
	s, e := m.executionAPI.Resume(context.Background(), id)
	if e != nil {
		m.status = "resume failed: " + e.Error()
		return
	}
	if e = m.rebindClientSession(s.ID); e != nil {
		m.status = "resume failed: " + e.Error()
		return
	}
	m.clientWorkingDir = s.WorkingDir
	m.status = "ready"
}
