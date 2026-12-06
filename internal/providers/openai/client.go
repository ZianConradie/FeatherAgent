package openai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/featheragent/featheragent/internal/agent"
)

const (
	maxLine          = 1 << 20
	maxResponse      = 16 << 20
	maxToolCalls     = 128
	maxToolArguments = 1 << 20
)

type Client struct {
	Endpoint string
	APIKey   string
	HTTP     *http.Client
}

type request struct {
	Model           string        `json:"model"`
	ReasoningEffort string        `json:"reasoning_effort,omitempty"`
	Messages        []wireMessage `json:"messages"`
	Tools           []tool        `json:"tools,omitempty"`
	Stream          bool          `json:"stream"`
	Usage           usage         `json:"stream_options"`
}

type wireMessage struct {
	Role       string         `json:"role"`
	Content    string         `json:"content"`
	ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
}

type wireToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

func wireMessages(messages []agent.Message) []wireMessage {
	out := make([]wireMessage, len(messages))
	for i, message := range messages {
		out[i] = wireMessage{Role: message.Role, Content: message.Content, ToolCallID: message.ToolCallID}
		for _, call := range message.ToolCalls {
			wireCall := wireToolCall{ID: call.ID, Type: "function"}
			wireCall.Function.Name = call.Name
			wireCall.Function.Arguments = string(call.Arguments)
			out[i].ToolCalls = append(out[i].ToolCalls, wireCall)
		}
	}
	return out
}

type usage struct {
	Include bool `json:"include_usage"`
}

type tool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description,omitempty"`
		Parameters  json.RawMessage `json:"parameters"`
	} `json:"function"`
}

type chunk struct {
	Choices []struct {
		Index int `json:"index"`
		Delta struct {
			Content   string `json:"content"`
			ToolCalls []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

type callParts struct{ id, name, args string }

func (c *Client) Stream(ctx context.Context, in agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	events := make(chan agent.StreamEvent)
	errorsOut := make(chan error, 1)
	go func() {
		defer close(events)
		defer close(errorsOut)
		if err := c.stream(ctx, in, func(e agent.StreamEvent) error {
			select {
			case events <- e:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}); err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			errorsOut <- err
		}
	}()
	return events, errorsOut
}

func (c *Client) stream(ctx context.Context, in agent.Request, emit func(agent.StreamEvent) error) error {
	if c.Endpoint == "" {
		return errors.New("OpenAI-compatible endpoint is required")
	}
	tools := make([]tool, 0, len(in.Tools))
	for _, spec := range in.Tools {
		var t tool
		t.Type = "function"
		t.Function.Name, t.Function.Description, t.Function.Parameters = spec.Name, spec.Description, spec.Parameters
		tools = append(tools, t)
	}
	body, err := json.Marshal(request{Model: in.Model, ReasoningEffort: in.Effort, Messages: wireMessages(in.Messages), Tools: tools, Stream: true, Usage: usage{Include: true}})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		message, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("provider returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(message)))
	}
	limitedBody := &io.LimitedReader{R: resp.Body, N: maxResponse + 1}
	reader := bufio.NewReaderSize(limitedBody, 32*1024)
	calls := map[int]*callParts{}
	var completed bool
	var finishReason string
	var usageEvent *agent.Usage
	var data strings.Builder
	var hasData bool
	process := func() error {
		if !hasData {
			return nil
		}
		payload := data.String()
		data.Reset()
		hasData = false
		if payload == "[DONE]" {
			if !completed {
				return errors.New("provider stream ended before finish_reason")
			}
			return errDone
		}
		var ch chunk
		if err := json.Unmarshal([]byte(payload), &ch); err != nil {
			return fmt.Errorf("decode provider stream: %w", err)
		}
		if ch.Usage != nil {
			usageEvent = &agent.Usage{InputTokens: ch.Usage.PromptTokens, OutputTokens: ch.Usage.CompletionTokens}
		}
		if len(ch.Choices) > 1 {
			return errors.New("provider returned multiple choices; only one is supported")
		}
		for _, choice := range ch.Choices {
			if choice.Index != 0 {
				return fmt.Errorf("unsupported choice index %d", choice.Index)
			}
			if completed && (choice.Delta.Content != "" || len(choice.Delta.ToolCalls) > 0) {
				return errors.New("provider sent content after finish_reason")
			}
			if choice.FinishReason != nil {
				if completed {
					return fmt.Errorf("duplicate finish_reason %q", *choice.FinishReason)
				}
				switch *choice.FinishReason {
				case "stop", "tool_calls":
					completed, finishReason = true, *choice.FinishReason
				case "length":
					return errors.New("provider response reached token limit (finish_reason \"length\")")
				default:
					return fmt.Errorf("unsupported finish_reason %q", *choice.FinishReason)
				}
			}
			if choice.Delta.Content != "" {
				if err := emit(agent.StreamEvent{TextDelta: choice.Delta.Content}); err != nil {
					return err
				}
			}
			for _, part := range choice.Delta.ToolCalls {
				if part.Index < 0 || part.Index >= maxToolCalls {
					return fmt.Errorf("invalid tool-call index %d", part.Index)
				}
				if part.Type != "" && part.Type != "function" {
					return fmt.Errorf("unsupported tool call type %q", part.Type)
				}
				p := calls[part.Index]
				if p == nil {
					p = &callParts{}
					calls[part.Index] = p
				}
				p.id += part.ID
				p.name += part.Function.Name
				p.args += part.Function.Arguments
				if len(p.args) > maxToolArguments {
					return fmt.Errorf("tool-call arguments exceed %d bytes", maxToolArguments)
				}
			}
		}
		return nil
	}
	for {
		line, readErr := readLineLimit(reader, maxLine)
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if line == "" {
			if err := process(); err != nil {
				if errors.Is(err, errDone) {
					break
				}
				return err
			}
		} else if strings.HasPrefix(line, "data:") {
			part := strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " ")
			separator := 0
			if hasData {
				separator = 1
			}
			if data.Len()+len(part)+separator > maxResponse {
				return errors.New("provider SSE event exceeds 16 MiB limit")
			}
			if hasData {
				data.WriteByte('\n')
			}
			data.WriteString(part)
			hasData = true
		}
		if readErr != nil {
			if readErr != io.EOF {
				return readErr
			}
			if err := process(); err != nil && !errors.Is(err, errDone) {
				return err
			}
			break
		}
	}
	if limitedBody.N == 0 {
		return errors.New("provider response exceeds 16 MiB limit")
	}
	if !completed {
		return errors.New("provider stream ended without finish_reason")
	}
	if finishReason == "tool_calls" && len(calls) == 0 {
		return errors.New("tool_calls finish_reason without tool calls")
	}
	if finishReason == "stop" && len(calls) > 0 {
		return errors.New("stop finish_reason included tool calls")
	}
	if len(calls) > 0 {
		seenIDs := make(map[string]bool, len(calls))
		for i := 0; i < len(calls); i++ {
			p := calls[i]
			if p == nil || p.id == "" || seenIDs[p.id] || p.name == "" || !json.Valid([]byte(p.args)) {
				return fmt.Errorf("incomplete or invalid tool call at index %d", i)
			}
			seenIDs[p.id] = true
			var args map[string]json.RawMessage
			if json.Unmarshal([]byte(p.args), &args) != nil || args == nil {
				return fmt.Errorf("tool-call arguments at index %d must be a JSON object", i)
			}
			call := agent.ToolCall{ID: p.id, Name: p.name, Arguments: json.RawMessage(p.args)}
			if err := emit(agent.StreamEvent{ToolCall: &call}); err != nil {
				return err
			}
		}
	}
	if usageEvent != nil {
		if err := emit(agent.StreamEvent{Usage: usageEvent}); err != nil {
			return err
		}
	}
	return emit(agent.StreamEvent{Finish: true})
}

func readLineLimit(reader *bufio.Reader, limit int) (string, error) {
	var line []byte
	for {
		fragment, err := reader.ReadSlice('\n')
		if len(line)+len(fragment) > limit {
			return "", errors.New("provider SSE line exceeds 1 MiB limit")
		}
		line = append(line, fragment...)
		if err == bufio.ErrBufferFull {
			continue
		}
		return string(line), err
	}
}

var errDone = errors.New("stream done")
