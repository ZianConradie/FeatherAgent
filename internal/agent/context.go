package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"syscall"
	"time"
)

// complete performs one provider round with reactive compaction, budget
// checks, transient retries and a single context-overflow recovery. It returns
// the possibly compacted message slice to keep the turn and session state in
// sync.
func (r *Runtime) complete(ctx context.Context, messages []Message, tools []ToolSpec, emit func(Event) bool) ([]Message, string, []ToolCall, error) {
	if r.shouldCompact(messages, tools) {
		if compacted, ok := r.compact(ctx, messages, tools, "context threshold", emit); ok {
			messages = compacted
		}
		if ctx.Err() != nil {
			return messages, "", nil, ctx.Err()
		}
	}
	overflowRecovered := false
	retries := 0
	for {
		if r.Budget != nil {
			if err := r.Budget.Check(ctx); err != nil {
				return messages, "", nil, err
			}
		}
		response, calls, err := r.streamOnce(ctx, messages, tools, emit)
		if err == nil {
			return messages, response, calls, nil
		}
		if isContextOverflow(err) && !overflowRecovered && r.Compactor != nil {
			if compacted, ok := r.compact(ctx, messages, tools, "context overflow", emit); ok {
				messages = compacted
				overflowRecovered = true
				data, _ := json.Marshal(map[string]any{"reason": "context overflow", "attempt": retries})
				if !emit(Event{Type: EventRecovery, Text: "context overflow recovered by compaction; retrying once", Data: data}) {
					return messages, "", nil, ctx.Err()
				}
				continue
			}
		}
		if ctx.Err() != nil {
			return messages, "", nil, ctx.Err()
		}
		if isTransient(err) && retries < 3 {
			retries++
			if !emit(Event{Type: EventResponseReset}) {
				return messages, "", nil, ctx.Err()
			}
			delay := r.retryDelay(retries)
			var retryable *RetryableError
			if errors.As(err, &retryable) && retryable.RetryAfter > 0 {
				delay = retryable.RetryAfter
			}
			data, _ := json.Marshal(map[string]any{"attempt": retries, "reason": err.Error()})
			if !emit(Event{Type: EventRetry, Text: fmt.Sprintf("recovering provider stream (%d/3) in %s", retries, delay), Data: data}) {
				return messages, "", nil, ctx.Err()
			}
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return messages, "", nil, ctx.Err()
			}
			continue
		}
		return messages, "", nil, err
	}
}

func (r *Runtime) streamOnce(ctx context.Context, messages []Message, tools []ToolSpec, emit func(Event) bool) (string, []ToolCall, error) {
	request := Request{
		Model:           r.Model,
		Effort:          r.Effort,
		Messages:        providerMessageSnapshot(messages),
		Tools:           tools,
		MaxOutputTokens: r.MaxOutputTokens,
	}
	if r.Assembler != nil {
		assembled, err := r.Assembler.AssembleRequest(ctx, request)
		if err != nil {
			return "", nil, err
		}
		request = assembled
	}
	stream, errorsOut := r.Provider.Stream(ctx, request)
	var response string
	var calls []ToolCall
	lastActivity := time.Time{}
	lastState, lastName := "", ""
	setActivity := func(state, name string, count int64, force bool) bool {
		now := time.Now()
		if !force && state == lastState && name == lastName && now.Sub(lastActivity) < 75*time.Millisecond {
			return true
		}
		lastActivity = now
		lastState, lastName = state, name
		return emit(Event{Type: EventProviderActivity, Activity: state, ToolName: name, ByteCount: count})
	}

	if !setActivity("THINKING", "", 0, true) {
		return "", nil, ctx.Err()
	}
	finishSeen := false
	reasoningSeen := false
	var reasoningStarted time.Time
	// finalizeReasoning closes the current reasoning block exactly once. It
	// runs before assistant text, tool calls, completion, errors, cancellation
	// and interrupted streams so accumulated reasoning is never lost or merged
	// into a later block.
	finalizeReasoning := func() bool {
		if !reasoningSeen {
			return true
		}
		reasoningSeen = false
		return emit(Event{Type: EventReasoningBlockDone, ReasoningDuration: time.Since(reasoningStarted).Round(100 * time.Millisecond)})
	}
	for stream != nil || errorsOut != nil {
		select {
		case <-ctx.Done():
			finalizeReasoning()
			return "", nil, ctx.Err()
		case event, ok := <-stream:
			if !ok {
				stream = nil
				continue
			}
			if event.Activity != "" {
				if !setActivity(event.Activity, event.ToolName, event.ByteCount, false) {
					return "", nil, ctx.Err()
				}
			}
			if event.Usage != nil {
				usage := *event.Usage
				if !emit(Event{Type: EventUsage, Usage: &usage}) {
					return "", nil, ctx.Err()
				}
			}
			if event.ReasoningDelta != "" {
				if !reasoningSeen {
					reasoningStarted = time.Now()
				}
				reasoningSeen = true
				if !emit(Event{Type: EventReasoningDelta, Text: event.ReasoningDelta}) {
					return "", nil, ctx.Err()
				}
			}
			if event.ReasoningSummary != "" {
				if !reasoningSeen {
					reasoningStarted = time.Now()
				}
				reasoningSeen = true
				if !emit(Event{Type: EventReasoningSummary, Text: event.ReasoningSummary}) {
					return "", nil, ctx.Err()
				}
			}
			if event.TextDelta != "" {
				if !setActivity("STREAMING", "", 0, false) {
					return "", nil, ctx.Err()
				}
				if !finalizeReasoning() {
					return "", nil, ctx.Err()
				}
				response += event.TextDelta
				if !emit(Event{Type: EventTextDelta, Text: event.TextDelta}) {
					return "", nil, ctx.Err()
				}
			}
			if event.ToolCall != nil {
				if !finalizeReasoning() {
					return "", nil, ctx.Err()
				}
				calls = append(calls, *event.ToolCall)
			}
			if event.Finish {
				if !finalizeReasoning() {
					return "", nil, ctx.Err()
				}
				finishSeen = true
			}
		case err, ok := <-errorsOut:
			if !ok {
				errorsOut = nil
			} else if err != nil {
				finalizeReasoning()
				return "", nil, err
			}
		}
	}
	if !setActivity("THINKING", "", 0, true) {
		return "", nil, ctx.Err()
	}
	if !finishSeen {
		finalizeReasoning()
		return "", nil, &RetryableError{Err: errors.New("provider stream ended without a completed response")}
	}
	return response, calls, nil
}

// providerMessageSnapshot isolates the provider from later runtime history
// cleanup. Images are large and ephemeral, so only the message slice and image
// byte buffers need independent copies; ordinary text/tool data is immutable.
func providerMessageSnapshot(messages []Message) []Message {
	out := append([]Message(nil), messages...)
	for i := range out {
		if len(out[i].Images) == 0 {
			continue
		}
		images := make([]ImageContent, len(out[i].Images))
		for j, image := range out[i].Images {
			images[j] = ImageContent{MIMEType: image.MIMEType, Data: append([]byte(nil), image.Data...)}
		}
		out[i].Images = images
	}
	return out
}

func (r *Runtime) shouldCompact(messages []Message, tools []ToolSpec) bool {
	if r.Compactor == nil || r.Tokens == nil || r.ContextWindow <= 0 {
		return false
	}
	threshold := r.CompactAt
	if threshold <= 0 || threshold > 1 {
		threshold = 0.8
	}
	used := r.Tokens.CountRequest("", messages, tools)
	return used > int(float64(r.ContextWindow)*threshold)
}

func (r *Runtime) compact(ctx context.Context, messages []Message, tools []ToolSpec, reason string, emit func(Event) bool) ([]Message, bool) {
	if r.Compactor == nil {
		return messages, false
	}
	if err := ctx.Err(); err != nil {
		return messages, false
	}
	// Archive preservation is a precondition for replacing model-facing
	// context: if the session archive is unavailable, original records cannot
	// be guaranteed available through recall.
	if r.Archive != nil && r.Archive.IsDisabled() {
		emit(Event{Type: EventRecovery, Text: "compaction skipped: session archive unavailable", Data: compactionRecoveryData(reason, nil)})
		return messages, false
	}
	if r.compactionState == nil {
		r.compactionState = newCompactionRuntimeState()
	}
	signature := compactionSignature(messages, reason)
	if r.compactionState.alreadyAttempted(signature) {
		return messages, false
	}
	r.compactionState.recordAttempt(signature)
	request := compactionRequestFor(r, messages, tools, reason)
	result, err := r.Compactor.Compact(ctx, request)
	if err != nil {
		r.compactionState.recordFailure(signature)
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			data, _ := json.Marshal(map[string]any{"reason": reason, "error": err.Error()})
			emit(Event{Type: EventRecovery, Text: "compaction failed; keeping original context: " + err.Error(), Data: data})
		}
		return messages, false
	}
	if ctx.Err() != nil {
		r.compactionState.recordFailure(signature)
		return messages, false
	}
	if result.Removed == 0 || len(result.Context) == 0 {
		return messages, false
	}
	// Ensure every original record being replaced from model-facing context is
	// retained through the persistent archive before accepting the result.
	if preserver, ok := r.Archive.(interface {
		PreserveCompactionOriginals(context.Context, []Message) error
	}); ok {
		removed := compactionRemovedMessages(messages, result.Context)
		if err := preserver.PreserveCompactionOriginals(ctx, removed); err != nil {
			r.compactionState.recordFailure(signature)
			if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
				data, _ := json.Marshal(map[string]any{"reason": reason, "error": err.Error()})
				emit(Event{Type: EventRecovery, Text: "compaction failed; original records could not be archived: " + err.Error(), Data: data})
			}
			return messages, false
		}
	}
	data, _ := json.Marshal(map[string]any{
		"summary": result.Summary,
		"context": result.Context,
		"removed": result.Removed,
		"reason":  reason,
	})
	if !emit(Event{Type: EventContextCompacted, Text: result.Summary, Messages: result.Context, Data: data}) {
		return messages, false
	}
	r.compactionState.recordSuccess()
	if r.InvalidateContext != nil {
		r.InvalidateContext()
	}
	return result.Context, true
}

func (r *Runtime) recordToolUsage(event ToolEvent) {
	if r.Usage == nil || (event.Type != EventProcessComplete && event.Type != EventProcessFailed) {
		return
	}
	var data struct {
		SavedTokens      int `json:"rtk_saved_tokens"`
		OriginalTokens   int `json:"rtk_original_tokens"`
		CompressedTokens int `json:"rtk_compressed_tokens"`
	}
	if json.Unmarshal(event.Data, &data) != nil || data.SavedTokens <= 0 {
		return
	}
	r.Usage.RecordRTK(RTKSavings{SavedTokens: data.SavedTokens, OriginalTokens: data.OriginalTokens, CompressedTokens: data.CompressedTokens})
}

func (r *Runtime) retryDelay(attempt int) time.Duration {
	base := r.RetryBase
	if base <= 0 {
		base = 200 * time.Millisecond
	}
	delay := base
	for i := 1; i < attempt; i++ {
		delay *= 2
	}
	if delay > 5*time.Second {
		delay = 5 * time.Second
	}
	return delay
}

func isTransient(err error) bool {
	if err == nil {
		return false
	}
	var retryable *RetryableError
	if errors.As(err, &retryable) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && (netErr.Timeout() || netErr.Temporary()) {
		return true
	}
	if errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ETIMEDOUT) {
		return true
	}
	text := strings.ToLower(err.Error())
	for _, marker := range []string{"connection reset", "connection refused", "temporarily unavailable", "timeout", "http 429", "http 500", "http 502", "http 503", "http 504"} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

func isContextOverflow(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	for _, marker := range []string{
		"context_length_exceeded", "maximum context length", "context window",
		"too many tokens", "prompt is too long", "request too large",
	} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}
