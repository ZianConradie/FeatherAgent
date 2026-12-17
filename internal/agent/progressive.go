package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"
)

// compactionRuntimeState holds per-runtime progressive compaction bookkeeping.
// It prevents repeated summarization of an unchanged over-threshold context and
// tracks failure/cancellation backoff without mutating session history.
type compactionRuntimeState struct {
	mu                   sync.Mutex
	lastSignature        string
	lastFailureSignature string
	attempts             int
	successes            int
	failures             int
	consecutiveFailures  int
	lastAttempt          time.Time
}

func newCompactionRuntimeState() *compactionRuntimeState {
	return &compactionRuntimeState{}
}

func (s *compactionRuntimeState) alreadyAttempted(signature string) bool {
	if s == nil || signature == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastSignature == signature
}

func (s *compactionRuntimeState) recordAttempt(signature string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastSignature = signature
	s.attempts++
	s.lastAttempt = time.Now()
}

func (s *compactionRuntimeState) recordSuccess() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.successes++
	s.consecutiveFailures = 0
	s.lastFailureSignature = ""
}

func (s *compactionRuntimeState) recordFailure(signature string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures++
	s.consecutiveFailures++
	s.lastFailureSignature = signature
}

func (s *compactionRuntimeState) blockedByFailures() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.consecutiveFailures >= 3
}

func compactionSignature(messages []Message, reason string) string {
	h := sha256.New()
	h.Write([]byte(reason))
	for _, message := range messages {
		h.Write([]byte{0})
		h.Write([]byte(message.Role))
		h.Write([]byte{0})
		h.Write([]byte(message.Content))
		h.Write([]byte{0})
		h.Write([]byte(message.ToolCallID))
		for _, call := range message.ToolCalls {
			h.Write([]byte{0})
			h.Write([]byte(call.ID))
			h.Write([]byte{0})
			h.Write([]byte(call.Name))
			h.Write([]byte{0})
			h.Write(call.Arguments)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func compactionRequestFor(r *Runtime, messages []Message, tools []ToolSpec, reason string) CompactionRequest {
	keep := r.KeepRecent
	if keep <= 0 {
		keep = 8
	}
	request := CompactionRequest{
		SystemPrompt:    r.SystemPrompt,
		Messages:        messages,
		Tools:           tools,
		KeepRecent:      keep,
		MaxOutputTokens: r.MaxOutputTokens,
	}
	if r.DisableProgressiveCompaction {
		return request
	}
	request.Reason = reason
	request.Preserve = DefaultPreservationRules()
	if r.ContextWindow > 0 {
		threshold := r.CompactAt
		if threshold <= 0 || threshold > 1 {
			threshold = 0.8
		}
		request.ContextWindow = r.ContextWindow
		target := int(float64(r.ContextWindow) * threshold * 0.65)
		if target < 1 {
			target = 1
		}
		request.TargetTokens = target
	}
	if r.Tokens != nil {
		request.CurrentTokens = r.Tokens.CountRequest(r.SystemPrompt, messages, tools)
	} else {
		request.CurrentTokens = estimateContextTokens(messages)
	}
	if maxRemoved := len(messages) - keep; maxRemoved > 0 {
		request.MaxRemoved = maxRemoved
	}
	return request
}

func estimateContextTokens(messages []Message) int {
	total := 0
	for _, message := range messages {
		total += len(message.Content)/4 + 4
		for _, call := range message.ToolCalls {
			total += len(call.Name)/4 + len(call.Arguments)/4 + 4
		}
	}
	return total
}

func compactionRemovedMessages(original, kept []Message) []Message {
	remaining := make(map[string]int, len(kept))
	for _, message := range kept {
		remaining[compactionMessageKey(message)]++
	}
	var removed []Message
	for _, message := range original {
		key := compactionMessageKey(message)
		if remaining[key] > 0 {
			remaining[key]--
			continue
		}
		removed = append(removed, message)
	}
	return removed
}

func compactionMessageKey(message Message) string {
	var b strings.Builder
	b.WriteString(message.Role)
	b.WriteString("\x00")
	b.WriteString(message.Content)
	b.WriteString("\x00")
	b.WriteString(message.ToolCallID)
	for _, call := range message.ToolCalls {
		b.WriteString("\x00")
		b.WriteString(call.ID)
		b.WriteString("\x00")
		b.WriteString(call.Name)
		b.WriteString("\x00")
		b.Write(call.Arguments)
	}
	return b.String()
}

func compactionRecoveryData(reason string, err error) []byte {
	if err == nil {
		return []byte(fmt.Sprintf(`{"reason":%q}`, reason))
	}
	data := []byte(fmt.Sprintf(`{"reason":%q,"error":%q}`, reason, err.Error()))
	return data
}
