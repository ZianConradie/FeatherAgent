package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/interaction"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/tools"
	"github.com/featheragent/featheragent/internal/tui/layout"
)

const (
	todoPaneID              layout.ID = "todo"
	clarifyPaneID           layout.ID = "clarification"
	defaultInputPlaceholder           = "Ask FeatherAgent…"
	// todoInactivityTimeout hides an idle todo pane without discarding the
	// checklist. Using the todo tool again reopens it.
	todoInactivityTimeout = 30 * time.Minute
)

type clarificationRequestMsg struct{ request *interaction.Request }

func (m *Model) waitClarification() tea.Cmd {
	if m.clarifications == nil {
		return nil
	}
	requests := m.clarifications.Requests()
	return func() tea.Msg {
		for {
			request, ok := <-requests
			if !ok {
				return nil
			}
			if request.Cancelled() {
				// The turn ended before this request reached the UI.
				continue
			}
			return clarificationRequestMsg{request: request}
		}
	}
}

func (m *Model) restoreTodo() {
	if m.runtime == nil || m.runtime.Agent.Registry == nil {
		return
	}
	tool, ok := m.runtime.Agent.Registry.Get("todo")
	if !ok {
		return
	}
	snapshot, ok := tool.(interface{ Snapshot() tools.TodoState })
	if !ok {
		return
	}
	m.renderTodo(snapshot.Snapshot())
}

// bindTodoSession points the todo tool at the runtime's session owner before
// any restoration. The durable todo_updated record is the fallback for older
// sessions that predate owner-scoped sidecar files.
func (m *Model) bindTodoSession(rt *sessions.Runtime) error {
	if rt == nil || rt.Agent.Registry == nil {
		return nil
	}
	tool, ok := rt.Agent.Registry.Get("todo")
	if !ok {
		return nil
	}
	binder, ok := tool.(interface {
		BindSession(workDir, owner string, persisted []byte) error
	})
	if !ok {
		return nil
	}
	var persisted []byte
	if rt.Store != nil {
		if session, err := rt.Store.Load(rt.Session.ID); err == nil {
			persisted = sessions.LatestTodo(session.Records)
		}
	}
	return binder.BindSession(m.workingDir(), rt.Session.ID, persisted)
}

func (m *Model) applyTodo(data json.RawMessage) {
	var state tools.TodoState
	if err := json.Unmarshal(data, &state); err != nil {
		return
	}
	m.renderTodo(state)
}

// todoOwnerBusy reports whether this client's owning agent is still working.
// A nested client is busy while its attached worker runs; the parent is busy
// while its own turn is active. Subagent panes and other clients' todos do not
// keep a client's pane alive.
func (m *Model) todoOwnerBusy() bool {
	if m.attached != nil {
		return !m.attached.Done()
	}
	if m.turnActive {
		return true
	}
	switch m.agentState {
	case "THINKING", "WORKING", "WAITING":
		return true
	default:
		return false
	}
}

// expireTodoPane hides an idle todo pane. The checklist itself lives in the
// todo tool's owner-scoped state, so hiding preserves every item and its
// progress. A later todo event calls renderTodo and reopens the pane.
func (m *Model) expireTodoPane(now time.Time) bool {
	if m.panes.Panes[todoPaneID] == nil || m.todoOwnerBusy() {
		return false
	}
	if m.todoLastUpdate.IsZero() {
		m.todoLastUpdate = now
		return false
	}
	if now.Sub(m.todoLastUpdate) < todoInactivityTimeout {
		return false
	}
	m.panes.Remove(todoPaneID)
	if m.focus == todoPaneID {
		m.focus = ChatPaneID
	}
	return true
}

func (m *Model) renderTodo(state tools.TodoState) {
	active := 0
	completed := 0
	for _, item := range state.Items {
		switch item.Status {
		case tools.TodoCompleted:
			completed++
		case tools.TodoCancelled:
		default:
			active++
		}
	}
	if len(state.Items) == 0 || active == 0 {
		if m.focus == todoPaneID {
			m.focus = ChatPaneID
		}
		m.panes.Remove(todoPaneID)
		m.todoLastUpdate = time.Time{}
		return
	}
	m.todoLastUpdate = m.panes.now()
	width := 20
	filled := 0
	if len(state.Items) > 0 {
		filled = width * completed / len(state.Items)
	}
	bar := strings.Repeat("#", filled) + strings.Repeat("-", width-filled)
	var body strings.Builder
	fmt.Fprintf(&body, "Progress: %d/%d completed  [%s]\n\n", completed, len(state.Items), bar)
	for _, item := range state.Items {
		glyph := "○"
		switch item.Status {
		case tools.TodoCompleted:
			glyph = "✓"
		case tools.TodoInProgress:
			glyph = "▶"
		case tools.TodoCancelled:
			glyph = "✕"
		}
		fmt.Fprintf(&body, "%s [%s] %s\n", glyph, item.Status, item.Content)
	}
	m.panes.AddPersistent(Pane{
		ID: todoPaneID, Tool: "todo", Title: "Tasks", Kind: "todo",
		Content: strings.TrimRight(body.String(), "\n"), Status: PaneCompleted,
	})
}

func (m *Model) startClarification(request *interaction.Request) {
	if request == nil || request.Cancelled() {
		return
	}
	m.clarification = request
	m.clarIndex = 0
	m.clarAnswers = nil
	m.input.SetValue("")
	m.input.Placeholder = "Type an answer or choice number…"
	m.focus = clarifyPaneID
	m.refreshClarificationPane()
}

func (m *Model) clarificationBody() string {
	if m.clarification == nil || len(m.clarification.Questions) == 0 {
		return ""
	}
	var body strings.Builder
	for i := 0; i < m.clarIndex && i < len(m.clarAnswers); i++ {
		fmt.Fprintf(&body, "Q%d: %s\nA: %s\n\n", i+1, m.clarification.Questions[i].Question, m.clarAnswers[i])
	}
	question := m.clarification.Questions[m.clarIndex]
	fmt.Fprintf(&body, "Question %d/%d\n\n%s\n", m.clarIndex+1, len(m.clarification.Questions), question.Question)
	if question.Recommendation != "" {
		fmt.Fprintf(&body, "\nRecommendation: %s\n", question.Recommendation)
	}
	if len(question.Choices) > 0 {
		body.WriteString("\nChoices:\n")
		for i, choice := range question.Choices {
			fmt.Fprintf(&body, "  %d. %s\n", i+1, choice)
		}
	}
	body.WriteString("\nEnter a choice number or type a custom answer. Esc cancels the turn.")
	return body.String()
}

func (m *Model) refreshClarificationPane() {
	if m.clarification == nil {
		return
	}
	m.panes.AddPersistent(Pane{
		ID: clarifyPaneID, Tool: "ask_user", Title: "Clarification", Kind: "clarification",
		Content: m.clarificationBody(), Status: PaneRunning,
	})
}

func (m *Model) handleClarificationKey(msg tea.KeyMsg) (bool, tea.Cmd) {
	if m.clarification == nil {
		return false, nil
	}
	switch msg.String() {
	case "enter":
		return true, m.answerClarification()
	case "esc":
		if m.turnCancel != nil {
			m.turnCancel()
		}
		m.status = "clarification cancelled"
		m.clearClarification()
		return true, nil
	}
	return false, nil
}

func (m *Model) answerClarification() tea.Cmd {
	if m.clarification == nil {
		return nil
	}
	text := strings.TrimSpace(m.input.Value())
	if text == "" {
		m.status = "type an answer before submitting"
		return nil
	}
	question := m.clarification.Questions[m.clarIndex]
	answer := text
	if number, err := strconv.Atoi(text); err == nil && number >= 1 && number <= len(question.Choices) {
		answer = question.Choices[number-1]
	}
	m.clarAnswers = append(m.clarAnswers, answer)
	m.clarIndex++
	m.input.SetValue("")
	if m.clarIndex < len(m.clarification.Questions) {
		m.refreshClarificationPane()
		m.status = fmt.Sprintf("question %d/%d answered", m.clarIndex, len(m.clarification.Questions))
		return nil
	}
	request := m.clarification
	answers := append([]string(nil), m.clarAnswers...)
	m.clearClarification()
	request.Respond(answers)
	m.status = "answers submitted"
	return nil
}

func (m *Model) clearClarification() {
	if m.clarification == nil && m.panes.Panes[clarifyPaneID] == nil {
		return
	}
	m.clarification = nil
	m.clarIndex = 0
	m.clarAnswers = nil
	m.panes.Remove(clarifyPaneID)
	m.input.SetValue("")
	m.input.Placeholder = defaultInputPlaceholder
	if m.focus == clarifyPaneID {
		m.focus = ChatPaneID
	}
}

func (m *Model) handleSkills(argument string) tea.Cmd {
	if m.executionAPI != nil {
		argument = strings.TrimSpace(argument)
		if argument != "" {
			api, id := m.executionAPI, m.executionSession
			return func() tea.Msg {
				content, err := api.ReadSkill(context.Background(), id, argument, "SKILL.md")
				return clientSkillMsg{session: id, skills: []client.SkillContent{content}, err: err}
			}
		}
		api, id := m.executionAPI, m.executionSession
		return func() tea.Msg {
			items, err := api.ListSkills(context.Background(), id)
			return clientSkillMsg{session: id, list: items, err: err}
		}
	}
	if m.skills == nil {
		m.status = "skills are unavailable"
		return nil
	}
	argument = strings.TrimSpace(argument)
	if argument != "" {
		if _, content, err := m.skills.Read(argument, "SKILL.md"); err == nil {
			m.overlay = "Skill: " + argument + "\n\n" + content
		} else {
			m.status = err.Error()
		}
		return nil
	}
	items, err := m.skills.List()
	if err != nil {
		m.status = err.Error()
		return nil
	}
	if len(items) == 0 {
		m.overlay = "No Agent Skills installed.\n\nGlobal: ~/.config/featheragent/skills\nProject: .featheragent/skills"
		return nil
	}
	var body strings.Builder
	body.WriteString("Agent Skills\n\n")
	for _, skill := range items {
		fmt.Fprintf(&body, "%-24s %-8s %s\n", "/"+skill.Name, skill.Scope, skill.Description)
	}
	body.WriteString("\nUse /skills <name> to view instructions, or /<name> to invoke a skill.")
	m.overlay = body.String()
	return nil
}

func (m *Model) invokeSkill(name, argument string) tea.Cmd {
	if m.executionAPI != nil {
		api, id := m.executionAPI, m.executionSession
		return func() tea.Msg {
			turn, err := api.InvokeSkill(context.Background(), id, name, argument)
			return clientSkillInvokeMsg{session: id, name: name, turn: turn, err: err}
		}
	}
	if m.skills == nil {
		m.status = "skills are unavailable"
		return nil
	}
	skill, content, err := m.skills.Read(name, "SKILL.md")
	if err != nil {
		m.status = "unknown command · /help"
		return nil
	}
	prompt := fmt.Sprintf("Apply the installed Agent Skill %q.\n\nSkill instructions:\n%s", skill.Name, content)
	if strings.TrimSpace(argument) != "" {
		prompt += "\n\nUser request:\n" + strings.TrimSpace(argument)
	}
	if m.turnActive {
		m.queued = append(m.queued, prompt)
		m.status = fmt.Sprintf("queued skill %s", name)
		return nil
	}
	return m.startTurn(prompt)
}

func openExternalURL(rawURL string) {
	if !strings.HasPrefix(rawURL, "http://") && !strings.HasPrefix(rawURL, "https://") {
		return
	}
	command := exec.Command("xdg-open", rawURL)
	_ = command.Start()
}
