package pipewire

import (
	"sync"
	"sync/atomic"
	"time"
)

// firstFrameGrace is how long WaitFormat waits for the first frame to fix
// the output size. Producers send one right after negotiating; windows that
// only send on damage fall back to the latest format.
var firstFrameGrace = time.Second

// negotiated is one format the producer agreed to. It is published as a whole
// so readers never mix fields from two negotiations.
type negotiated struct {
	width, height  uint32
	fpsNum, fpsDen uint32
	swapRB         bool // RGBx/RGBA: swap to the BGRA order Read yields
}

type outputSize struct {
	width, height uint32
}

// formatState tracks negotiation on the PipeWire loop thread and lets
// capture wait for it. The output size is fixed once, at the first frame or
// when WaitFormat gives up waiting for one, whichever comes first; later
// formats (a resized window) only change the source that is cropped or padded.
type formatState struct {
	src atomic.Pointer[negotiated]
	out atomic.Pointer[outputSize]
	err atomic.Pointer[error]

	pinMu     sync.Mutex
	pinned    chan struct{}
	ready     chan struct{} // closed on first format, on error and on close
	readyOnce sync.Once
	done      chan struct{} // closed on error and on close
	doneOnce  sync.Once
}

func newFormatState() *formatState {
	return &formatState{
		pinned: make(chan struct{}),
		ready:  make(chan struct{}),
		done:   make(chan struct{}),
	}
}

func (f *formatState) set(n negotiated) {
	if n.width == 0 || n.height == 0 {
		return
	}
	f.src.Store(&n)
	f.readyOnce.Do(func() { close(f.ready) })
}

func (f *formatState) fail(err error) {
	f.err.CompareAndSwap(nil, &err)
	f.close()
}

func (f *formatState) close() {
	f.readyOnce.Do(func() { close(f.ready) })
	f.doneOnce.Do(func() { close(f.done) })
}

// pin fixes the output size to the latest format, once, and returns the
// fixed size. It returns nil while no format is known.
func (f *formatState) pin() *outputSize {
	n := f.src.Load()
	if n == nil {
		return f.out.Load()
	}
	return f.pinSize(n.width, n.height)
}

// pinSize fixes the output size to width x height unless it is already fixed,
// and returns the fixed size.
func (f *formatState) pinSize(width, height uint32) *outputSize {
	if o := f.out.Load(); o != nil {
		return o
	}
	f.pinMu.Lock()
	defer f.pinMu.Unlock()
	if o := f.out.Load(); o != nil {
		return o
	}
	o := &outputSize{width: width, height: height}
	f.out.Store(o)
	close(f.pinned)
	return o
}

// wait blocks until a format is negotiated, then up to firstFrameGrace (within
// timeout) for the first frame, and returns the pinned format. A zero format
// with a nil error means nothing was negotiated in time.
func (f *formatState) wait(timeout time.Duration) (VideoFormat, error) {
	deadline := time.Now().Add(timeout)
	select {
	case <-f.ready:
	case <-time.After(timeout):
	}
	if err := f.err.Load(); err != nil {
		return VideoFormat{}, *err
	}
	if f.src.Load() == nil {
		return VideoFormat{}, nil
	}

	if grace := min(firstFrameGrace, time.Until(deadline)); grace > 0 {
		select {
		case <-f.pinned:
		case <-f.done:
		case <-time.After(grace):
		}
	}
	// The stream may have failed or been closed after negotiating.
	if err := f.err.Load(); err != nil {
		return VideoFormat{}, *err
	}
	select {
	case <-f.done:
		return VideoFormat{}, nil
	default:
	}
	o := f.pin()
	return VideoFormat{Width: o.width, Height: o.height, FrameRate: f.frameRate()}, nil
}

// frameRate rounds the latest negotiated rate up to whole frames per second.
func (f *formatState) frameRate() uint32 {
	n := f.src.Load()
	if n == nil || n.fpsDen == 0 {
		return 0
	}
	fps := n.fpsNum / n.fpsDen
	if n.fpsNum%n.fpsDen != 0 {
		fps++
	}
	return fps
}
