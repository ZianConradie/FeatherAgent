package gateway

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/interaction"
	"github.com/featheragent/featheragent/internal/permissions"
	"github.com/featheragent/featheragent/internal/subagents"
)

var (
	ErrInteractionNotFound       = errors.New("interaction not found")
	ErrInteractionResolved       = errors.New("interaction already resolved")
	ErrInteractionInvalid        = errors.New("invalid interaction response")
	ErrInteractionScope          = errors.New("interaction belongs to a different session or turn")
	ErrPermissionRestartRequired = errors.New("shared permission configuration changed; restart gateway before starting another turn")
)

type pendingInteraction struct {
	public        Interaction
	approval      *permissions.Approval
	clarification *interaction.Request
	resolveOnce   sync.Once
	resolved      atomic.Bool
}

func interactionID(session, turn string, n uint64) string {
	return fmt.Sprintf("%s/%s/%d", session, turn, n)
}
func (g *Gateway) activeTurn(session string) (*entry, *turn, error) {
	g.mu.Lock()
	e := g.sessions[session]
	closed := g.closed
	g.mu.Unlock()
	if closed {
		return nil, nil, ErrClosed
	}
	if e == nil {
		return nil, nil, ErrNotFound
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.active == nil {
		return nil, nil, ErrBusy
	}
	return e, e.active, nil
}
func (g *Gateway) registerInteraction(e *entry, session, turnID, agentID string, kind InteractionKind, tool, reason, arguments string, questions []interaction.Question, a *permissions.Approval, c *interaction.Request) *pendingInteraction {
	e.mu.Lock()
	t := e.active
	e.mu.Unlock()
	if t == nil {
		return nil
	}
	if t.id != turnID {
		return nil
	}
	id := g.nextInteraction.Add(1)
	copyQuestions := make([]interaction.Question, len(questions))
	for i, q := range questions {
		copyQuestions[i] = q
		copyQuestions[i].Choices = append([]string(nil), q.Choices...)
	}
	// Redact the public copy at registration so raw secrets never enter pending
	// state, client events, or interaction history. The raw approval and
	// clarification objects remain untouched for actual permission resolution.
	public := redactInteraction(Interaction{ID: interactionID(session, turnID, id), SessionID: session, TurnID: turnID, AgentID: agentID, Kind: kind, ToolName: tool, Reason: reason, Arguments: arguments, Questions: copyQuestions, CreatedAt: time.Now().UTC()}, e.redact)
	item := &pendingInteraction{public: public, approval: a, clarification: c}
	e.mu.Lock()
	if e.active != t || e.closing {
		e.mu.Unlock()
		return nil
	}
	e.pending[item.public.ID] = item
	e.interactionHistory[item.public.ID] = item.public
	e.mu.Unlock()
	e.publishInteraction(turnID, agent.Event{Type: agent.EventInteractionRequested, Data: mustJSON(item.public)}, g.replayLimit)
	return item
}
func mustJSON(v any) json.RawMessage { b, _ := json.Marshal(v); return b }
func (e *entry) publishInteraction(turnID string, ev agent.Event, capacity int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.sequence++
	ev = redactEvent(ev, e.redact)
	event := Event{SessionID: e.session.Session.ID, TurnID: turnID, Sequence: e.sequence, Event: ev}
	e.replay.add(event, capacity)
	for _, s := range e.subscribers {
		if s.closed {
			continue
		}
		select {
		case s.ch <- event:
		default:
			s.closed = true
			delete(e.subscribers, s.id)
			close(s.ch)
			close(s.done)
		}
	}
}
func (g *Gateway) resolveInteraction(session, turnID, id string, kind InteractionKind, approved bool, answers []string) error {
	g.mu.Lock()
	e := g.sessions[session]
	closed := g.closed
	g.mu.Unlock()
	if closed {
		return ErrClosed
	}
	if e == nil {
		return ErrNotFound
	}
	e.mu.Lock()
	item := e.pending[id]
	if item == nil {
		if strings.HasPrefix(id, session+"/") {
			parts := strings.Split(id, "/")
			if len(parts) > 1 && turnID != "" && parts[1] != turnID {
				e.mu.Unlock()
				return ErrInteractionScope
			}
		}
		e.mu.Unlock()
		return ErrInteractionNotFound
	}
	if item.public.SessionID != session || item.public.TurnID != turnID {
		e.mu.Unlock()
		return ErrInteractionScope
	}
	if item.public.Kind != kind {
		e.mu.Unlock()
		return ErrInteractionInvalid
	}
	if kind == InteractionClarification && !validAnswers(item.public.Questions, answers) {
		e.mu.Unlock()
		return ErrInteractionInvalid
	}
	if !item.resolved.CompareAndSwap(false, true) {
		e.mu.Unlock()
		return ErrInteractionResolved
	}
	delete(e.pending, id)
	e.mu.Unlock()
	if item.approval != nil {
		item.approval.Respond(approved)
	}
	if item.clarification != nil {
		item.clarification.Respond(append([]string(nil), answers...))
	}
	payload := mustJSON(map[string]any{"id": id, "approved": approved, "answered": kind == InteractionClarification})
	e.publishInteraction(turnID, agent.Event{Type: agent.EventInteractionResolved, Data: payload}, g.replayLimit)
	return nil
}
func (g *Gateway) RespondApproval(session, turnID, id string, approved bool) error {
	return g.resolveInteraction(session, turnID, id, InteractionApproval, approved, nil)
}
func (g *Gateway) RespondClarification(session, turnID, id string, answers []string) error {
	return g.resolveInteraction(session, turnID, id, InteractionClarification, false, answers)
}
func validAnswers(q []interaction.Question, a []string) bool {
	if len(q) != len(a) {
		return false
	}
	for i, v := range a {
		v = strings.TrimSpace(v)
		if v == "" {
			return false
		}
		choices := q[i].Choices
		if len(choices) > 0 {
			found := false
			for _, c := range choices {
				if strings.EqualFold(strings.TrimSpace(c), v) {
					found = true
					break
				}
			}
			if !found && strings.TrimSpace(q[i].Recommendation) == "" {
				return false
			}
		}
	}
	return true
}
func (g *Gateway) PendingInteractions(session string) ([]Interaction, error) {
	g.mu.Lock()
	e := g.sessions[session]
	closed := g.closed
	g.mu.Unlock()
	if closed {
		return nil, ErrClosed
	}
	if e == nil {
		return nil, ErrNotFound
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]Interaction, 0, len(e.pending))
	for _, p := range e.pending {
		out = append(out, redactInteraction(p.public, e.redact))
	}
	return out, nil
}
func (g *Gateway) RespondInteraction(session, turnID, id string, response InteractionResponse) error {
	switch response.Kind {
	case InteractionApproval:
		return g.RespondApproval(session, turnID, id, response.Approved)
	case InteractionClarification:
		return g.RespondClarification(session, turnID, id, response.Answers)
	default:
		return ErrInteractionInvalid
	}
}

type InteractionResponse struct {
	Kind     InteractionKind
	Approved bool
	Answers  []string
}

func attachInteractionHandlers(g *Gateway, e *entry, t *turn) {
	id := e.session.Session.ID
	if p, ok := e.session.Agent.Authorizer.(*permissions.Manager); ok {
		p.Broker().SetPendingHandler(func(a *permissions.Approval) {
			if a == nil {
				return
			}
			g.registerInteraction(e, id, t.id, "", InteractionApproval, a.Info.ToolName, a.Info.Reason, a.Info.Arguments, nil, a, nil)
		})
	}
	if e.session.Clarifications != nil {
		e.session.Clarifications.SetPendingHandler(func(c *interaction.Request) {
			if c == nil {
				return
			}
			g.registerInteraction(e, id, t.id, "", InteractionClarification, "", "", "", c.Questions, nil, c)
		})
	}
	if m, ok := e.session.Subagents.(*subagents.Manager); ok && m != nil {
		for _, w := range m.Workers() {
			g.attachWorkerInteractions(e, t, w)
		}
	}
}
func (g *Gateway) cancelTurnInteractions(e *entry, t *turn) {
	e.mu.Lock()
	list := make([]*pendingInteraction, 0)
	for id, p := range e.pending {
		if p.public.TurnID == t.id {
			if !p.resolved.CompareAndSwap(false, true) {
				continue
			}
			delete(e.pending, id)
			list = append(list, p)
		}
	}
	e.mu.Unlock()
	for _, p := range list {
		if p.approval != nil {
			p.approval.Respond(false)
		}
		if p.clarification != nil {
			p.clarification.Respond(nil)
		}
		e.publishInteraction(t.id, agent.Event{Type: agent.EventInteractionResolved, Data: mustJSON(map[string]string{"id": p.public.ID, "state": "cancelled"})}, g.replayLimit)
	}
}
func (g *Gateway) cancelEntryInteractions(e *entry) {
	e.mu.Lock()
	list := make([]*pendingInteraction, 0, len(e.pending))
	for id, p := range e.pending {
		delete(e.pending, id)
		p.resolved.Store(true)
		list = append(list, p)
	}
	e.mu.Unlock()
	for _, p := range list {
		if p.approval != nil {
			p.approval.Respond(false)
		}
		if p.clarification != nil {
			p.clarification.Respond(nil)
		}
	}
}

func (g *Gateway) attachWorkerInteractions(e *entry, t *turn, worker *subagents.Worker) {
	id := e.session.Session.ID
	if worker == nil {
		return
	}
	if worker.Permissions != nil {
		worker.Permissions.Broker().SetPendingHandler(func(a *permissions.Approval) {
			if a != nil {
				g.registerInteraction(e, id, t.id, worker.ID, InteractionApproval, a.Info.ToolName, a.Info.Reason, a.Info.Arguments, nil, a, nil)
			}
		})
	}
	if worker.Clarifications != nil {
		worker.Clarifications.SetPendingHandler(func(c *interaction.Request) {
			if c != nil {
				g.registerInteraction(e, id, t.id, worker.ID, InteractionClarification, "", "", "", c.Questions, nil, c)
			}
		})
	}
}
