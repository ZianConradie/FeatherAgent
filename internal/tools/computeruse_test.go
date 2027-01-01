package tools

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/computeruse"
	"image"
	"strings"
	"testing"
)

func fixtureComputerTool() (*ComputerUseTool, *computeruse.Mock) {
	m := &computeruse.Mock{DisplaysList: []computeruse.Display{{ID: "main", Bounds: image.Rect(0, 0, 100, 80), Scale: 1, Primary: true}}}
	return &ComputerUseTool{Backend: m}, m
}
func TestComputerUseValidatesBoundsAndCancellation(t *testing.T) {
	tool, m := fixtureComputerTool()
	_, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"click","coordinate_space":"desktop","x":100,"y":20}`))
	if err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("bounds error=%v", err)
	}
	_, err = tool.Execute(context.Background(), json.RawMessage(`{"action":"click","coordinate_space":"desktop","x":10,"y":20}`))
	if err != nil || len(m.Actions) != 1 {
		t.Fatalf("click err=%v actions=%d", err, len(m.Actions))
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = tool.Execute(ctx, json.RawMessage(`{"action":"click","coordinate_space":"desktop","x":10,"y":20}`))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel error=%v", err)
	}
}
func TestComputerScreenshotDeliveredAsEphemeralImage(t *testing.T) {
	tool, m := fixtureComputerTool()
	m.Image = []byte{0xff, 0xd8, 0xff, 0xd9}
	text, imageContent, err := tool.ExecuteWithImage(context.Background(), json.RawMessage(`{"action":"screenshot"}`))
	if err != nil || imageContent == nil || imageContent.MIMEType != "image/jpeg" || string(imageContent.Data) != string(m.Image) || !strings.Contains(text, "screenshot_width") || !strings.Contains(text, "display_bounds") {
		t.Fatalf("text=%q image=%+v err=%v", text, imageContent, err)
	}
	encoded, _ := json.Marshal(agent.Message{Role: "user", Content: "screen", Images: []agent.ImageContent{*imageContent}})
	if strings.Contains(string(encoded), "/9j/") {
		t.Fatal("screenshot bytes were serialized into history")
	}
}
func TestComputerUseCapabilitiesAndFailure(t *testing.T) {
	tool, m := fixtureComputerTool()
	out, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"displays"}`))
	if err != nil || !strings.Contains(out, "main") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	m.Fail = errors.New("offline")
	_, err = tool.Execute(context.Background(), json.RawMessage(`{"action":"click","coordinate_space":"desktop","x":5,"y":5}`))
	if err == nil || err.Error() != "offline" {
		t.Fatalf("backend failure=%v", err)
	}
}

func TestComputerUseBoundsTypedTextSize(t *testing.T) {
	tool, mock := fixtureComputerTool()
	maxText, err := json.Marshal(map[string]any{"action": "type", "text": strings.Repeat("x", maxComputerUseTextBytes)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Execute(context.Background(), maxText); err != nil || len(mock.Actions) != 1 {
		t.Fatalf("max-size text err=%v actions=%d", err, len(mock.Actions))
	}
	largeText, err := json.Marshal(map[string]any{"action": "type", "text": strings.Repeat("x", maxComputerUseTextBytes+1)})
	if err != nil {
		t.Fatal(err)
	}
	_, err = tool.Execute(context.Background(), largeText)
	if err == nil || !strings.Contains(err.Error(), "512 bytes") {
		t.Fatalf("oversized text error=%v", err)
	}
	if len(mock.Actions) != 1 {
		t.Fatalf("oversized text changed action count: %d", len(mock.Actions))
	}
	if _, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"type","text":"short fixture marker"}`)); err != nil || len(mock.Actions) != 2 {
		t.Fatalf("short text err=%v actions=%d", err, len(mock.Actions))
	}
}

func TestComputerUseStopTerminatesBackend(t *testing.T) {
	tool, mock := fixtureComputerTool()
	result, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"stop"}`))
	if err != nil || !strings.Contains(result, `"action":"stop"`) || mock.CloseCount != 1 {
		t.Fatalf("result=%q close_count=%d err=%v", result, mock.CloseCount, err)
	}
}

func TestComputerUseSchemaDocumentsKeyboardNames(t *testing.T) {
	spec := (&ComputerUseTool{}).Spec()
	var schema map[string]any
	if err := json.Unmarshal(spec.Parameters, &schema); err != nil {
		t.Fatal(err)
	}
	properties := schema["properties"].(map[string]any)
	keys := properties["keys"].(map[string]any)
	text := properties["text"].(map[string]any)
	if text["maxLength"] != float64(maxComputerUseTextBytes) {
		t.Fatalf("text schema maxLength=%v, want %d", text["maxLength"], maxComputerUseTextBytes)
	}
	description := keys["description"].(string)
	for _, required := range []string{"CTRL/CONTROL", "SUPER/META/CMD/WIN", "F1-F12", "[CTRL,A]", "punctuation names"} {
		if !strings.Contains(description, required) {
			t.Errorf("keyboard schema missing %q", required)
		}
	}
}

type persistentComputerMock struct {
	*computeruse.Mock
	state computeruse.AuthorizationState
}

func (m *persistentComputerMock) Authorization(context.Context) (computeruse.AuthorizationState, error) {
	return m.state, nil
}
func (m *persistentComputerMock) SetPersistentAuthorization(_ context.Context, enabled bool) (computeruse.AuthorizationState, error) {
	m.state.Enabled = enabled
	m.state.TokenSaved = false
	return m.state, nil
}

func TestComputerUseAuthorizationControlIsRegisteredAndScoped(t *testing.T) {
	base := &computeruse.Mock{DisplaysList: []computeruse.Display{{ID: "main", Bounds: image.Rect(0, 0, 100, 80), Scale: 1, Primary: true}}}
	backend := &persistentComputerMock{Mock: base, state: computeruse.AuthorizationState{Supported: true, Revocable: true}}
	tool := &ComputerUseTool{Backend: backend}
	if _, imageContent, err := tool.ExecuteWithImage(context.Background(), json.RawMessage(`{"action":"authorization","authorization":"grant"}`)); err != nil || imageContent != nil || !backend.state.Enabled {
		t.Fatalf("grant state=%+v image=%v err=%v", backend.state, imageContent, err)
	}
	status, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"authorization","authorization":"status"}`))
	if err != nil || !strings.Contains(status, `"enabled":true`) {
		t.Fatalf("status=%q err=%v", status, err)
	}
	if _, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"authorization","authorization":"revoke"}`)); err != nil || backend.state.Enabled {
		t.Fatalf("revoke state=%+v err=%v", backend.state, err)
	}
}
