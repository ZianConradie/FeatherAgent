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

const defaultKeepRecent = 8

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
	systemCount := 0
	for systemCount < len(request.Messages) && request.Messages[systemCount].Role == "system" {
		systemCount++
	}
	prefix := request.Messages[:systemCount]
	conversation := request.Messages[systemCount:]
	if len(conversation) <= keep {
		return agent.CompactionResult{Context: cloneMessages(request.Messages)}, nil
	}
	cut := findCut(conversation, keep)
	cut = ensurePairings(conversation, cut)
	if cut <= 0 {
		return agent.CompactionResult{Context: cloneMessages(request.Messages)}, nil
	}
	if c.Provider == nil {
		return agent.CompactionResult{}, errors.New("compaction provider is not configured")
	}
	older := conversation[:cut]
	kept := conversation[cut:]
	transcript := transcriptText(older, maxTranscriptChars)
	prompt := "Summarize the older conversation below for a coding agent. Preserve user requirements, " +
		"important decisions, constraints, unfinished tasks, relevant file paths and tool results. " +
		"Do not invent facts. Keep it concise but complete enough to continue the work.\n\n" + transcript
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
	context := make([]agent.Message, 0, len(prefix)+len(kept)+1)
	context = append(context, cloneMessages(prefix)...)
	context = append(context, agent.Message{Role: "system", Content: "Conversation summary (compacted):\n" + text})
	context = append(context, cloneMessages(kept)...)
	return agent.CompactionResult{Summary: text, Context: context, Removed: cut}, nil
}

func findCut(messages []agent.Message, keep int) int {
	target := max(0, len(messages)-keep)
	for i := target; i >= 0; i-- {
		if messages[i].Role == "user" {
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
