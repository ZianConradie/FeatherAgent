// Package interaction carries user clarification requests from tools to an
// interactive client. It deliberately has no UI dependency.
package interaction

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
)

// Question is one clarification prompt. Choices are optional; free-form text
// is always accepted.
type Question struct {
	Question       string   `json:"question"`
	Choices        []string `json:"choices,omitempty"`
	Recommendation string   `json:"recommendation,omitempty"`
}

// Request is a pending clarification. Respond must be called at most once.
type Request struct {
	ID        uint64
	Questions []Question
	answers   chan []string
	done      chan struct{}
	once      sync.Once
}

// Cancelled reports whether the requesting turn ended before an answer was
// delivered. A nil request or a request from an older broker is active.
func (r *Request) Cancelled() bool {
	if r == nil || r.done == nil {
		return false
	}
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

// Respond delivers answers in question order.
func (r *Request) Respond(answers []string) {
	r.once.Do(func() { r.answers <- answers })
}

// Broker connects tools to an interactive client. A nil or unattached broker
// fails requests instead of silently inventing answers.
type Broker struct {
	requests chan *Request
	nextID   atomic.Uint64
}

func NewBroker() *Broker { return &Broker{requests: make(chan *Request, 4)} }

func (b *Broker) Requests() <-chan *Request { return b.requests }

// Ask blocks until the client answers or the context is cancelled.
func (b *Broker) Ask(ctx context.Context, questions []Question) ([]string, error) {
	if b == nil {
		return nil, errors.New("no interactive client is available for clarification")
	}
	if len(questions) == 0 {
		return nil, errors.New("at least one question is required")
	}
	request := &Request{ID: b.nextID.Add(1), Questions: append([]Question(nil), questions...), answers: make(chan []string, 1), done: make(chan struct{})}
	defer close(request.done)
	select {
	case b.requests <- request:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case answers := <-request.answers:
		if len(answers) != len(questions) {
			return nil, errors.New("clarification returned an incomplete answer set")
		}
		return answers, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
