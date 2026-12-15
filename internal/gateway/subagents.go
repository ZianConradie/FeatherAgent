package gateway

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/interaction"
	"github.com/featheragent/featheragent/internal/permissions"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/subagents"
	"github.com/featheragent/featheragent/internal/usage"
)

var ErrSubagentNotFound = errors.New("subagent not found in session")

type SubagentInfo struct {
	ID, SessionID, Profile, Task string
	Status                       SubagentStatus
	History                      []agent.Event
	Reasoning                    []agent.Event
	Result                       string
	Usage                        *usage.Totals
}

func (g *Gateway) subagentManager(id string) (*entry, *subagents.Manager, error) {
	g.mu.Lock()
	e := g.sessions[id]
	closed := g.closed
	g.mu.Unlock()
	if closed {
		return nil, nil, ErrClosed
	}
	if e == nil {
		return nil, nil, ErrNotFound
	}
	m, ok := e.session.Subagents.(*subagents.Manager)
	if !ok || m == nil {
		return e, nil, nil
	}
	return e, m, nil
}
func (g *Gateway) attachSubagents(e *entry, m *subagents.Manager) {
	previous := m.SetPersist
	_ = previous
	m.AddPersist(func(event subagents.PersistedEvent) error {
		rec := sessions.Record{Type: event.Type, Content: event.Content, Output: event.Output, AgentID: event.AgentID, Data: event.Data, WorkerProfile: event.Profile, WorkerTask: event.Task, WorkerStatus: string(event.Status)}
		if w, ok := m.Worker(event.AgentID); ok {
			rec.WorkerProfile = w.Profile
			rec.WorkerTask = w.Task
			rec.WorkerStatus = string(w.Status())
		}
		return e.session.Store.Append(e.session.Session.ID, rec)
	})
	m.SetWorkerHandler(func(w *subagents.Worker) { g.attachWorker(e, m, w) })
}
func (g *Gateway) attachWorker(e *entry, m *subagents.Manager, w *subagents.Worker) {
	if w == nil {
		return
	}
	history, stream := w.Subscribe()
	for _, ev := range history {
		g.publishSubagent(e, w, ev)
	}
	go func() {
		defer w.Unsubscribe(stream)
		for {
			select {
			case ev, ok := <-stream:
				if !ok {
					return
				}
				g.publishSubagent(e, w, ev)
			case <-w.DoneChan():
				for {
					select {
					case ev, ok := <-stream:
						if !ok {
							return
						}
						g.publishSubagent(e, w, ev)
					default:
						return
					}
				}
			case <-m.Done():
				return
			}
		}
	}()
	go func() { <-w.DoneChan(); g.publishSubagentLifecycle(e, w) }()
	if w.Permissions != nil {
		w.Permissions.Broker().SetPendingHandler(func(a *permissions.Approval) {
			if a != nil {
				g.registerInteraction(e, e.session.Session.ID, "subagent-"+w.ID, w.ID, InteractionApproval, a.Info.ToolName, redactText(a.Info.Reason, e.redact), nil, a, nil)
			}
		})
	}
	if w.Clarifications != nil {
		w.Clarifications.SetPendingHandler(func(c *interaction.Request) {
			if c != nil {
				g.registerInteraction(e, e.session.Session.ID, "subagent-"+w.ID, w.ID, InteractionClarification, "", "", c.Questions, nil, c)
			}
		})
	}
}
func (g *Gateway) publishSubagent(e *entry, w *subagents.Worker, ev agent.Event) {
	data, _ := json.Marshal(map[string]any{"agent_id": w.ID, "profile": w.Profile, "task": w.Task, "event": ev})
	e.publishSubagentEvent(w.ID, agent.Event{Type: agent.EventSubagent, Data: data}, g.replayLimit)
}
func (g *Gateway) publishSubagentLifecycle(e *entry, w *subagents.Worker) {
	status, _, result := w.Snapshot()
	data, _ := json.Marshal(map[string]any{"agent_id": w.ID, "profile": w.Profile, "task": w.Task, "status": status, "result": result.Text, "error": redactText(safeError(result.Err), e.redact)})
	e.publishSubagentEvent(w.ID, agent.Event{Type: agent.EventSubagent, Data: data}, g.replayLimit)
}
func safeError(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
func (e *entry) publishSubagentEvent(agentID string, ev agent.Event, capacity int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.sequence++
	wrapped := Event{SessionID: e.session.Session.ID, TurnID: "subagent-" + agentID, Sequence: e.sequence, Event: redactEvent(ev, e.redact)}
	e.replay.add(wrapped, capacity)
	for _, s := range e.subscribers {
		select {
		case s.ch <- wrapped:
		default:
			s.closed = true
			delete(e.subscribers, s.id)
			close(s.ch)
			close(s.done)
		}
	}
}
func (g *Gateway) ListSubagents(session string) ([]SubagentInfo, error) {
	e, m, err := g.subagentManager(session)
	if err != nil {
		return nil, err
	}
	out := []SubagentInfo{}
	seen := map[string]bool{}
	if m != nil {
		for _, w := range m.Workers() {
			seen[w.ID] = true
			status, history, result := w.Snapshot()
			info := SubagentInfo{ID: w.ID, SessionID: session, Profile: w.Profile, Task: w.Task, Status: SubagentStatus(status), History: history, Reasoning: filterSubagentEvents(history, "reasoning"), Result: result.Text}
			if e.session.Usage != nil {
				snap := e.session.Usage.Snapshot(time.Now())
				if totals := snap.Session.Subagents[w.ID]; totals != nil {
					copy := *totals
					info.Usage = &copy
				}
			}
			out = append(out, info)
		}
	}
	for _, info := range g.persistedSubagents(e) {
		if !seen[info.ID] {
			out = append(out, info)
		}
	}
	for i := range out {
		out[i] = redactSubagentInfo(out[i], e.redact)
	}
	return out, nil
}
func (g *Gateway) GetSubagent(session, id string) (SubagentInfo, error) {
	e, m, err := g.subagentManager(session)
	if err != nil {
		return SubagentInfo{}, err
	}
	if m == nil {
		info, err := g.persistedSubagent(e, id)
		if err != nil {
			return SubagentInfo{}, err
		}
		return redactSubagentInfo(info, e.redact), nil
	}
	w, ok := m.Worker(id)
	if !ok {
		info, err := g.persistedSubagent(e, id)
		if err != nil {
			return SubagentInfo{}, err
		}
		return redactSubagentInfo(info, e.redact), nil
	}
	status, h, result := w.Snapshot()
	info := SubagentInfo{ID: w.ID, SessionID: session, Profile: w.Profile, Task: w.Task, Status: SubagentStatus(status), History: h, Reasoning: filterSubagentEvents(h, "reasoning"), Result: result.Text}
	if e.session.Usage != nil {
		snap := e.session.Usage.Snapshot(time.Now())
		if totals := snap.Session.Subagents[id]; totals != nil {
			copy := *totals
			info.Usage = &copy
		}
	}
	return redactSubagentInfo(info, e.redact), nil
}
func (g *Gateway) CancelSubagent(session, id string) error {
	_, m, err := g.subagentManager(session)
	if err != nil {
		return err
	}
	if m == nil {
		return ErrSubagentNotFound
	}
	if _, ok := m.Worker(id); !ok {
		return ErrSubagentNotFound
	}
	return m.Cancel(id)
}
func (g *Gateway) SteerSubagent(session, id, text string) error {
	_, m, err := g.subagentManager(session)
	if err != nil {
		return err
	}
	if m == nil {
		return ErrSubagentNotFound
	}
	w, ok := m.Worker(id)
	if !ok {
		return ErrSubagentNotFound
	}
	if !w.Steer(text) {
		return fmt.Errorf("subagent cannot accept steering")
	}
	return nil
}
func (g *Gateway) MessageSubagent(session, id, text string) error {
	_, m, err := g.subagentManager(session)
	if err != nil {
		return err
	}
	if m == nil {
		return ErrSubagentNotFound
	}
	if _, ok := m.Worker(id); !ok {
		return ErrSubagentNotFound
	}
	return m.Send("parent", id, text)
}
func (g *Gateway) SubagentHistory(session, id string) ([]agent.Event, error) {
	info, err := g.GetSubagent(session, id)
	if err != nil {
		return nil, err
	}
	return append([]agent.Event(nil), info.History...), nil
}
func (g *Gateway) RespondSubagentInteraction(session, workerID, turnID, interactionID string, response InteractionResponse) error {
	_, m, err := g.subagentManager(session)
	if err != nil {
		return err
	}
	if m == nil {
		return ErrSubagentNotFound
	}
	if _, ok := m.Worker(workerID); !ok {
		return ErrSubagentNotFound
	}
	return g.RespondInteraction(session, turnID, interactionID, response)
}
func (g *Gateway) SubagentMessageParent(session, workerID, text string) error {
	_, m, err := g.subagentManager(session)
	if err != nil {
		return err
	}
	if m == nil {
		return ErrSubagentNotFound
	}
	if _, ok := m.Worker(workerID); !ok {
		return ErrSubagentNotFound
	}
	return m.Send(workerID, "parent", strings.TrimSpace(text))
}

func filterSubagentEvents(events []agent.Event, kind string) []agent.Event {
	out := []agent.Event{}
	for _, ev := range events {
		if strings.Contains(string(ev.Type), kind) {
			out = append(out, ev)
		}
	}
	return out
}

func (g *Gateway) persistedSubagents(e *entry) []SubagentInfo {
	if e.session.Store == nil {
		return nil
	}
	// Stream only subagent records instead of loading the whole transcript:
	// a resumed 50k-record session must not materialize its entire JSONL on
	// every subscribe.
	records, err := e.session.Store.ScanSubagentRecords(e.session.Session.ID)
	if err != nil {
		return nil
	}
	infos := map[string]*SubagentInfo{}
	for _, record := range records {
		if record.AgentID == "" || !strings.HasPrefix(record.Type, "subagent_") {
			continue
		}
		info := infos[record.AgentID]
		if info == nil {
			info = &SubagentInfo{ID: record.AgentID, SessionID: e.session.Session.ID}
			infos[record.AgentID] = info
		}
		if record.WorkerProfile != "" {
			info.Profile = record.WorkerProfile
		}
		if record.WorkerTask != "" {
			info.Task = record.WorkerTask
		}
		if record.WorkerStatus != "" {
			info.Status = SubagentStatus(record.WorkerStatus)
		}
		switch record.Type {
		case "subagent_spawned":
			var d struct{ Profile, Task, Status string }
			_ = json.Unmarshal(record.Data, &d)
			info.Profile = d.Profile
			info.Task = d.Task
			info.Status = SubagentStatus(d.Status)
		case "subagent_completed":
			info.Status = SubagentStatus(subagents.StatusCompleted)
			info.Result = record.Content
		case "subagent_failed":
			info.Status = SubagentStatus(subagents.StatusFailed)
			info.Result = record.Content
		case "subagent_cancelled":
			info.Status = SubagentStatus(subagents.StatusCancelled)
			info.Result = record.Content
		case "subagent_event":
			var ev agent.Event
			if json.Unmarshal(record.Data, &ev) == nil {
				info.History = append(info.History, ev)
				if strings.Contains(string(ev.Type), "reasoning") {
					info.Reasoning = append(info.Reasoning, ev)
				}
			}
		}
	}
	out := make([]SubagentInfo, 0, len(infos))
	for _, v := range infos {
		if v.Status == "" {
			v.Status = SubagentStatus(subagents.StatusCompleted)
		}
		out = append(out, *v)
	}
	return out
}
func (g *Gateway) persistedSubagent(e *entry, id string) (SubagentInfo, error) {
	for _, info := range g.persistedSubagents(e) {
		if info.ID == id {
			return info, nil
		}
	}
	return SubagentInfo{}, ErrSubagentNotFound
}

func redactSubagentInfo(info SubagentInfo, r redactor) SubagentInfo {
	info.Task = redactText(info.Task, r)
	info.Result = redactText(info.Result, r)
	for i := range info.History {
		info.History[i] = redactEvent(info.History[i], r)
	}
	for i := range info.Reasoning {
		info.Reasoning[i] = redactEvent(info.Reasoning[i], r)
	}
	return info
}
