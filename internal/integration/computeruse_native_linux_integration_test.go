//go:build linux

package integration

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/computeruse"
	openai "github.com/featheragent/featheragent/internal/providers/openai"
	"github.com/featheragent/featheragent/internal/tools"
)

// TestNativeLinuxScreenshotFullPathReachesProvider exercises the real X11
// capture backend behind ComputerUseTool and the agent runtime. It uses an
// isolated Xvfb display with one solid-green window and verifies that the
// provider follow-up receives the captured JPEG data URL.
func TestNativeLinuxScreenshotFullPathReachesProvider(t *testing.T) {
	xvfb, err := exec.LookPath("Xvfb")
	if err != nil {
		t.Skip("Xvfb is not installed; native X11 full-path test skipped")
	}
	cmd := exec.Command(xvfb, "-displayfd", "1", "-screen", "0", "800x600x24", "-nolisten", "tcp", "-noreset")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	displayLine := make(chan string, 1)
	go func() { line, _ := bufio.NewReader(stdout).ReadString('\n'); displayLine <- line }()
	var line string
	select {
	case line = <-displayLine:
	case <-time.After(15 * time.Second):
		t.Fatal("Xvfb did not allocate a display")
	}
	displayNumber, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatalf("Xvfb display number: %q: %v", line, err)
	}
	t.Setenv("DISPLAY", fmt.Sprintf(":%d", displayNumber))
	t.Setenv("XDG_SESSION_TYPE", "x11")
	t.Setenv("WAYLAND_DISPLAY", "")

	conn, err := xgb.NewConn()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	screen := xproto.Setup(conn).DefaultScreen(conn)
	window, err := xproto.NewWindowId(conn)
	if err != nil {
		t.Fatal(err)
	}
	if err = xproto.CreateWindowChecked(conn, screen.RootDepth, window, screen.Root, 20, 20, 80, 80, 0, xproto.WindowClassInputOutput, screen.RootVisual,
		xproto.CwBackPixel|xproto.CwEventMask, []uint32{0x0000ff00, xproto.EventMaskStructureNotify}).Check(); err != nil {
		t.Fatal(err)
	}
	defer xproto.DestroyWindow(conn, window)
	if err = xproto.MapWindowChecked(conn, window).Check(); err != nil {
		t.Fatal(err)
	}
	conn.Sync()

	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count := requests.Add(1)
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
		if count == 1 {
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"shot-native\",\"type\":\"function\",\"function\":{\"name\":\"computer_use\",\"arguments\":\"{\\\"action\\\":\\\"screenshot\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n")
		} else {
			foundImage := false
			foundToolText := false
			for _, message := range body.Messages {
				if message.Role == "tool" {
					if content, ok := message.Content.(string); ok && strings.Contains(content, `"action":"screenshot"`) && strings.Contains(content, `"screenshot_width":800`) {
						foundToolText = true
					}
				}
				parts, ok := message.Content.([]any)
				if !ok || message.Role != "user" {
					continue
				}
				for _, item := range parts {
					part, ok := item.(map[string]any)
					if !ok || part["type"] != "image_url" {
						continue
					}
					imageURL, _ := part["image_url"].(map[string]any)
					url, _ := imageURL["url"].(string)
					const prefix = "data:image/jpeg;base64,"
					if !strings.HasPrefix(url, prefix) {
						continue
					}
					raw, decodeErr := base64.StdEncoding.DecodeString(strings.TrimPrefix(url, prefix))
					if decodeErr != nil {
						t.Errorf("decode screenshot data URL: %v", decodeErr)
						continue
					}
					decoded, decodeErr := jpeg.Decode(bytes.NewReader(raw))
					if decodeErr != nil {
						t.Errorf("decode captured screenshot JPEG: %v", decodeErr)
						continue
					}
					if decoded.Bounds().Dx() != 800 || decoded.Bounds().Dy() != 600 {
						t.Errorf("captured screenshot bounds=%v, want 800x600", decoded.Bounds())
						continue
					}
					r16, g16, b16, _ := decoded.At(40, 40).RGBA()
					if g16>>8 < 150 || r16>>8 > 100 || b16>>8 > 100 {
						t.Errorf("captured controlled window pixel = (%d,%d,%d), expected green", r16>>8, g16>>8, b16>>8)
						continue
					}
					foundImage = true
				}
			}
			if !foundImage {
				t.Errorf("native X11 screenshot missing from provider follow-up request: %+v", body.Messages)
			}
			if !foundToolText {
				t.Errorf("computer_use screenshot tool result text missing from provider follow-up request: %+v", body.Messages)
			}
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"I can see the native X11 screenshot.\"},\"finish_reason\":null}]}\n\n")
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		}
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	backend := computeruse.Native{}
	registry, err := agent.NewRegistry(&tools.ComputerUseTool{Backend: backend})
	if err != nil {
		t.Fatal(err)
	}
	runtime := agent.Runtime{
		Provider: &openai.Client{Endpoint: server.URL, HTTP: server.Client()},
		Registry: registry,
		Model:    "multimodal-fixture",
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	events, result := runtime.Run(ctx, "Inspect the synthetic X11 display")
	for range events {
	}
	if got := <-result; got.Err != nil || got.Text != "I can see the native X11 screenshot." {
		t.Fatalf("runtime result=%+v", got)
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("provider requests=%d, want screenshot call and multimodal follow-up", got)
	}
}
