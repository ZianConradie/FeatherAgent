//go:build windows

package openai

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/config"
)

// TestLiveVisualFixture exercises the configured provider with synthetic image
// content. It sends no desktop screenshots and requires explicit opt-in.
func TestLiveVisualFixture(t *testing.T) {
	if os.Getenv("FEATHER_LIVE_VISION_TEST") != "1" {
		t.Skip("requires live provider authorization")
	}
	if err := config.LoadCredentials(); err != nil {
		t.Fatal("credential loading failed")
	}
	cfg, err := config.Load(t.TempDir())
	if err != nil {
		t.Fatal("configuration loading failed")
	}
	_, profile, ok := cfg.ProfileForRole("main")
	if !ok {
		t.Fatal("main profile unavailable")
	}
	name, provider, ok := cfg.ProviderFor(profile)
	if !ok {
		t.Fatal("provider unavailable")
	}
	key, err := cfg.Credential(name)
	if err != nil {
		t.Fatal("provider credential unavailable")
	}
	client := Client{Endpoint: provider.ChatCompletionsURL(), APIKey: key}
	img := image.NewRGBA(image.Rect(0, 0, 640, 320))
	for y := 0; y < 320; y++ {
		for x := 0; x < 640; x++ {
			c := color.RGBA{R: 240, G: 30, B: 30, A: 255}
			if x >= 320 {
				c = color.RGBA{R: 20, G: 220, B: 40, A: 255}
			}
			img.SetRGBA(x, y, c)
		}
	}
	var data bytes.Buffer
	if err := png.Encode(&data, img); err != nil {
		t.Fatal("fixture encoding failed")
	}
	for trial := 0; trial < 3; trial++ {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		events, errs := client.Stream(ctx, agent.Request{Model: profile.Model, Effort: profile.Effort, Messages: []agent.Message{{Role: "user", Content: "Name the colors of the left and right halves in order.", Images: []agent.ImageContent{{MIMEType: "image/png", Data: data.Bytes()}}}}})
		var response strings.Builder
		for event := range events {
			response.WriteString(event.TextDelta)
		}
		err := <-errs
		cancel()
		if err != nil {
			t.Errorf("trial %d: provider request failed", trial+1)
			continue
		}
		answer := strings.ToLower(response.String())
		red, green := strings.Index(answer, "red"), strings.Index(answer, "green")
		if red < 0 || green < red {
			t.Errorf("trial %d: incorrect color order", trial+1)
		} else {
			t.Logf("trial %d: correct color order", trial+1)
		}
	}
}
