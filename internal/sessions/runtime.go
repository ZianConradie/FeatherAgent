package sessions

import (
	"context"
	"fmt"

	"github.com/featheragent/featheragent/internal/agent"
)

type Runtime struct {
	Agent   agent.Runtime
	Store   *Store
	Session Metadata
}

func Resume(store *Store, id string, runtime agent.Runtime) (*Runtime, error) {
	session, err := store.Load(id)
	if err != nil {
		return nil, err
	}
	runtime.History = session.Messages
	return &Runtime{Agent: runtime, Store: store, Session: session.Metadata}, nil
}

func (r *Runtime) Run(ctx context.Context, input string) (<-chan agent.Event, <-chan agent.Result) {
	return r.RunWithSteering(ctx, input, nil)
}

func (r *Runtime) RunWithSteering(ctx context.Context, input string, steering <-chan string) (<-chan agent.Event, <-chan agent.Result) {
	out := make(chan agent.Event, 1)
	results := make(chan agent.Result, 1)
	go func() {
		defer close(out)
		defer close(results)
		if r.Store == nil {
			r.finish(out, results, "", fmt.Errorf("session store is required"))
			return
		}
		saved, err := r.Store.Load(r.Session.ID)
		if err != nil {
			r.finish(out, results, "", fmt.Errorf("load session history: %w", err))
			return
		}
		runtime := r.Agent
		runtime.History = saved.Messages
		if err := r.Store.Append(r.Session.ID, Record{Type: "user_message", Content: input}); err != nil {
			r.finish(out, results, "", fmt.Errorf("persist user message: %w", err))
			return
		}
		runCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		events, result := runtime.RunWithSteering(runCtx, input, steering)
		var persistErr error
		for event := range events {
			if persistErr == nil {
				persistErr = r.persist(event)
				if persistErr != nil {
					cancel()
				}
			}
			select {
			case out <- event:
			case <-ctx.Done():
			}
		}
		got := <-result
		if persistErr != nil {
			r.finish(out, results, got.Text, fmt.Errorf("persist session event: %w", persistErr))
			return
		}
		if got.Err != nil {
			results <- got
			return
		}
		if err := r.Store.Append(r.Session.ID, Record{Type: "turn_completed"}); err != nil {
			got.Err = fmt.Errorf("persist turn completion: %w", err)
		}
		results <- got
	}()
	return out, results
}

// AskSideQuestion runs a tool-free request over a copied conversation snapshot.
func (r *Runtime) AskSideQuestion(ctx context.Context, snapshot []agent.Message, question string) (<-chan agent.StreamEvent, <-chan error) {
	messages := append([]agent.Message(nil), snapshot...)
	messages = append(messages, agent.Message{Role: "user", Content: question})
	return r.Agent.Provider.Stream(ctx, agent.Request{Model: r.Agent.Model, Effort: r.Agent.Effort, Messages: messages})
}

func (r *Runtime) persist(event agent.Event) error {
	record := Record{}
	switch event.Type {
	case agent.EventTextDelta:
		record.Type, record.Content = "assistant_delta", event.Text
	case agent.EventToolCalls:
		record.Type, record.Calls = "tool_calls", event.Calls
		record.Content = event.Text
	case agent.EventToolStarted:
		record.Type, record.Call, record.ToolName = "tool_started", event.Call, event.ToolName
	case agent.EventToolCompleted, agent.EventToolFailed:
		record.Type, record.Call, record.ToolName, record.Output = "tool_result", event.Call, event.ToolName, event.Output
		if event.Call != nil {
			record.ToolCallID = event.Call.ID
		}
		if event.Err != nil {
			record.Error = event.Err.Error()
			record.Output = "tool error: " + record.Error
		}
	case agent.EventSteerAdded:
		record.Type, record.Content = "steering_message", event.Text
	case agent.EventPermissionAsked, agent.EventPermissionDone:
		return nil
	case agent.EventContextSnapshot, agent.EventCompleted:
		return nil
	case agent.EventCancelled:
		record.Type = "turn_cancelled"
	case agent.EventFailed:
		record.Type, record.Error = "turn_failed", errorString(event.Err)
	default:
		return nil
	}
	return r.Store.Append(r.Session.ID, record)
}

func (r *Runtime) finish(out chan<- agent.Event, results chan<- agent.Result, text string, err error) {
	select {
	case out <- agent.Event{Type: agent.EventFailed, Err: err}:
	default:
	}
	results <- agent.Result{Text: text, Err: err}
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
