package scripted

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
)

// Interactive scenario prompts. Any other prompt runs the normal slow status
// scenario, which streams text slowly and executes real harmless tools over
// several rounds, including a simulated MCP integration loaded during the turn.
const (
	PromptStatusRun      = "run status scenario"
	PromptTransientError = "simulate transient provider error"
	PromptCancellation   = "simulate cancellation"
	PromptFailure        = "simulate provider failure"
	PromptQueuedFollowup = "queued follow-up"
)

// ScenarioHelp describes the prompts available in the interactive status
// scenario.
const ScenarioHelp = `Status-flash scenario prompts:
  run status scenario                slow streaming + real tool rounds + MCP status refresh
  simulate transient provider error  partial stream, retry/recovery, then completion
  simulate cancellation              slow stream until you cancel (Esc twice or /cancel)
  simulate provider failure          terminal provider error with actionable status
While a turn streams, you can send another prompt to queue it and trigger a
normal gateway snapshot/MCP status refresh. After cancellation or failure use
/queue resume before the next prompt. /mcp shows the refreshed integration
status when you explicitly ask for it.`

// StatusOptions configures the slow-streaming status scenario.
type StatusOptions struct {
	// ChunkDelay is the delay between streamed text chunks. The zero value is
	// multiple seconds across a full turn (300ms per chunk); tests may shorten
	// it while keeping chunked streaming behavior.
	ChunkDelay time.Duration
}

// StatusResponder returns the configurable prompt-driven scripted provider used
// by the isolated status-flash harness scenario and its regression tests.
func StatusResponder(opts StatusOptions) RespondFunc {
	delay := opts.ChunkDelay
	if delay <= 0 {
		delay = 300 * time.Millisecond
	}
	return func(call Call) Round {
		prompt := lastUserPrompt(call.Request.Messages)
		lower := strings.ToLower(prompt)
		switch {
		case strings.Contains(lower, "cancel"):
			return cancellationRound(delay)
		case strings.Contains(lower, "transient"):
			return transientErrorRound(call, delay)
		case strings.Contains(lower, "fail"):
			return failureRound(delay)
		default:
			return statusRound(call, delay)
		}
	}
}

func lastUserPrompt(messages []agent.Message) string {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "user" {
			return messages[i].Content
		}
	}
	return ""
}

func cancellationRound(delay time.Duration) Round {
	return Round{
		Chunks: []string{
			"Streaming the cancellation scenario slowly. ",
			"Waiting for cancellation before finishing. ",
		},
		Delay:         delay,
		WaitForCancel: true,
	}
}

func transientErrorRound(call Call, delay time.Duration) Round {
	if call.Attempt <= 1 {
		return Round{
			Chunks: []string{
				"Streaming before the transient provider error. ",
				"The provider connection drops here. ",
			},
			Delay:     delay,
			Err:       ErrTransientProvider,
			Retryable: true,
		}
	}
	return Round{
		Chunks: []string{
			"Recovered after the transient provider error. ",
			"The provider retry succeeded and the turn completed. ",
		},
		Delay: delay,
	}
}

func failureRound(delay time.Duration) Round {
	return Round{
		Chunks: []string{
			"Streaming before the simulated provider failure. ",
			"The simulated provider rejects the request now. ",
		},
		Delay: delay,
		Err:   ErrProviderFailure,
	}
}

func statusRound(call Call, delay time.Duration) Round {
	turn := call.Turn
	if turn < 1 {
		turn = 1
	}
	switch {
	case call.ToolResults == 0:
		return Round{
			Chunks: []string{
				"Starting the slow status scenario. ",
				"Streaming text chunk by chunk. ",
				"Preparing real harmless tool calls. ",
				"No paid provider is contacted. ",
				"Tool round one begins next. ",
			},
			Delay: delay,
			ToolCalls: []agent.ToolCall{
				toolCall(fmt.Sprintf("call-%d-echo-a", turn), "echo", map[string]any{"message": fmt.Sprintf("echo one turn %d", turn)}),
				toolCall(fmt.Sprintf("call-%d-echo-b", turn), "echo", map[string]any{"message": fmt.Sprintf("echo two turn %d", turn)}),
				toolCall(fmt.Sprintf("call-%d-read-notes", turn), "read_file", map[string]any{"path": "notes.txt"}),
			},
		}
	case call.ToolResults == 3:
		return Round{
			Chunks: []string{
				"First tool round completed. ",
				"Writing a temporary file and loading the status MCP integration. ",
			},
			Delay: delay,
			ToolCalls: []agent.ToolCall{
				toolCall(fmt.Sprintf("call-%d-write-note", turn), "write_file", map[string]any{
					"path":    fmt.Sprintf("tool-note-%d.txt", turn),
					"content": "written by the isolated scripted status harness\n",
				}),
				toolCall(fmt.Sprintf("call-%d-load-mcp", turn), "load_tool", map[string]any{"name": "statusdemo"}),
			},
		}
	case call.ToolResults == 5:
		return Round{
			Chunks: []string{
				"File and MCP load completed. ",
				"Reading the written file and invoking the real MCP tool. ",
			},
			Delay: delay,
			ToolCalls: []agent.ToolCall{
				toolCall(fmt.Sprintf("call-%d-read-note", turn), "read_file", map[string]any{"path": fmt.Sprintf("tool-note-%d.txt", turn)}),
				toolCall(fmt.Sprintf("call-%d-mcp-echo", turn), "mcp__statusdemo__echo", map[string]any{"message": fmt.Sprintf("mcp echo turn %d", turn)}),
			},
		}
	default:
		return Round{
			Chunks: []string{
				"All real tool rounds completed. ",
				"Status remained stable during streaming. ",
				"MCP status refreshed without an unsolicited overlay. ",
				"Chat history stayed intact. ",
				fmt.Sprintf("Status scenario turn %d complete.", turn),
			},
			Delay: delay,
		}
	}
}

func toolCall(id, name string, args map[string]any) agent.ToolCall {
	data, err := json.Marshal(args)
	if err != nil {
		data = []byte(`{}`)
	}
	return agent.ToolCall{ID: id, Name: name, Arguments: data}
}
