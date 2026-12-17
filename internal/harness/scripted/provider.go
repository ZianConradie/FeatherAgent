// Package scripted provides a deterministic, configurable agent.Provider for
// isolated gateway/TUI harnesses. It never contacts a paid provider: text is
// streamed slowly in chunks, tool calls are emitted as real runtime tool calls,
// and provider errors, cancellation and recovery are controlled by scripts.
package scripted

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
)

// Call describes one provider request made by the agent runtime.
type Call struct {
	// Turn is the 1-based count of user messages in the request.
	Turn int
	// ToolResults is the number of tool result messages since the last user
	// message, i.e. how far the current turn's tool rounds have progressed.
	ToolResults int
	// Attempt is the 1-based attempt number for this turn and tool round. It
	// increments after transient provider errors cause a runtime retry.
	Attempt int
	Request agent.Request
}

// Round is one scripted provider response. Chunks are streamed as text deltas
// spaced by Delay. ToolCalls are emitted after the text. Err simulates a
// provider failure; Retryable wraps it as an agent.RetryableError so the
// runtime exercises its retry/recovery path. WaitForCancel blocks after the
// chunks until the turn context is cancelled.
type Round struct {
	Chunks        []string
	Delay         time.Duration
	ToolCalls     []agent.ToolCall
	Err           error
	Retryable     bool
	WaitForCancel bool
	// Usage, when non-nil, is reported on the final stream event. When nil the
	// usage wrapper records an estimate.
	Usage *agent.Usage
}

// RespondFunc builds the scripted round for a provider call.
type RespondFunc func(Call) Round

// Provider is a configurable scripted agent.Provider.
type Provider struct {
	respond RespondFunc

	mu       sync.Mutex
	calls    []Call
	attempts map[string]int
}

func New(respond RespondFunc) *Provider {
	return &Provider{respond: respond, attempts: make(map[string]int)}
}

func (p *Provider) Stream(ctx context.Context, req agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	call := p.observe(req)
	round := Round{Delay: 120 * time.Millisecond}
	if p.respond != nil {
		round = p.respond(call)
	}
	out := make(chan agent.StreamEvent, 1)
	errs := make(chan error, 1)
	go func() {
		defer close(out)
		defer close(errs)
		sendEvent := func(event agent.StreamEvent) bool {
			select {
			case out <- event:
				return true
			case <-ctx.Done():
				return false
			}
		}
		for _, chunk := range round.Chunks {
			if chunk == "" {
				continue
			}
			if round.Delay > 0 {
				timer := time.NewTimer(round.Delay)
				select {
				case <-timer.C:
				case <-ctx.Done():
					timer.Stop()
					errs <- ctx.Err()
					return
				}
			}
			if !sendEvent(agent.StreamEvent{TextDelta: chunk}) {
				errs <- ctx.Err()
				return
			}
		}
		if round.WaitForCancel {
			<-ctx.Done()
			errs <- ctx.Err()
			return
		}
		if round.Err != nil {
			err := round.Err
			if round.Retryable {
				err = &agent.RetryableError{Err: err}
			}
			errs <- err
			return
		}
		for i := range round.ToolCalls {
			call := round.ToolCalls[i]
			if !sendEvent(agent.StreamEvent{ToolCall: &call}) {
				errs <- ctx.Err()
				return
			}
		}
		if round.Usage != nil {
			usage := *round.Usage
			if !sendEvent(agent.StreamEvent{Usage: &usage}) {
				errs <- ctx.Err()
				return
			}
		}
		if !sendEvent(agent.StreamEvent{Finish: true}) {
			errs <- ctx.Err()
		}
	}()
	return out, errs
}

func (p *Provider) observe(req agent.Request) Call {
	turn := 0
	lastUser := -1
	for i, message := range req.Messages {
		if message.Role == "user" {
			turn++
			lastUser = i
		}
	}
	toolResults := 0
	for i := lastUser + 1; i < len(req.Messages); i++ {
		if req.Messages[i].Role == "tool" {
			toolResults++
		}
	}
	key := strings.Join([]string{itoa(turn), itoa(toolResults)}, ":")
	p.mu.Lock()
	p.attempts[key]++
	attempt := p.attempts[key]
	call := Call{Turn: turn, ToolResults: toolResults, Attempt: attempt, Request: req}
	p.calls = append(p.calls, call)
	p.mu.Unlock()
	return call
}

// Calls returns a snapshot of all observed provider calls.
func (p *Provider) Calls() []Call {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]Call(nil), p.calls...)
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var digits [20]byte
	pos := len(digits)
	for v > 0 {
		pos--
		digits[pos] = byte('0' + v%10)
		v /= 10
	}
	return string(digits[pos:])
}

// Simulated provider errors used by the interactive and automated scenarios.
var (
	ErrTransientProvider = errors.New("simulated temporary provider connection reset")
	ErrProviderFailure   = errors.New("provider returned HTTP 401: simulated provider failure: invalid credentials; check the configured API key environment variable")
)
