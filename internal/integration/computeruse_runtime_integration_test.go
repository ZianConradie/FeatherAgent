package integration

import (
	"context"
	"encoding/json"
	"image"
	"reflect"
	"strings"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/computeruse"
	"github.com/featheragent/featheragent/internal/tools"
)

// computerUseScriptedProvider supplies the same raw JSON shape returned by a
// model and records that production runtime registration advertises the tool.
type computerUseScriptedProvider struct {
	calls    []agent.ToolCall
	requests int
	sawTool  bool
}

func (p *computerUseScriptedProvider) Stream(_ context.Context, request agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out := make(chan agent.StreamEvent, len(p.calls)+2)
	errs := make(chan error, 1)
	if p.requests == 0 {
		for _, spec := range request.Tools {
			if spec.Name == "computer_use" {
				p.sawTool = strings.Contains(string(spec.Parameters), "SUPER/META/CMD/WIN") && strings.Contains(string(spec.Parameters), "CTRL/CONTROL")
			}
		}
		for i := range p.calls {
			call := p.calls[i]
			out <- agent.StreamEvent{ToolCall: &call}
		}
		out <- agent.StreamEvent{Finish: true}
	} else {
		out <- agent.StreamEvent{TextDelta: "keyboard calls complete"}
		out <- agent.StreamEvent{Finish: true}
	}
	p.requests++
	close(out)
	close(errs)
	return out, errs
}

func TestComputerUseRuntimeRoutesModelKeyboardArgsThroughRegisteredTool(t *testing.T) {
	root := t.TempDir()
	backend := &computeruse.Mock{DisplaysList: []computeruse.Display{{ID: "main", Bounds: image.Rect(0, 0, 800, 600), Primary: true}}}
	registry, err := agent.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if err := tools.RegisterMilestone7(registry, tools.Milestone7Tools{WorkDir: root, ComputerUse: backend}); err != nil {
		t.Fatal(err)
	}
	calls := []agent.ToolCall{
		{ID: "super", Name: "computer_use", Arguments: json.RawMessage(`{"action":"key","keys":["SUPER"]}`)},
		{ID: "meta", Name: "computer_use", Arguments: json.RawMessage(`{"action":"key","keys":["META"]}`)},
		{ID: "ctrl", Name: "computer_use", Arguments: json.RawMessage(`{"action":"key","keys":["CTRL"]}`)},
		{ID: "alt", Name: "computer_use", Arguments: json.RawMessage(`{"action":"key","keys":["ALT"]}`)},
		{ID: "shortcut", Name: "computer_use", Arguments: json.RawMessage(`{"action":"key","keys":["CTRL","A"]}`)},
		{ID: "typing", Name: "computer_use", Arguments: json.RawMessage(`{"action":"type","text":"A harmless poem line"}`)},
	}
	provider := &computerUseScriptedProvider{calls: calls}
	runtime := agent.Runtime{Provider: provider, Registry: registry, Model: "scripted-computer-use"}
	events, result := runtime.Run(context.Background(), "Use the authorized fixture editor")
	for range events {
	}
	if got := <-result; got.Err != nil || got.Text != "keyboard calls complete" {
		t.Fatalf("runtime result=%+v", got)
	}
	if !provider.sawTool {
		t.Fatal("provider request did not advertise the registered keyboard aliases")
	}
	want := []computeruse.Action{
		{Type: "key", Keys: []string{"SUPER"}},
		{Type: "key", Keys: []string{"META"}},
		{Type: "key", Keys: []string{"CTRL"}},
		{Type: "key", Keys: []string{"ALT"}},
		{Type: "key", Keys: []string{"CTRL", "A"}},
		{Type: "type", Text: "A harmless poem line"},
	}
	if !reflect.DeepEqual(backend.Actions, want) {
		t.Fatalf("registered computer_use received actions %#v, want %#v", backend.Actions, want)
	}
}
