package gateway

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
)

type gatewayImageTool struct{ image agent.ImageContent }

func (gatewayImageTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{Name: "computer_use", Parameters: json.RawMessage(`{"type":"object"}`)}
}
func (gatewayImageTool) Execute(context.Context, json.RawMessage) (string, error) {
	return `{"ok":true}`, nil
}
func (t gatewayImageTool) ExecuteWithImage(context.Context, json.RawMessage) (string, *agent.ImageContent, error) {
	image := t.image
	return `{"ok":true,"width":32,"height":24}`, &image, nil
}

type gatewayImageProvider struct {
	mu       sync.Mutex
	requests []agent.Request
}

func (p *gatewayImageProvider) Stream(_ context.Context, request agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.mu.Lock()
	p.requests = append(p.requests, request)
	round := len(p.requests) - 1
	p.mu.Unlock()
	out := make(chan agent.StreamEvent, 4)
	errs := make(chan error, 1)
	if round == 0 {
		out <- agent.StreamEvent{ToolCall: &agent.ToolCall{ID: "shot-1", Name: "computer_use", Arguments: json.RawMessage(`{"action":"screenshot"}`)}}
		out <- agent.StreamEvent{Finish: true}
	} else {
		out <- agent.StreamEvent{TextDelta: "desktop inspected"}
		out <- agent.StreamEvent{Finish: true}
	}
	close(out)
	close(errs)
	return out, errs
}

func TestGatewaySnapshotsEventsAndReplayOmitTurnLocalImages(t *testing.T) {
	g, dir := testGateway(t)
	session, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	imageData := []byte("GATEWAY_UNIQUE_SCREENSHOT_BYTES_4b2d8e11")
	imageB64 := base64.StdEncoding.EncodeToString(imageData)
	provider := &gatewayImageProvider{}
	registry, err := agent.NewRegistry(gatewayImageTool{image: agent.ImageContent{MIMEType: "image/jpeg", Data: imageData}})
	if err != nil {
		t.Fatal(err)
	}
	session.Agent.Provider = provider
	session.Agent.Registry = registry
	session.Agent.Model = "test"

	handle, err := g.Start(context.Background(), session.Session.ID, "take a screenshot", nil)
	if err != nil {
		t.Fatal(err)
	}
	var live []agent.Event
	for event := range handle.Events {
		live = append(live, event)
	}
	result := <-handle.Result
	if result.Err != nil || result.Text != "desktop inspected" {
		t.Fatalf("result=%+v", result)
	}
	// The screenshot did reach the gateway runtime's provider follow-up.
	provider.mu.Lock()
	if len(provider.requests) != 2 {
		provider.mu.Unlock()
		t.Fatalf("provider requests=%d, want 2", len(provider.requests))
	}
	followUp := provider.requests[1]
	provider.mu.Unlock()
	foundImage := false
	for _, message := range followUp.Messages {
		for _, image := range message.Images {
			if string(image.Data) == string(imageData) {
				foundImage = true
			}
		}
	}
	if !foundImage {
		t.Fatal("gateway runtime provider follow-up did not receive the screenshot")
	}

	if len(live) == 0 {
		t.Fatal("gateway emitted no live events")
	}
	liveJSON, err := json.Marshal(live)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(liveJSON), imageB64) || strings.Contains(string(liveJSON), string(imageData)) {
		t.Fatalf("live gateway events leaked screenshot bytes: %s", liveJSON)
	}
	for _, event := range live {
		for _, message := range event.Messages {
			if len(message.Images) != 0 {
				t.Fatalf("published event retained images: %+v", event)
			}
		}
	}

	subscription, err := g.Subscribe(session.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer subscription.Close()
	snapshotJSON, err := json.Marshal(subscription.Snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(snapshotJSON), imageB64) || strings.Contains(string(snapshotJSON), string(imageData)) {
		t.Fatalf("gateway snapshot leaked screenshot bytes: %s", snapshotJSON)
	}
	for _, message := range subscription.Snapshot.Messages {
		if len(message.Images) != 0 {
			t.Fatalf("completed gateway snapshot retained images: %+v", message)
		}
	}
	for _, message := range session.AgentHistorySnapshot() {
		if len(message.Images) != 0 {
			t.Fatalf("completed session history retained images: %+v", message)
		}
	}

	replaySub, err := g.Subscribe(session.Session.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer replaySub.Close()
	if replaySub.RecoveryRequired || len(replaySub.Replay) == 0 {
		t.Fatalf("replay recovery=%v events=%d", replaySub.RecoveryRequired, len(replaySub.Replay))
	}
	replayJSON, err := json.Marshal(replaySub.Replay)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(replayJSON), imageB64) || strings.Contains(string(replayJSON), string(imageData)) {
		t.Fatalf("gateway replay leaked screenshot bytes: %s", replayJSON)
	}
	for _, event := range replaySub.Replay {
		for _, message := range event.Event.Messages {
			if len(message.Images) != 0 {
				t.Fatalf("replayed event retained images: %+v", event.Event)
			}
		}
	}
}
