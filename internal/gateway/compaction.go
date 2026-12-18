package gateway

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/featheragent/featheragent/internal/agent"
)

var nextCompactionID atomic.Uint64

type CompactionHandle struct {
	ID     string
	Events <-chan agent.Event
	Result <-chan agent.Result
	Cancel func()
}

// Compact starts a manual compaction while excluding concurrent main turns.
// Events are sequenced into the session subscription as well as returned here.
func (g *Gateway) Compact(ctx context.Context, id string) (CompactionHandle, error) {
	if err := ctx.Err(); err != nil {
		return CompactionHandle{}, err
	}
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return CompactionHandle{}, ErrClosed
	}
	e := g.sessions[id]
	if e == nil {
		g.mu.Unlock()
		return CompactionHandle{}, ErrNotFound
	}
	e.mu.Lock()
	g.mu.Unlock()
	if e.closed || e.closing {
		e.mu.Unlock()
		return CompactionHandle{}, ErrClosed
	}
	if e.active != nil || e.compacting || goalBlocksQueue(e) {
		e.mu.Unlock()
		return CompactionHandle{}, ErrBusy
	}
	if e.permissionsRestartRequired {
		e.mu.Unlock()
		return CompactionHandle{}, ErrPermissionRestartRequired
	}
	if e.session.Agent.Compactor == nil {
		e.mu.Unlock()
		return CompactionHandle{}, errors.New("compaction is not configured")
	}
	e.compacting = true
	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	e.compactCancel, e.compactDone = cancel, done
	compactionID := fmt.Sprintf("compact-%d", nextCompactionID.Add(1))
	events := make(chan agent.Event, 4)
	results := make(chan agent.Result, 1)
	publish := func(event agent.Event) {
		e.publish(compactionID, event, g.replayLimit)
		select {
		case events <- redactEvent(event, e.redact):
		case <-runCtx.Done():
		}
	}
	publishTerminal := func(event agent.Event) {
		e.publish(compactionID, event, g.replayLimit)
		events <- redactEvent(event, e.redact)
	}
	e.mu.Unlock()
	publish(agent.Event{Type: agent.EventStarted, Text: "context compaction started"})
	go func() {
		defer close(events)
		defer close(results)
		defer cancel()
		defer func() {
			e.mu.Lock()
			e.compacting = false
			e.compactCancel = nil
			e.compactDone = nil
			e.mu.Unlock()
			close(done)
		}()
		result, err := e.session.Compact(runCtx)
		if err != nil {
			eventType := agent.EventFailed
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				eventType = agent.EventCancelled
			}
			publishTerminal(agent.Event{Type: eventType, Err: err, Text: fmt.Sprintf("context compaction %s", eventType)})
			results <- agent.Result{Err: clientRedactedError(err, e.redact)}
			return
		}
		if result.Removed > 0 {
			stored, loadErr := e.session.Store.Load(id)
			if loadErr != nil {
				publishTerminal(agent.Event{Type: agent.EventFailed, Err: loadErr, Text: "context compaction failed"})
				results <- agent.Result{Err: clientRedactedError(loadErr, e.redact)}
				return
			}
			e.mu.Lock()
			e.state = append(e.state[:0], stored.Messages...)
			usage := contextUsage(e.session, e.state)
			e.mu.Unlock()
			publish(agent.Event{Type: agent.EventContextCompacted, Text: result.Summary, Messages: result.Context, ContextUsage: &usage})
		}
		publishTerminal(agent.Event{Type: agent.EventCompleted, Text: "context compaction completed"})
		results <- agent.Result{Text: result.Summary}
	}()
	return CompactionHandle{ID: compactionID, Events: events, Result: results, Cancel: cancel}, nil
}
