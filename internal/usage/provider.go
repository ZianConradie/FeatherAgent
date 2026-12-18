package usage

import (
	"context"
	"errors"
	"strings"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/cacheeconomics"
	"github.com/featheragent/featheragent/internal/tokens"
)

// Provider records one usage event per completed model stream. It forwards all
// provider events unchanged, injecting an estimated Usage event only when the
// provider did not report one.
type Provider struct {
	Inner         agent.Provider
	Tracker       *Tracker
	Counter       *tokens.Counter
	Category      string
	AgentID       string
	CacheObserver *cacheeconomics.Observer
	CacheProvider string
	CacheAccount  string
	// CacheScope separates cache-state partitions within one tracker agent
	// (for example main requests from side questions or compaction). Empty
	// falls back to AgentID.
	CacheScope string
	// RequestLifecycle brackets regular requests to prevent concurrent refreshes.
	RequestLifecycle interface {
		BeginRequest()
		EndRequest()
	}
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
		if p.RequestLifecycle != nil {
			p.RequestLifecycle.BeginRequest()
			defer p.RequestLifecycle.EndRequest()
			if setter, ok := p.RequestLifecycle.(interface{ SetModel(string) }); ok {
				setter.SetModel(req.Model)
			}
		}
		var cacheObs cacheeconomics.RequestObservation
		if p.CacheObserver != nil {
			sessionID := ""
			if p.Tracker != nil {
				sessionID = p.Tracker.Session()
			}
			scope := p.CacheScope
			if scope == "" {
				scope = p.AgentID
			}
			cacheObs = p.CacheObserver.ObserveRequest(cacheeconomics.Partition{
				Provider:  p.CacheProvider,
				Account:   p.CacheAccount,
				Model:     req.Model,
				SessionID: sessionID,
			}, scope, p.Category, req)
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
		var recordErr error
		recorded := false
		record := func(usage agent.Usage) {
			if recorded {
				return
			}
			recorded = true
			if p.CacheObserver != nil {
				p.CacheObserver.ObserveNormalizedUsage(cacheObs, cacheeconomics.TokenUsage{
					InputTokens:         usage.InputTokens,
					CachedReadTokens:    usage.CachedTokens,
					CacheCreationTokens: usage.CacheCreationTokens,
					OutputTokens:        usage.OutputTokens,
					CachedKnown:         usage.CachedKnown,
					CacheCreationKnown:  usage.CacheCreationKnown,
				}, usage.Reported, usage.ProviderCostUSD)
			}
			if p.Tracker == nil {
				return
			}
			recordErr = p.Tracker.RecordCall(Call{
				SessionID:           p.Tracker.Session(),
				AgentID:             p.AgentID,
				Model:               req.Model,
				Category:            p.Category,
				InputTokens:         usage.InputTokens,
				OutputTokens:        usage.OutputTokens,
				CachedTokens:        usage.CachedTokens,
				CacheCreationTokens: usage.CacheCreationTokens,
				ReasoningTokens:     usage.ReasoningTokens,
				CachedKnown:         usage.CachedKnown,
				CacheCreationKnown:  usage.CacheCreationKnown,
				ReasoningKnown:      usage.ReasoningKnown,
				Reported:            usage.Reported,
				ProviderCostUSD:     usage.ProviderCostUSD,
				PromptTokens:        breakdown.Prompt,
				ToolTokens:          breakdown.Tools,
				HistoryTokens:       breakdown.History,
				ToolResultTokens:    breakdown.ToolResults,
				OverheadTokens:      breakdown.Overhead,
			})
		}
		// Flush usage reported by the provider even when cancellation or an error
		// ends the stream before Finish.
		defer func() {
			if reported != nil && !recorded {
				record(*reported)
			}
			if recordErr != nil {
				errs <- recordErr
			}
		}()
		flushReported := func() {
			if reported != nil && !recorded {
				record(*reported)
			}
		}
		captureUsage := func(event agent.StreamEvent) {
			if event.Usage != nil {
				usage := *event.Usage
				usage.Reported = true
				reported = &usage
			}
		}
		drainAvailable := func() {
			for stream != nil {
				select {
				case event, ok := <-stream:
					if !ok {
						stream = nil
						return
					}
					captureUsage(event)
				default:
					return
				}
			}
		}
		for stream != nil || innerErrs != nil {
			select {
			case <-ctx.Done():
				drainAvailable()
				flushReported()
				if recordErr != nil {
					errs <- errors.Join(ctx.Err(), recordErr)
					recordErr = nil
				}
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
					estimated := agent.Usage{InputTokens: breakdown.Total, OutputTokens: counter.CountOutput(text.String(), calls)}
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
					drainAvailable()
					flushReported()
					if recordErr != nil {
						err = errors.Join(err, recordErr)
						recordErr = nil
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
