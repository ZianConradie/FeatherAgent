package permissions

import (
	"context"
	"sync"
	"sync/atomic"
)

// Broker carries approval requests from the runtime goroutine to the UI and
// the answer back. It is safe for concurrent use.
type Broker struct {
	requests  chan *Approval
	nextID    atomic.Uint64
	onPending func(*Approval)
}

// Approval is one pending request. The UI calls Respond exactly once.
type Approval struct {
	ID       uint64
	Info     ApprovalInfo
	answer   chan bool
	once     sync.Once
	resolved atomic.Bool
}

// NewBroker creates a broker with room for one pending request, which matches
// the runtime's sequential tool-call policy while still allowing a UI to attach
// before the first request arrives.
func NewBroker() *Broker {
	return &Broker{requests: make(chan *Approval, 4)}
}

// SetPendingHandler installs a synchronous gateway notification hook. It is
// invoked for each published request; handlers should return promptly.
func (b *Broker) SetPendingHandler(handler func(*Approval)) { b.onPending = handler }

// Requests is the stream a UI waits on.
func (b *Broker) Requests() <-chan *Approval        { return b.requests }
func (b *Broker) PendingRequests() <-chan *Approval { return b.requests }

// Approve implements Prompter.
func (b *Broker) Approve(ctx context.Context, info ApprovalInfo) (bool, error) {
	approval := &Approval{ID: b.nextID.Add(1), Info: info, answer: make(chan bool, 1)}
	select {
	case b.requests <- approval:
	case <-ctx.Done():
		return false, ctx.Err()
	}
	if b.onPending != nil {
		b.onPending(approval)
	}
	select {
	case allowed := <-approval.answer:
		// The approval may have been answered at the same instant its context
		// expired. Cancellation wins so an expired request can never authorize
		// a subsequent operation.
		if err := ctx.Err(); err != nil {
			return false, err
		}
		return allowed, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

// Respond records the user's decision. Subsequent calls are ignored.
func (a *Approval) Respond(allowed bool) { _ = a.TryRespond(allowed) }
func (a *Approval) TryRespond(allowed bool) bool {
	if !a.resolved.CompareAndSwap(false, true) {
		return false
	}
	a.once.Do(func() { a.answer <- allowed })
	return true
}
