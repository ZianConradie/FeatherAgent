package pipewire

// bytesPerPixel is the size of the BGRx/BGRA/RGBx/RGBA pixels negotiated with
// PipeWire.
const bytesPerPixel = 4

// VideoFormat is the video format negotiated with the PipeWire producer.
type VideoFormat struct {
	Width     uint32
	Height    uint32
	FrameRate uint32
}

// packFrame copies a srcW x srcH frame whose rows are stride bytes apart into
// dst, a tightly packed dstW x dstH BGRA frame. PipeWire may pad rows, and a
// shared window may be resized mid-stream while the encoder keeps its first
// size, so the source is cropped or padded with black to fit. stride 0 means
// rows are packed; negative (bottom-up) strides are not supported. swapRB
// converts RGBx/RGBA sources to BGRA. Returns false if the frame is unusable.
func packFrame(dst []byte, dstW, dstH int, src []byte, srcW, srcH, stride int, swapRB bool) bool {
	if stride == 0 {
		stride = srcW * bytesPerPixel
	}
	if srcW <= 0 || srcH <= 0 || stride < srcW*bytesPerPixel || len(dst) < dstW*dstH*bytesPerPixel {
		return false
	}

	rows := min(srcH, dstH)
	rowBytes := min(srcW, dstW) * bytesPerPixel
	if len(src) < (rows-1)*stride+rowBytes {
		return false
	}

	dstStride := dstW * bytesPerPixel
	for y := range dstH {
		row := dst[y*dstStride : (y+1)*dstStride]
		n := 0
		if y < rows {
			n = copy(row[:rowBytes], src[y*stride:])
			if swapRB {
				for i := 0; i < n; i += bytesPerPixel {
					row[i], row[i+2] = row[i+2], row[i]
				}
			}
		}
		clear(row[n:])
	}
	return true
}
