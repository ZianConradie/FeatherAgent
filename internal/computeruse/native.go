package computeruse

import (
	"context"
	"errors"
	"fmt"
	"image"
	"runtime"
	"sync"

	"github.com/kbinani/screenshot"
)

type Native struct {
	wayland   waylandBackend
	lifecycle *nativeLifecycle
}

var nativeOperationGate = make(chan struct{}, 1)
var nativeGateInit sync.Once

func acquireNative(ctx context.Context) (func(), error) {
	nativeGateInit.Do(func() { nativeOperationGate <- struct{}{} })
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-nativeOperationGate:
		return func() { nativeOperationGate <- struct{}{} }, nil
	}
}

func NewNative() Backend {
	return Native{wayland: newNativeWaylandBackend(), lifecycle: newNativeLifecycle()}
}
func (n Native) Close() error {
	n.lifecycle.stop()
	if n.wayland != nil {
		return n.wayland.Close()
	}
	return nil
}
func (n Native) EmergencyStop() error {
	n.lifecycle.stop()
	if emergency, ok := n.wayland.(EmergencyStopBackend); ok {
		return emergency.EmergencyStop()
	}
	return n.Close()
}

// Authorization forwards persistent-consent management from the replaceable
// native platform backend while keeping it inside this runtime's cancellation
// and emergency-stop lifecycle.
func (n Native) Authorization(ctx context.Context) (AuthorizationState, error) {
	ctx, done, err := n.lifecycle.operationContext(ctx)
	if err != nil {
		return AuthorizationState{Revocable: true, Message: err.Error()}, err
	}
	defer done()
	if err := ctx.Err(); err != nil {
		return AuthorizationState{}, err
	}
	backend, ok := n.wayland.(PersistentAuthorizationBackend)
	if !ok {
		return AuthorizationState{Revocable: true, Message: "persistent desktop authorization management is unsupported on this backend"}, nil
	}
	return backend.Authorization(ctx)
}

// SetPersistentAuthorization requests OS-managed persistence through the
// native backend. It never creates or accepts compositor consent on its own.
func (n Native) SetPersistentAuthorization(ctx context.Context, enabled bool) (AuthorizationState, error) {
	ctx, done, err := n.lifecycle.operationContext(ctx)
	if err != nil {
		return AuthorizationState{Revocable: true, Message: err.Error()}, err
	}
	defer done()
	if err := ctx.Err(); err != nil {
		return AuthorizationState{}, err
	}
	backend, ok := n.wayland.(PersistentAuthorizationBackend)
	if !ok {
		return AuthorizationState{Revocable: true, Message: "persistent desktop authorization management is unsupported on this backend"}, nil
	}
	return backend.SetPersistentAuthorization(ctx, enabled)
}

func (n Native) Displays(ctx context.Context) ([]Display, error) {
	ctx, done, err := n.lifecycle.operationContext(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := nativeSessionError(); err != nil {
		return nil, err
	}
	if runtime.GOOS == "linux" && getenv("WAYLAND_DISPLAY") != "" {
		if n.wayland != nil {
			return n.wayland.Displays(ctx)
		}
		return nil, errors.New("Wayland display enumeration is compositor-controlled; screenshot capture is available through the consent portal")
	}
	if runtime.GOOS == "linux" && getenv("DISPLAY") == "" {
		return nil, errors.New("no graphical display is available")
	}
	if runtime.GOOS == "linux" {
		return linuxDisplays(ctx)
	}
	count := screenshot.NumActiveDisplays()
	if count < 1 {
		return nil, errors.New("operating system reported no active displays")
	}
	displays := make([]Display, 0, count)
	for i := 0; i < count; i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		bounds := screenshot.GetDisplayBounds(i)
		if bounds.Empty() {
			continue
		}
		displays = append(displays, Display{ID: fmt.Sprintf("display-%d", i), Bounds: bounds, Scale: 1, Primary: i == 0})
	}
	if len(displays) == 0 {
		return nil, errors.New("operating system reported no usable display bounds")
	}
	return displays, nil
}

func (n Native) Capabilities(ctx context.Context) (Capabilities, error) {
	if n.lifecycle != nil && n.lifecycle.stopped.Load() {
		return Capabilities{Platform: runtime.GOOS, Session: sessionType(), Limitations: []string{"computer-use backend is emergency-stopped for this runtime"}, EmergencyStop: true}, nil
	}
	ctx, done, err := n.lifecycle.operationContext(ctx)
	if err != nil {
		return Capabilities{Platform: runtime.GOOS, Session: sessionType(), Limitations: []string{err.Error()}, EmergencyStop: true}, nil
	}
	defer done()
	if runtime.GOOS == "linux" && getenv("WAYLAND_DISPLAY") != "" && n.wayland != nil {
		return n.wayland.Capabilities(ctx)
	}
	platform := runtime.GOOS
	session := "native"
	caps := Capabilities{Platform: platform, Session: session}
	if platform == "linux" {
		session = sessionType()
		caps.Session = session
		if session == "headless" {
			caps.Limitations = []string{"no graphical session is available"}
			return caps, nil
		}
	}
	displays, err := n.Displays(ctx)
	if err != nil {
		caps.Limitations = []string{err.Error()}
		if platform == "linux" && session == "wayland" {
			available, portalErr := portalScreenshotAvailable(ctx)
			caps.Screenshot = available
			caps.Supported = available
			if portalErr != nil {
				caps.Limitations = append(caps.Limitations, "desktop screenshot portal unavailable: "+portalErr.Error())
			} else {
				caps.Limitations = append(caps.Limitations, "capture requires desktop portal consent; display enumeration and input are compositor-controlled")
			}
		}
		return caps, nil
	}
	caps.Displays = displays
	caps.Screenshot = true
	var inputReason string
	caps.Mouse, caps.Keyboard, inputReason = nativeInputCapabilities(ctx)
	caps.Supported = caps.Screenshot || caps.Mouse || caps.Keyboard
	if inputReason != "" {
		caps.Limitations = append(caps.Limitations, inputReason)
	}
	if platform == "linux" && session == "wayland" {
		caps.Screenshot = true
		caps.Supported = true
		caps.Limitations = append(caps.Limitations, "capture requires desktop portal consent; compositor RemoteDesktop input portal is not implemented")
	}
	if platform == "darwin" {
		caps.Limitations = append(caps.Limitations, "macOS may require Screen Recording permission for capture")
	}
	return caps, nil
}

func (n Native) Screenshot(ctx context.Context, id string) (Result, error) {
	ctx, done, err := n.lifecycle.operationContext(ctx)
	if err != nil {
		return Result{}, err
	}
	defer done()
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	release, err := acquireNative(ctx)
	if err != nil {
		return Result{}, err
	}
	defer release()
	if runtime.GOOS == "linux" && getenv("WAYLAND_DISPLAY") != "" {
		if n.wayland != nil {
			return n.wayland.Screenshot(ctx, id)
		}
		if id != "" {
			return Result{}, errors.New("Wayland portal capture targets the user-selected desktop; omit display to continue")
		}
		img, err := portalScreenshot(ctx)
		if err != nil {
			return Result{}, err
		}
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		data, err := encodeScreenshot(img)
		if err != nil {
			return Result{}, err
		}
		bounds := img.Bounds()
		imageWidth, imageHeight := scaledScreenshotDimensions(bounds.Dx(), bounds.Dy())
		displayBounds := image.Rect(0, 0, bounds.Dx(), bounds.Dy())
		return Result{OK: true, Action: "screenshot", Width: bounds.Dx(), Height: bounds.Dy(), ScreenshotWidth: imageWidth, ScreenshotHeight: imageHeight, DisplayBounds: displayBounds, Screenshot: data, MIMEType: "image/jpeg"}, nil
	}
	displays, err := n.Displays(ctx)
	if err != nil {
		return Result{}, err
	}
	var d *Display
	for i := range displays {
		if displays[i].ID == id || (id == "" && displays[i].Primary) {
			d = &displays[i]
			break
		}
	}
	if d == nil {
		return Result{}, errors.New("unknown display")
	}
	img, err := screenshot.CaptureRect(d.Bounds)
	if err != nil {
		return Result{}, fmt.Errorf("desktop capture failed; check native screen recording/portal permissions: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	data, err := encodeScreenshot(img)
	if err != nil {
		return Result{}, err
	}
	imageWidth, imageHeight := scaledScreenshotDimensions(img.Bounds().Dx(), img.Bounds().Dy())
	return Result{OK: true, Action: "screenshot", Width: img.Bounds().Dx(), Height: img.Bounds().Dy(), ScreenshotWidth: imageWidth, ScreenshotHeight: imageHeight, DisplayBounds: d.Bounds, Screenshot: data, MIMEType: "image/jpeg"}, nil
}
