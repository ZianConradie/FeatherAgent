package desktop

import (
	"bytes"
	"image/png"
	"testing"
)

func TestEmbeddedApplicationIconIsValidPNG(t *testing.T) {
	config, err := png.DecodeConfig(bytes.NewReader(appIcon))
	if err != nil {
		t.Fatalf("decode embedded app icon: %v", err)
	}
	if config.Width < 32 || config.Height < 32 {
		t.Fatalf("embedded app icon dimensions=%dx%d, want at least 32x32", config.Width, config.Height)
	}
}
