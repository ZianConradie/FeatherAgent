// Package tokens provides deterministic token estimates for context sizing and
// usage fallback. Provider-reported usage always takes precedence; these counts
// are explicitly estimates.
package tokens

import (
	"encoding/json"
	"sync"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/tiktoken-go/tokenizer"
)

// Counter tokenizes text with OpenAI's embedded cl100k_base vocabulary and
// caches unchanged strings to avoid repeated work.
type Counter struct {
	mu    sync.Mutex
	cache map[string]int
}

// New returns a cl100k_base counter.
func New() *Counter {
	return &Counter{cache: make(map[string]int)}
}

var (
	encodingOnce sync.Once
	encoding     tokenizer.Codec
	encodingErr  error
)

func codec() (tokenizer.Codec, error) {
	encodingOnce.Do(func() {
		encoding, encodingErr = tokenizer.Get(tokenizer.Cl100kBase)
	})
	if encodingErr != nil {
		return nil, encodingErr
	}
	return encoding, nil
}

// CountText returns the cl100k_base token count for text.
func (c *Counter) CountText(text string) int {
	if text == "" {
		return 0
	}
	if c != nil {
		c.mu.Lock()
		if count, ok := c.cache[text]; ok {
			c.mu.Unlock()
			return count
		}
		c.mu.Unlock()
	}
	count := estimateFallback(text)
	if enc, err := codec(); err == nil {
		if ids, _, err := enc.Encode(text); err == nil {
			count = len(ids)
		}
	}
	if c != nil {
		c.mu.Lock()
		if len(c.cache) >= 4096 {
			c.cache = make(map[string]int)
		}
		c.cache[text] = count
		c.mu.Unlock()
	}
	return count
}

// estimateFallback is conservative and only used if the embedded vocabulary
// cannot initialize. It keeps the runtime usable while clearly estimating.
func estimateFallback(text string) int {
	if text == "" {
		return 0
	}
	return (len(text) + 3) / 4
}

// Breakdown separates prompt, schema, history and tool-result costs.
type Breakdown struct {
	Prompt      int
	Tools       int
	History     int
	ToolResults int
	Overhead    int
	Total       int
}

// Request counts system prompt, tool schemas, messages and response overhead.
func (c *Counter) Request(system string, messages []agent.Message, tools []agent.ToolSpec) Breakdown {
	b := Breakdown{Overhead: 3}
	if system != "" {
		b.Prompt = c.CountText(system) + 4
	}
	for _, message := range messages {
		b.Overhead += 4
		switch message.Role {
		case "system":
			b.Prompt += c.CountText(message.Content)
		case "tool":
			b.ToolResults += c.CountText(message.Content)
		default:
			b.History += c.CountText(message.Content)
		}
		if message.ToolCallID != "" {
			b.Overhead += c.CountText(message.ToolCallID)
		}
		for _, call := range message.ToolCalls {
			b.Overhead += 4 + c.CountText(call.Name) + c.CountText(string(call.Arguments))
		}
	}
	for _, spec := range tools {
		encoded, _ := json.Marshal(spec)
		b.Tools += c.CountText(string(encoded)) + 4
	}
	b.Total = b.Prompt + b.Tools + b.History + b.ToolResults + b.Overhead
	return b
}

// CountRequest is the total prompt/context estimate.
func (c *Counter) CountRequest(system string, messages []agent.Message, tools []agent.ToolSpec) int {
	return c.Request(system, messages, tools).Total
}

// CountOutput estimates a streamed response plus its tool calls.
func (c *Counter) CountOutput(text string, calls []agent.ToolCall) int {
	total := 3 + c.CountText(text)
	for _, call := range calls {
		total += 4 + c.CountText(call.Name) + c.CountText(string(call.Arguments))
	}
	return total
}
