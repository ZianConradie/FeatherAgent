package tui

import (
	tea "github.com/charmbracelet/bubbletea"
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/interaction"
	"github.com/featheragent/featheragent/internal/permissions"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/subagents"
	"github.com/featheragent/featheragent/internal/tui/layout"
	"github.com/featheragent/featheragent/internal/usage"
)

type subagentEventMsg struct{ event subagents.Event }
type parentMessagesReadyMsg struct{ session string }
type nestedEventMsg struct {
	id    string
	event agent.Event
}
type nestedEventClosedMsg struct{ id string }
type nestedApprovalMsg struct {
	id       string
	approval *permissions.Approval
}
type nestedApprovalClosedMsg struct{ id string }
type nestedClarificationMsg struct {
	id      string
	request *interaction.Request
}

func (m *Model) waitParentMessages() tea.Cmd {
	if m.subagents == nil {
		return nil
	}
	ready := m.subagents.MessagesReady()
	session := m.sessionID()
	return func() tea.Msg {
		select {
		case <-ready:
			return parentMessagesReadyMsg{session: session}
		case <-m.subagents.Done():
			return nil
		}
	}
}

func (m *Model) waitSubagentEvent() tea.Cmd {
	if m.subagents == nil {
		return nil
	}
	events := m.subagents.Events()
	done := m.subagents.Done()
	return func() tea.Msg {
		select {
		case event, ok := <-events:
			if !ok {
				return nil
			}
			return subagentEventMsg{event: event}
		case <-done:
			return nil
		}
	}
}

func (m *Model) handleSubagentEvent(event subagents.Event) tea.Cmd {
	switch event.Type {
	case subagents.EventSpawned:
		return m.attachSubagent(event.AgentID, event.Profile, event.Task)
	case subagents.EventMessage:
		if child := m.nested[event.AgentID]; child != nil {
			child.status = "message from parent"
		}
	case subagents.EventCompleted, subagents.EventFailed, subagents.EventCancelled:
		paneID := m.nestedPane[event.AgentID]
		failed := event.Type == subagents.EventFailed
		m.panes.Complete(paneID, "", failed, nil)
		if child := m.nested[event.AgentID]; child != nil {
			switch event.Type {
			case subagents.EventCompleted:
				child.status = "subagent complete"
			case subagents.EventCancelled:
				child.status = "subagent cancelled"
			default:
				child.status = "subagent failed"
			}
		}
	}
	return nil
}

func (m *Model) attachSubagent(id, profileName, task string) tea.Cmd {
	if m.executionAPI != nil {
		return m.attachClientSubagent(id)
	}
	if id == "" {
		return nil
	}
	if _, exists := m.nested[id]; exists {
		return nil
	}
	worker, ok := m.subagents.Worker(id)
	if !ok {
		return nil
	}
	tracker, _ := worker.Runtime.Usage.(*usage.Tracker)
	child := New(&sessions.Runtime{
		Agent: worker.Runtime, Usage: tracker, Clarifications: worker.Clarifications,
	})
	child.clientID = id
	child.attached = worker
	child.attachManager = m.subagents
	child.status = "running"
	child.appendChat("Subagent " + id + " · " + profileName + "\n\nTask:\n" + task + "\n")
	history, stream := worker.Subscribe()
	for _, event := range history {
		child.handleEvent(event)
	}
	m.nested[id] = child
	m.nestedEvents[id] = stream
	paneID := layout.ID("subagent-" + id)
	m.nestedPane[id] = paneID
	m.nestedIDs[paneID] = id
	title := profileName + " · " + id
	m.panes.Add(Pane{
		ID: paneID, Tool: "subagent", Kind: "subagent", Title: title,
		Content: task, Status: PaneRunning,
	})
	return tea.Batch(m.waitNestedEvent(id), m.waitNestedApproval(id), m.waitNestedClarification(id))
}

// syncSubagents attaches workers whose spawn event was missed and finalizes
// panes whose completion event was dropped by a full event channel.
func (m *Model) syncSubagents() []tea.Cmd {
	if m.executionAPI != nil {
		return nil
	}
	if m.subagents == nil || m.attached != nil {
		return nil
	}
	var cmds []tea.Cmd
	for _, worker := range m.subagents.Workers() {
		if _, ok := m.nested[worker.ID]; !ok {
			cmds = append(cmds, m.attachSubagent(worker.ID, worker.Profile, worker.Task))
			continue
		}
		pane := m.panes.Panes[m.nestedPane[worker.ID]]
		if pane == nil || pane.Status != PaneRunning || !worker.Done() {
			continue
		}
		switch worker.Status() {
		case subagents.StatusCompleted:
			m.handleSubagentEvent(subagents.Event{Type: subagents.EventCompleted, AgentID: worker.ID})
		case subagents.StatusFailed:
			m.handleSubagentEvent(subagents.Event{Type: subagents.EventFailed, AgentID: worker.ID})
		case subagents.StatusCancelled:
			m.handleSubagentEvent(subagents.Event{Type: subagents.EventCancelled, AgentID: worker.ID})
		}
	}
	return cmds
}

func (m *Model) waitNestedEvent(id string) tea.Cmd {
	stream := m.nestedEvents[id]
	if stream == nil {
		return nil
	}
	return func() tea.Msg {
		event, ok := <-stream
		if !ok {
			return nestedEventClosedMsg{id: id}
		}
		return nestedEventMsg{id: id, event: event}
	}
}

func (m *Model) waitNestedApproval(id string) tea.Cmd {
	child := m.nested[id]
	if child == nil || child.permissions == nil {
		return nil
	}
	requests := child.permissions.Broker().Requests()
	done := child.attached.DoneChan()
	return func() tea.Msg {
		select {
		case approval, ok := <-requests:
			if !ok {
				return nestedApprovalClosedMsg{id: id}
			}
			return nestedApprovalMsg{id: id, approval: approval}
		case <-done:
			return nestedApprovalClosedMsg{id: id}
		}
	}
}

func (m *Model) waitNestedClarification(id string) tea.Cmd {
	child := m.nested[id]
	if child == nil || child.clarifications == nil {
		return nil
	}
	requests := child.clarifications.Requests()
	done := child.attached.DoneChan()
	return func() tea.Msg {
		for {
			select {
			case request, ok := <-requests:
				if !ok {
					return nil
				}
				if request.Cancelled() {
					continue
				}
				return nestedClarificationMsg{id: id, request: request}
			case <-done:
				return nil
			}
		}
	}
}

func (m *Model) handleNestedEvent(msg nestedEventMsg) tea.Cmd {
	if child := m.nested[msg.id]; child != nil {
		child.handleEvent(msg.event)
	}
	return m.waitNestedEvent(msg.id)
}

func (m *Model) focusedNested() (*Model, string, layout.Rect, bool) {
	id := m.nestedIDs[m.focus]
	if id == "" {
		return nil, "", layout.Rect{}, false
	}
	child := m.nested[id]
	if child == nil {
		return nil, "", layout.Rect{}, false
	}
	for _, leaf := range m.panes.Tree.Leaves(m.panes.Width, m.panes.Height) {
		if leaf.ID == m.focus {
			return child, id, leaf.Rect, true
		}
	}
	return nil, "", layout.Rect{}, false
}

func (m *Model) nestedAt(x, y int) (*Model, string, layout.Rect, bool) {
	for _, leaf := range m.panes.Tree.Leaves(m.panes.Width, m.panes.Height) {
		if x < leaf.Rect.X || x >= leaf.Rect.X+leaf.Rect.Width || y < leaf.Rect.Y || y >= leaf.Rect.Y+leaf.Rect.Height {
			continue
		}
		id := m.nestedIDs[leaf.ID]
		if id == "" {
			return nil, "", layout.Rect{}, false
		}
		return m.nested[id], id, leaf.Rect, m.nested[id] != nil
	}
	return nil, "", layout.Rect{}, false
}

func (m *Model) resizeNested() {
	for id, child := range m.nested {
		paneID := m.nestedPane[id]
		for _, leaf := range m.panes.Tree.Leaves(m.panes.Width, m.panes.Height) {
			if leaf.ID != paneID {
				continue
			}
			if child.width == leaf.Rect.Width && child.height == leaf.Rect.Height {
				continue
			}
			child.width, child.height = leaf.Rect.Width, leaf.Rect.Height
			child.panes.Resize(leaf.Rect.Width, max(1, leaf.Rect.Height-7))
			child.input.SetWidth(max(1, leaf.Rect.Width-4))
		}
	}
}

func (m *Model) nestedView(id string, width, height int) string {
	child := m.nested[id]
	if child == nil {
		return ""
	}
	if child.width != width || child.height != height {
		child.width, child.height = width, height
		child.panes.Resize(width, max(1, height-7))
		child.input.SetWidth(max(1, width-4))
	}
	return child.View()
}

// cleanupNested releases subscriptions for subagent panes that ordinary pane
// lifecycle (timeout or capacity) has removed.
func (m *Model) cleanupNested() {
	for id, paneID := range m.nestedPane {
		if m.panes.Panes[paneID] != nil {
			continue
		}
		queued := false
		for i := range m.panes.Queue {
			if m.panes.Queue[i].Pane.ID == paneID {
				queued = true
				break
			}
		}
		if queued {
			continue
		}
		if child := m.nested[id]; child != nil {
			child.attached = nil
		}
		if stream := m.nestedEvents[id]; stream != nil {
			if worker, ok := m.subagents.Worker(id); ok {
				worker.Unsubscribe(stream)
			}
		}
		delete(m.nested, id)
		delete(m.nestedPane, id)
		delete(m.nestedEvents, id)
		delete(m.nestedIDs, paneID)
		if m.focus == paneID {
			m.focus = ChatPaneID
		}
	}
}

// runAttached starts no local turn: the nested client's input is delivered to
// its worker through the parent manager.
func (m *Model) runAttached(text string) tea.Cmd {
	if m.attached == nil {
		m.status = "subagent runtime is unavailable"
		return nil
	}
	if m.attached.Done() {
		m.status = "subagent has finished"
		return nil
	}
	if m.attachManager == nil {
		m.status = "subagent manager is unavailable"
		return nil
	}
	if err := m.attachManager.Send("parent", m.clientID, text); err != nil {
		m.status = err.Error()
		return nil
	}
	m.addChatMessage("user", text)
	m.addChatMessage("notice", "[message queued for the next model round]")
	m.status = "message queued"
	return nil
}

func (m *Model) cancelAttached() {
	if m.attachManager != nil && m.clientID != "" {
		if err := m.attachManager.Cancel(m.clientID); err != nil {
			m.status = err.Error()
			return
		}
	}
	m.status = "cancelling subagent"
}

func (m *Model) steerAttached(guidance string) {
	if m.attached == nil || !m.attached.Steer(guidance) {
		m.status = "steering queue full or subagent finished"
		return
	}
	m.addChatMessage("notice", "\n[steered] "+guidance+"\n")
	m.status = "steering queued for next model round"
}
