package computeruse

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
)

func TestEncodeScreenshotBoundsAndJPEG(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 2000, 1000))
	for y := 0; y < 1000; y += 40 {
		for x := 0; x < 2000; x += 40 {
			src.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), A: 255})
		}
	}
	data, err := encodeScreenshot(src)
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	bounds := img.Bounds()
	if bounds.Dx() > MaxScreenshotWidth || bounds.Dy() > MaxScreenshotHeight {
		t.Fatalf("encoded screenshot size %v exceeds limit", bounds)
	}
	if bounds.Dx() != 1280 || bounds.Dy() != 640 {
		t.Fatalf("scaled bounds %v", bounds)
	}
}

func TestScaledScreenshotDimensionsPreserveAspectRatio(t *testing.T) {
	for _, test := range []struct {
		name         string
		w, h         int
		wantW, wantH int
	}{
		{name: "within limit", w: 640, h: 480, wantW: 640, wantH: 480},
		{name: "width limited", w: 2000, h: 1000, wantW: 1280, wantH: 640},
		{name: "height limited", w: 1000, h: 2000, wantW: 450, wantH: 900},
	} {
		t.Run(test.name, func(t *testing.T) {
			w, h := scaledScreenshotDimensions(test.w, test.h)
			if w != test.wantW || h != test.wantH {
				t.Fatalf("scaled dimensions=%dx%d, want %dx%d", w, h, test.wantW, test.wantH)
			}
		})
	}
}

func BenchmarkEncodeScreenshot(b *testing.B) {
	src := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	for y := 0; y < 1080; y += 8 {
		for x := 0; x < 1920; x += 8 {
			src.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: uint8(x * y), A: 255})
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := encodeScreenshot(src); err != nil {
			b.Fatal(err)
		}
	}
}
