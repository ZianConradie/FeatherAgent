package integration

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/computeruse"
	openai "github.com/featheragent/featheragent/internal/providers/openai"
	"github.com/featheragent/featheragent/internal/tools"
)

func TestComputerUseScreenshotReachesProviderFollowupAsImage(t *testing.T) {
	synthetic := image.NewRGBA(image.Rect(0, 0, 32, 24))
	for y := 0; y < synthetic.Bounds().Dy(); y++ {
		for x := 0; x < synthetic.Bounds().Dx(); x++ {
			synthetic.Set(x, y, color.RGBA{R: uint8(x * 8), G: uint8(y * 10), B: 80, A: 255})
		}
	}
	var screenshotBuffer bytes.Buffer
	if err := jpeg.Encode(&screenshotBuffer, synthetic, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	screenshot := screenshotBuffer.Bytes()
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode provider request: %v", err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if requestCount == 1 {
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"shot-1\",\"type\":\"function\",\"function\":{\"name\":\"computer_use\",\"arguments\":\"{\\\"action\\\":\\\"screenshot\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n")
		} else {
			found := false
			for _, message := range body.Messages {
				parts, ok := message.Content.([]any)
				if !ok {
					continue
				}
				for _, item := range parts {
					part, ok := item.(map[string]any)
					if !ok || part["type"] != "image_url" {
						continue
					}
					imageURL, _ := part["image_url"].(map[string]any)
					url, _ := imageURL["url"].(string)
					want := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(screenshot)
					if message.Role == "user" && url == want {
						found = true
					}
				}
			}
			if !found {
				t.Errorf("screenshot image missing from provider follow-up request: %+v", body.Messages)
			}
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"I can see the synthetic screenshot.\"},\"finish_reason\":null}]}\n\n")
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		}
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	backend := &computeruse.Mock{
		DisplaysList: []computeruse.Display{{ID: "main", Bounds: image.Rect(0, 0, 32, 24), Primary: true}},
		Image:        screenshot,
	}
	registry, err := agent.NewRegistry(&tools.ComputerUseTool{Backend: backend})
	if err != nil {
		t.Fatal(err)
	}
	runtime := agent.Runtime{
		Provider: &openai.Client{Endpoint: server.URL, HTTP: server.Client()},
		Registry: registry,
		Model:    "multimodal-fixture",
	}
	events, result := runtime.Run(context.Background(), "Inspect the synthetic display")
	for range events {
	}
	if got := <-result; got.Err != nil || got.Text != "I can see the synthetic screenshot." {
		t.Fatalf("runtime result=%+v", got)
	}
	if requestCount != 2 {
		t.Fatalf("provider requests=%d, want screenshot call and multimodal follow-up", requestCount)
	}
}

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
