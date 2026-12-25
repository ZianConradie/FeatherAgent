package computeruse

import (
	"bytes"
	"image"
	"image/jpeg"
)

const MaxScreenshotWidth = 1280
const MaxScreenshotHeight = 900

func encodeScreenshot(src image.Image) ([]byte, error) {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil, ErrUnsupported
	}
	ow, oh := scaledScreenshotDimensions(w, h)
	dst := image.NewRGBA(image.Rect(0, 0, ow, oh))
	for y := 0; y < oh; y++ {
		for x := 0; x < ow; x++ {
			sx := b.Min.X + x*w/ow
			sy := b.Min.Y + y*h/oh
			r, g, bl, a := src.At(sx, sy).RGBA()
			off := y*dst.Stride + x*4
			dst.Pix[off], dst.Pix[off+1], dst.Pix[off+2], dst.Pix[off+3] = byte(r>>8), byte(g>>8), byte(bl>>8), byte(a>>8)
		}
	}
	var out bytes.Buffer
	err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 78})
	if err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func scaledScreenshotDimensions(w, h int) (int, int) {
	scale := 1.0
	if w > MaxScreenshotWidth {
		scale = float64(MaxScreenshotWidth) / float64(w)
	}
	if h > MaxScreenshotHeight && float64(MaxScreenshotHeight)/float64(h) < scale {
		scale = float64(MaxScreenshotHeight) / float64(h)
	}
	ow, oh := int(float64(w)*scale), int(float64(h)*scale)
	if ow < 1 {
		ow = 1
	}
	if oh < 1 {
		oh = 1
	}
	return ow, oh
}
