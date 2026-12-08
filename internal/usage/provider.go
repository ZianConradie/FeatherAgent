package usage

import (
	"context"
	"errors"
	"strings"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/tokens"
)

// Provider records one usage event per completed model stream. It forwards all
// provider events unchanged, injecting an estimated Usage event only when the
// provider did not report one.
type Provider struct {
	Inner    agent.Provider
	Tracker  *Tracker
	Counter  *tokens.Counter
	Category string
	AgentID  string
}

func (p *Provider) Stream(ctx context.Context, req agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out := make(chan agent.StreamEvent)
	errs := make(chan error, 1)
	go func() {
		defer close(out)
		defer close(errs)
		if p.Inner == nil {
			errs <- errors.New("usage provider inner provider is nil")
			return
		}
		stream, innerErrs := p.Inner.Stream(ctx, req)
		counter := p.Counter
		if counter == nil {
			counter = tokens.New()
		}
		breakdown := counter.Request("", req.Messages, req.Tools)
		var text strings.Builder
		var calls []agent.ToolCall
		var reported *agent.Usage
		recorded := false
		record := func(usage agent.Usage) {
			if recorded || p.Tracker == nil {
				return
			}
			recorded = true
			_ = p.Tracker.RecordCall(Call{
				SessionID:        p.Tracker.Session(),
				AgentID:          p.AgentID,
				Model:            req.Model,
				Category:         p.Category,
				InputTokens:      usage.InputTokens,
				OutputTokens:     usage.OutputTokens,
				CachedTokens:     usage.CachedTokens,
				ReasoningTokens:  usage.ReasoningTokens,
				CachedKnown:      usage.CachedKnown,
				ReasoningKnown:   usage.ReasoningKnown,
				Reported:         usage.Reported,
				PromptTokens:     breakdown.Prompt,
				ToolTokens:       breakdown.Tools,
				HistoryTokens:    breakdown.History,
				ToolResultTokens: breakdown.ToolResults,
				OverheadTokens:   breakdown.Overhead,
			})
		}
		for stream != nil || innerErrs != nil {
			select {
			case <-ctx.Done():
				return
			case event, ok := <-stream:
				if !ok {
					stream = nil
					continue
				}
				if event.Usage != nil {
					usage := *event.Usage
					usage.Reported = true
					reported = &usage
					event.Usage = &usage
				}
				if event.TextDelta != "" {
					text.WriteString(event.TextDelta)
				}
				if event.ToolCall != nil {
					calls = append(calls, *event.ToolCall)
				}
				if event.Finish && reported == nil {
					estimated := agent.Usage{
						InputTokens:  breakdown.Total,
						OutputTokens: counter.CountOutput(text.String(), calls),
					}
					event.Usage = &estimated
					reported = &estimated
				}
				if event.Finish {
					record(*reported)
				}
				select {
				case out <- event:
				case <-ctx.Done():
					return
				}
			case err, ok := <-innerErrs:
				if !ok {
					innerErrs = nil
					continue
				}
				if err != nil {
					if reported != nil && !recorded {
						record(*reported)
					}
					errs <- err
					return
				}
			}
		}
		if reported != nil {
			record(*reported)
		}
	}()
	return out, errs
}
