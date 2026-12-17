// Package compaction summarizes older conversation context while preserving
// recent messages, tool-call pairings and the complete original history.
package compaction

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/featheragent/featheragent/internal/agent"
)

type Compactor struct {
	Provider agent.Provider
	Model    string
	Effort   string
	// KeepRecent is used when the request does not specify a count.
	KeepRecent int
	// MaxOutputTokens, when set, takes precedence over the request.
	MaxOutputTokens int
}

const (
	defaultKeepRecent = 8
	summaryPrefix     = "Conversation summary (compacted):\n"
)

func (c *Compactor) Compact(ctx context.Context, request agent.CompactionRequest) (agent.CompactionResult, error) {
	if c == nil {
		return agent.CompactionResult{}, errors.New("compactor is not configured")
	}
	keep := request.KeepRecent
	if keep <= 0 {
		keep = c.KeepRecent
	}
	if keep <= 0 {
		keep = defaultKeepRecent
	}
	progressive := isProgressiveRequest(request)
	systemCount := leadingSystemPrefix(request.Messages, progressive)
	prefix := request.Messages[:systemCount]
	conversation := request.Messages[systemCount:]
	if len(conversation) <= keep {
		return agent.CompactionResult{Context: cloneMessages(request.Messages)}, nil
	}

	var cut int
	var pinned []agent.Message
	var removedCount int
	if progressive {
		var pinnedIndices map[int]bool
		cut, pinnedIndices, removedCount = chooseProgressiveCut(request, conversation, keep)
		if cut <= 0 {
			return agent.CompactionResult{Context: cloneMessages(request.Messages)}, nil
		}
		pinned = buildPinnedMessages(conversation, cut, pinnedIndices)
		if removedCount <= 0 {
			// Every removable message is protected. Summarizing would add cost
			// without reducing context, so leave the original unchanged.
			return agent.CompactionResult{Context: cloneMessages(request.Messages)}, nil
		}
	} else {
		cut = findCut(conversation, keep)
		cut = ensurePairings(conversation, cut)
		if cut <= 0 {
			return agent.CompactionResult{Context: cloneMessages(request.Messages)}, nil
		}
		removedCount = cut
	}
	if request.MaxRemoved > 0 && removedCount > request.MaxRemoved {
		// The staged bound wins: refuse rather than over-remove.
		return agent.CompactionResult{Context: cloneMessages(request.Messages)}, nil
	}
	if c.Provider == nil {
		return agent.CompactionResult{}, errors.New("compaction provider is not configured")
	}
	older := conversation[:cut]
	kept := conversation[cut:]
	transcript := transcriptText(older, maxTranscriptChars)
	guidance := "Summarize the older conversation below for a coding agent. Preserve user requirements, " +
		"important decisions, constraints, unfinished tasks, relevant file paths and tool results. " +
		"Do not invent facts. Keep it concise but complete enough to continue the work."
	if progressive {
		guidance += " Preserve active objectives, user constraints, unresolved errors, " +
			"tool-call pairings and important decisions verbatim where they matter."
	}
	prompt := guidance + "\n\n" + transcript
	maxOutput := request.MaxOutputTokens
	if c.MaxOutputTokens > 0 {
		maxOutput = c.MaxOutputTokens
	}
	stream, errs := c.Provider.Stream(ctx, agent.Request{
		Model:           c.Model,
		Effort:          c.Effort,
		MaxOutputTokens: maxOutput,
		Messages: []agent.Message{
			{Role: "system", Content: "You compact coding-agent conversations. Preserve decisions, requirements, unfinished work and tool results."},
			{Role: "user", Content: prompt},
		},
	})
	var summary strings.Builder
	finished := false
	for stream != nil || errs != nil {
		select {
		case <-ctx.Done():
			return agent.CompactionResult{}, ctx.Err()
		case event, ok := <-stream:
			if !ok {
				stream = nil
				continue
			}
			summary.WriteString(event.TextDelta)
			finished = finished || event.Finish
		case err, ok := <-errs:
			if !ok {
				errs = nil
			} else if err != nil {
				return agent.CompactionResult{}, err
			}
		}
	}
	if !finished {
		return agent.CompactionResult{}, errors.New("compaction stream ended without a completed response")
	}
	text := strings.TrimSpace(summary.String())
	if text == "" {
		return agent.CompactionResult{}, errors.New("compaction returned an empty summary")
	}
	context := make([]agent.Message, 0, len(prefix)+len(pinned)+len(kept)+1)
	context = append(context, cloneMessages(prefix)...)
	context = append(context, agent.Message{Role: "system", Content: summaryPrefix + text})
	context = append(context, pinned...)
	context = append(context, cloneMessages(kept)...)
	return agent.CompactionResult{Summary: text, Context: context, Removed: removedCount}, nil
}

func isProgressiveRequest(request agent.CompactionRequest) bool {
	return request.TargetTokens > 0 || request.ContextWindow > 0 || request.CurrentTokens > 0 || len(request.Preserve) > 0
}

func leadingSystemPrefix(messages []agent.Message, foldSummaries bool) int {
	count := 0
	for count < len(messages) && messages[count].Role == "system" {
		// In progressive mode a previous compaction summary is compactable
		// context: fold it into the next summary instead of stacking summaries
		// forever. Legacy single-shot callers keep their original behavior.
		if foldSummaries && isCompactionSummary(messages[count]) {
			break
		}
		count++
	}
	return count
}

func isCompactionSummary(message agent.Message) bool {
	return message.Role == "system" && strings.HasPrefix(message.Content, summaryPrefix)
}

func progressiveCut(request agent.CompactionRequest, conversation []agent.Message, keep int) int {
	maxCut := len(conversation) - keep
	if maxCut <= 0 {
		return 0
	}
	estimates := make([]int, len(conversation))
	totalEstimate := 0
	for i, message := range conversation {
		estimates[i] = estimateMessageTokens(message) + 4
		totalEstimate += estimates[i]
	}
	current := request.CurrentTokens
	if current <= 0 {
		current = totalEstimate
	}
	target := request.TargetTokens
	if target <= 0 {
		if request.ContextWindow > 0 {
			target = int(float64(request.ContextWindow) * 0.5)
		} else {
			target = totalEstimate / 2
		}
	}
	if target < 1 {
		target = 1
	}
	if current <= target {
		return 0
	}
	excess := float64(current - target)
	scale := 1.0
	if totalEstimate > 0 && current > 0 {
		scale = float64(current) / float64(totalEstimate)
	}
	removedEstimate := 0.0
	cut := 0
	for cut < maxCut && removedEstimate < excess {
		removedEstimate += float64(estimates[cut]) * scale
		cut++
	}
	if cut < 1 {
		cut = 1
	}
	if cut > maxCut {
		cut = maxCut
	}
	return cut
}

// chooseProgressiveCut selects the smallest pairing-safe cut whose removable
// (unprotected) older messages are enough to reach the target token level.
// Protected messages stay pinned, so the cut advances past them until enough
// unprotected context has been replaced or no more context can be removed.
func chooseProgressiveCut(request agent.CompactionRequest, conversation []agent.Message, keep int) (int, map[int]bool, int) {
	maxCut := len(conversation) - keep
	if maxCut <= 0 {
		return 0, nil, 0
	}
	// The newest retained tool pair may straddle len-keep. Retreat the upper
	// bound instead of refusing to compact older removable context entirely.
	maxCut = ensurePairings(conversation, maxCut)
	if maxCut <= 0 {
		return 0, nil, 0
	}
	initial := progressiveCut(request, conversation, keep)
	if initial <= 0 {
		return 0, nil, 0
	}
	if initial > maxCut {
		initial = maxCut
	}
	estimates := make([]int, len(conversation))
	totalEstimate := 0
	for i, message := range conversation {
		estimates[i] = estimateMessageTokens(message) + 4
		totalEstimate += estimates[i]
	}
	current := request.CurrentTokens
	if current <= 0 {
		current = totalEstimate
	}
	target := request.TargetTokens
	if target <= 0 {
		if request.ContextWindow > 0 {
			target = int(float64(request.ContextWindow) * 0.5)
		} else {
			target = totalEstimate / 2
		}
	}
	if target < 1 {
		target = 1
	}
	if current <= target {
		return 0, nil, 0
	}
	excess := float64(current - target)
	scale := 1.0
	if totalEstimate > 0 && current > 0 {
		scale = float64(current) / float64(totalEstimate)
	}

	var fallbackCut int
	var fallbackPinned map[int]bool
	fallbackRemoved := 0
	raw := initial
	for raw <= maxCut {
		cut := nextSafeCut(conversation, raw, maxCut)
		if cut <= 0 || cut > maxCut {
			break
		}
		pinned := selectProtectedIndices(conversation, cut, request.Preserve)
		expandPinnedPairs(conversation, cut, pinned)
		removedCount := 0
		removedEstimate := 0.0
		for i := 0; i < cut; i++ {
			if pinned[i] {
				continue
			}
			removedCount++
			removedEstimate += float64(estimates[i]) * scale
		}
		if removedCount > 0 {
			if request.MaxRemoved > 0 && removedCount > request.MaxRemoved {
				break
			}
			if removedCount > fallbackRemoved || fallbackCut == 0 {
				fallbackCut, fallbackPinned, fallbackRemoved = cut, pinned, removedCount
			}
			if removedEstimate >= excess {
				return cut, pinned, removedCount
			}
		}
		next := cut + 1
		if next <= raw {
			next = raw + 1
		}
		raw = next
	}
	if fallbackCut > 0 {
		return fallbackCut, fallbackPinned, fallbackRemoved
	}
	return 0, nil, 0
}

// nextSafeCut returns the smallest cut at or after start that does not split an
// assistant tool call from any of its tool results.
func nextSafeCut(messages []agent.Message, start, maxCut int) int {
	if start < 0 {
		start = 0
	}
	if start > maxCut {
		return maxCut + 1
	}
	cut := start
	lastResult := map[string]int{}
	callIndex := map[string]int{}
	for i, message := range messages {
		for _, call := range message.ToolCalls {
			if _, exists := callIndex[call.ID]; !exists {
				callIndex[call.ID] = i
			}
		}
		if message.Role == "tool" && message.ToolCallID != "" {
			lastResult[message.ToolCallID] = i
		}
	}
	for {
		changed := false
		for i := 0; i < cut; i++ {
			for _, call := range messages[i].ToolCalls {
				if result, ok := lastResult[call.ID]; ok && result >= cut {
					cut = result + 1
					changed = true
					if cut > maxCut {
						return maxCut + 1
					}
				}
			}
		}
		for i := 0; i < cut; i++ {
			message := messages[i]
			if message.Role != "tool" || message.ToolCallID == "" {
				continue
			}
			if callAt, ok := callIndex[message.ToolCallID]; ok && callAt >= cut {
				cut = callAt + 1
				changed = true
				if cut > maxCut {
					return maxCut + 1
				}
			}
		}
		if !changed {
			return cut
		}
	}
}

func estimateMessageTokens(message agent.Message) int {
	total := len(message.Content) / 4
	for _, call := range message.ToolCalls {
		total += len(call.Name)/4 + len(call.Arguments)/4 + 4
	}
	if message.Role == "system" {
		total = len(message.Content) / 4
	}
	return total
}

func selectProtectedIndices(conversation []agent.Message, cut int, rules []agent.PreservationRule) map[int]bool {
	wanted := map[string]bool{}
	for _, rule := range rules {
		if rule.Category != "" {
			wanted[rule.Category] = true
		}
	}
	if len(wanted) == 0 {
		for _, rule := range agent.DefaultPreservationRules() {
			wanted[rule.Category] = true
		}
	}
	pinned := map[int]bool{}
	firstUser := -1
	lastUserBeforeCut := -1
	for i := 0; i < cut; i++ {
		if conversation[i].Role == "user" {
			if firstUser < 0 {
				firstUser = i
			}
			lastUserBeforeCut = i
		}
	}
	for i := 0; i < cut; i++ {
		message := conversation[i]
		if isCompactionSummary(message) {
			// The next summary supersedes earlier summaries.
			continue
		}
		lower := strings.ToLower(message.Content)
		switch message.Role {
		case "system":
			// Non-leading system messages are steering guidance and must stay.
			pinned[i] = true
		case "user":
			if wanted[agent.PreserveActiveObjectives] && (i == firstUser || i == lastUserBeforeCut || matchesAny(lower, objectiveKeywords)) {
				pinned[i] = true
			}
			if wanted[agent.PreserveUserConstraints] && matchesAny(lower, constraintKeywords) {
				pinned[i] = true
			}
			if wanted[agent.PreserveImportantDecisions] && matchesAny(lower, decisionKeywords) {
				pinned[i] = true
			}
			if wanted[agent.PreserveUnresolvedErrors] && matchesAny(lower, unresolvedErrorKeywords) {
				pinned[i] = true
			}
		case "assistant":
			if wanted[agent.PreserveImportantDecisions] && matchesAny(lower, decisionKeywords) {
				pinned[i] = true
			}
			if wanted[agent.PreserveUnresolvedErrors] && matchesAny(lower, unresolvedErrorKeywords) {
				pinned[i] = true
			}
		case "tool":
			if wanted[agent.PreserveUnresolvedErrors] && isToolError(lower) {
				pinned[i] = true
			}
		}
	}
	return pinned
}

var objectiveKeywords = []string{
	"objective", "goal", "task:", "primary task", "main task", "we need to",
	"we are working on", "deliverable", "acceptance criteria",
}

var constraintKeywords = []string{
	"must", "must not", "don't", "do not", "never", "only ", "keep ", "preserve",
	"avoid", "constraint", "require", "without breaking", "should not", "shouldn't",
	"cannot", "can't", "no changes", "stable", "stay ",
}

var decisionKeywords = []string{
	"decision", "decided", "agreed", "we will", "we'll", "chose", "chosen",
	"going with", "approach", "architecture", "plan:", "settled on",
}

var unresolvedErrorKeywords = []string{
	"unresolved", "blocked", "error:", "failed", "failure", "exception",
	"timed out", "permission denied", "not found",
}

func isToolError(lower string) bool {
	if strings.Contains(lower, "tool error:") {
		return true
	}
	return matchesAny(lower, unresolvedErrorKeywords)
}

func matchesAny(text string, keywords []string) bool {
	for _, keyword := range keywords {
		if strings.Contains(text, keyword) {
			return true
		}
	}
	return false
}

func expandPinnedPairs(conversation []agent.Message, cut int, pinned map[int]bool) {
	changed := true
	for changed {
		changed = false
		for i := 0; i < cut; i++ {
			if !pinned[i] {
				continue
			}
			message := conversation[i]
			if message.Role == "tool" {
				for j := 0; j < cut; j++ {
					if !pinned[j] && hasToolCall(conversation[j], message.ToolCallID) {
						pinned[j] = true
						changed = true
					}
				}
			}
			if len(message.ToolCalls) > 0 {
				for j := 0; j < cut; j++ {
					if !pinned[j] && conversation[j].Role == "tool" && callsInclude(message, conversation[j].ToolCallID) {
						pinned[j] = true
						changed = true
					}
				}
			}
		}
	}
}

func hasToolCall(message agent.Message, callID string) bool {
	if callID == "" {
		return false
	}
	for _, call := range message.ToolCalls {
		if call.ID == callID {
			return true
		}
	}
	return false
}

func callsInclude(message agent.Message, callID string) bool {
	return hasToolCall(message, callID)
}

func buildPinnedMessages(conversation []agent.Message, cut int, pinned map[int]bool) []agent.Message {
	if len(pinned) == 0 {
		return nil
	}
	var out []agent.Message
	for i := 0; i < cut; i++ {
		if !pinned[i] {
			continue
		}
		message := conversation[i]
		if message.ToolCalls != nil {
			message.ToolCalls = append([]agent.ToolCall(nil), message.ToolCalls...)
		}
		out = append(out, message)
	}
	return out
}

func findCut(messages []agent.Message, keep int) int {
	target := max(0, len(messages)-keep)
	for i := target; i >= 0; i-- {
		if len(messages) > i && messages[i].Role == "user" {
			return i
		}
	}
	return target
}

// ensurePairings moves the cut back whenever an assistant tool call or its
// result would be split across the summary boundary.
func ensurePairings(messages []agent.Message, cut int) int {
	if cut > len(messages) {
		cut = len(messages)
	}
	if cut < 0 {
		cut = 0
	}
	for changed := true; changed; {
		changed = false
		calls := map[string]int{}
		for i := 0; i < cut; i++ {
			for _, call := range messages[i].ToolCalls {
				calls[call.ID] = i
			}
		}
		for i := cut; i < len(messages); i++ {
			if messages[i].Role != "tool" {
				continue
			}
			if callIndex, ok := calls[messages[i].ToolCallID]; ok && callIndex < cut {
				cut = callIndex
				changed = true
				break
			}
		}
		if changed {
			continue
		}
		// Never leave an assistant tool call in the summary while its results
		// remain in the retained context.
		for i := 0; i < cut; i++ {
			if len(messages[i].ToolCalls) == 0 {
				continue
			}
			ids := map[string]bool{}
			for _, call := range messages[i].ToolCalls {
				ids[call.ID] = true
			}
			for j := cut; j < len(messages); j++ {
				if messages[j].Role == "tool" && ids[messages[j].ToolCallID] {
					cut = i
					changed = true
					break
				}
			}
			if changed {
				break
			}
		}
	}
	return max(0, cut)
}

const maxTranscriptChars = 200_000

func transcriptText(messages []agent.Message, limit int) string {
	if limit <= 0 {
		limit = maxTranscriptChars
	}
	// Keep the newest older messages when the transcript is too large; they
	// are closest to the retained context and usually most relevant.
	start := 0
	used := 0
	for i := len(messages) - 1; i >= 0; i-- {
		size := len(messages[i].Content) + 40
		for _, call := range messages[i].ToolCalls {
			size += len(call.Arguments) + len(call.Name) + 20
		}
		if used+size > limit && i < len(messages)-1 {
			start = i + 1
			break
		}
		used += size
	}
	var text strings.Builder
	if start > 0 {
		fmt.Fprintf(&text, "[%d older messages omitted]\n", start)
	}
	for _, message := range messages[start:] {
		fmt.Fprintf(&text, "%s: %s\n", message.Role, truncate(message.Content, 8000))
		for _, call := range message.ToolCalls {
			fmt.Fprintf(&text, "tool_call %s(%s): %s\n", call.Name, call.ID, truncate(string(call.Arguments), 2000))
		}
	}
	return text.String()
}

func truncate(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "…"
}

func cloneMessages(messages []agent.Message) []agent.Message {
	out := make([]agent.Message, len(messages))
	copy(out, messages)
	for i := range out {
		if out[i].ToolCalls != nil {
			out[i].ToolCalls = append([]agent.ToolCall(nil), out[i].ToolCalls...)
		}
	}
	return out
}
