//go:build linux && cgo

package computeruse

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"math"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/featheragent/featheragent/internal/computeruse/pipewire"
	"github.com/godbus/dbus/v5"
	keyring "github.com/zalando/go-keyring"
)

const (
	portalDesktopName    = "org.freedesktop.portal.Desktop"
	portalDesktopPath    = dbus.ObjectPath("/org/freedesktop/portal/desktop")
	portalRemote         = "org.freedesktop.portal.RemoteDesktop"
	portalScreenCast     = "org.freedesktop.portal.ScreenCast"
	portalRequest        = "org.freedesktop.portal.Request"
	portalSession        = "org.freedesktop.portal.Session"
	portalMonitor        = uint32(1)
	portalWindow         = uint32(2)
	portalKeyboard       = uint32(1)
	portalPointer        = uint32(2)
	maxPortalFrame       = 32 << 20
	portalKeyringEnabled = "persistent-consent-enabled"
	portalKeyringToken   = "remote-desktop-restore-token"
)

var portalKeyringService = "FeatherAgent Wayland Desktop Authorization"

var portalTokenID atomic.Uint64

type portalWayland struct {
	rootCtx context.Context
	stop    context.CancelFunc

	mu           sync.Mutex
	active       *portalDesktopSession
	restoreToken string
	stopped      bool
}

type portalDesktopSession struct {
	conn         *dbus.Conn
	path         dbus.ObjectPath
	streamID     uint32
	restoreToken string
	devices      uint32
	pipe         *pipewire.Stream
	format       pipewire.VideoFormat
	display      Display
	frames       chan struct{}
	done         chan struct{}
	closeOnce    sync.Once
	closed       atomic.Bool

	frameMu  sync.RWMutex
	frame    []byte
	frameErr error
}

type waylandPortalStream struct {
	nodeID   uint32
	serial   string
	position image.Point
	size     image.Point
}

func newNativeWaylandBackend() waylandBackend {
	ctx, cancel := context.WithCancel(context.Background())
	return &portalWayland{rootCtx: ctx, stop: cancel}
}

func (p *portalWayland) Capabilities(ctx context.Context) (Capabilities, error) {
	caps := Capabilities{Platform: "linux", Session: "wayland", EmergencyStop: true}
	if err := ctx.Err(); err != nil {
		return caps, err
	}
	screenshotOK, screenErr := portalHasInterface(ctx, "org.freedesktop.portal.Screenshot")
	sourceTypes, sourceErr := portalUintProperty(ctx, portalScreenCast, "AvailableSourceTypes")
	deviceTypes, deviceErr := portalUintProperty(ctx, portalRemote, "AvailableDeviceTypes")
	remoteVersion, remoteVersionErr := portalUintProperty(ctx, portalRemote, "version")
	pwOK := pipewire.IsAvailable()
	full := sourceErr == nil && deviceErr == nil && pwOK && sourceTypes&portalMonitor != 0 && deviceTypes&(portalKeyboard|portalPointer) != 0
	caps.Screenshot = screenshotOK || full
	caps.Mouse = full && deviceTypes&portalPointer != 0
	caps.Keyboard = full && deviceTypes&portalKeyboard != 0
	caps.SessionReuse = full
	caps.PersistentAuthorization = remoteDesktopSupportsPersistence(remoteVersion, remoteVersionErr) && securePortalStoreAvailable()
	caps.Supported = caps.Screenshot || caps.Mouse || caps.Keyboard
	p.mu.Lock()
	if p.active != nil && !p.active.closed.Load() {
		caps.Displays = []Display{p.active.display}
		caps.Mouse = caps.Mouse && p.active.devices&portalPointer != 0
		caps.Keyboard = caps.Keyboard && p.active.devices&portalKeyboard != 0
	}
	stopped := p.stopped
	p.mu.Unlock()
	if screenErr != nil {
		caps.Limitations = append(caps.Limitations, "screenshot portal capability unavailable: "+screenErr.Error())
	}
	if sourceErr != nil || deviceErr != nil || !pwOK || !full {
		why := "reusable ScreenCast/RemoteDesktop sessions are unavailable"
		if sourceErr != nil {
			why = "ScreenCast portal capability unavailable: " + sourceErr.Error()
		} else if deviceErr != nil {
			why = "RemoteDesktop portal capability unavailable: " + deviceErr.Error()
		} else if sourceTypes&portalMonitor == 0 {
			why = "compositor does not advertise monitor ScreenCast sources"
		} else if deviceTypes&(portalKeyboard|portalPointer) == 0 {
			why = "compositor does not advertise remote keyboard or pointer devices"
		} else if !pwOK {
			why = "PipeWire client library is unavailable"
		}
		caps.Limitations = append(caps.Limitations, why)
	}
	if remoteVersionErr != nil {
		caps.Limitations = append(caps.Limitations, "RemoteDesktop portal persistence capability unavailable: "+remoteVersionErr.Error())
	} else if remoteVersion < 2 {
		caps.Limitations = append(caps.Limitations, "RemoteDesktop portal does not support persistent authorization")
	} else if !securePortalStoreAvailable() {
		caps.Limitations = append(caps.Limitations, "OS credential store is unavailable, so persistent portal restore tokens cannot be saved securely")
	}
	if stopped {
		caps.Supported = false
		caps.Screenshot = false
		caps.Mouse = false
		caps.Keyboard = false
		caps.Limitations = append(caps.Limitations, "Wayland session was emergency-stopped and remains disabled for this runtime")
	}
	return caps, nil
}

func remoteDesktopSupportsPersistence(version uint32, err error) bool {
	return err == nil && version >= 2
}

func securePortalStoreAvailable() bool {
	_, err := keyring.Get(portalKeyringService, portalKeyringEnabled)
	return err == nil || errors.Is(err, keyring.ErrNotFound)
}

func persistentPortalAuthorizationEnabled() bool {
	value, err := keyring.Get(portalKeyringService, portalKeyringEnabled)
	return err == nil && value == "enabled"
}

func takePortalRestoreToken() (string, error) {
	token, err := keyring.Get(portalKeyringService, portalKeyringToken)
	if err != nil {
		return "", err
	}
	if err := keyring.Delete(portalKeyringService, portalKeyringToken); err != nil {
		return "", err
	}
	return token, nil
}

func savePortalRestoreToken(token string) error {
	if token == "" {
		return nil
	}
	return keyring.Set(portalKeyringService, portalKeyringToken, token)
}

func clearPortalPersistentAuthorization() error {
	var errs []error
	for _, name := range []string{portalKeyringEnabled, portalKeyringToken} {
		if err := keyring.Delete(portalKeyringService, name); err != nil && !errors.Is(err, keyring.ErrNotFound) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (p *portalWayland) Authorization(ctx context.Context) (AuthorizationState, error) {
	if err := ctx.Err(); err != nil {
		return AuthorizationState{}, err
	}
	version, versionErr := portalUintProperty(ctx, portalRemote, "version")
	state := AuthorizationState{Supported: remoteDesktopSupportsPersistence(version, versionErr), Revocable: true, OSRevocationRequired: true}
	if !state.Supported {
		state.Message = "This compositor does not expose RemoteDesktop v2 persistent authorization."
		return state, nil
	}
	enabled, err := keyring.Get(portalKeyringService, portalKeyringEnabled)
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		state.Message = "The OS credential store is unavailable. Persistent authorization remains disabled."
		return state, fmt.Errorf("read persistent authorization setting from OS credential store: %w", err)
	}
	state.Enabled = enabled == "enabled"
	_, tokenErr := keyring.Get(portalKeyringService, portalKeyringToken)
	state.TokenSaved = tokenErr == nil
	p.mu.Lock()
	state.Active = p.active != nil && !p.active.closed.Load()
	p.mu.Unlock()
	if state.Enabled {
		state.Message = "Persistent authorization is enabled. The OS portal still controls consent and may request it again if the grant is revoked or cannot be restored."
	} else {
		state.Message = "Persistent authorization is disabled. Use grant to request OS-managed persistence on the next portal session."
	}
	return state, nil
}

func (p *portalWayland) SetPersistentAuthorization(ctx context.Context, enabled bool) (AuthorizationState, error) {
	if err := ctx.Err(); err != nil {
		return AuthorizationState{}, err
	}
	version, versionErr := portalUintProperty(ctx, portalRemote, "version")
	if !remoteDesktopSupportsPersistence(version, versionErr) {
		return AuthorizationState{Supported: false, Revocable: true, OSRevocationRequired: true, Message: "This compositor does not expose RemoteDesktop v2 persistent authorization."}, nil
	}
	if enabled {
		if err := keyring.Set(portalKeyringService, portalKeyringEnabled, "enabled"); err != nil {
			return AuthorizationState{}, fmt.Errorf("save persistent authorization preference in OS credential store: %w", err)
		}
		p.mu.Lock()
		p.restoreToken = ""
		active := p.active
		p.active = nil
		p.mu.Unlock()
		if active != nil {
			if err := active.close(true); err != nil {
				return AuthorizationState{}, err
			}
		}
	} else {
		if err := clearPortalPersistentAuthorization(); err != nil {
			return AuthorizationState{}, fmt.Errorf("clear persistent authorization from OS credential store: %w", err)
		}
		p.mu.Lock()
		p.restoreToken = ""
		s := p.active
		p.active = nil
		p.mu.Unlock()
		if s != nil {
			if err := s.close(true); err != nil {
				return AuthorizationState{}, err
			}
		}
	}
	return p.Authorization(ctx)
}

func (p *portalWayland) Displays(ctx context.Context) ([]Display, error) {
	s, err := p.ensureSession(ctx)
	if err != nil {
		return nil, err
	}
	return []Display{s.display}, nil
}

func (p *portalWayland) Screenshot(ctx context.Context, id string) (Result, error) {
	ctx, done := p.operationContext(ctx)
	defer done()
	if !p.reusableAvailable(ctx) {
		if id != "" {
			return Result{}, errors.New("the Wayland Screenshot portal selects its own desktop target; omit display to continue")
		}
		img, err := portalScreenshot(ctx)
		if err != nil {
			return Result{}, err
		}
		data, err := encodeScreenshot(img)
		if err != nil {
			return Result{}, err
		}
		bounds := img.Bounds()
		sw, sh := scaledScreenshotDimensions(bounds.Dx(), bounds.Dy())
		return Result{OK: true, Action: "screenshot", Width: bounds.Dx(), Height: bounds.Dy(), ScreenshotWidth: sw, ScreenshotHeight: sh, DisplayBounds: image.Rect(0, 0, bounds.Dx(), bounds.Dy()), Screenshot: data, MIMEType: "image/jpeg"}, nil
	}
	s, err := p.ensureSession(ctx)
	if err != nil {
		return Result{}, err
	}
	if id != "" && id != s.display.ID {
		return Result{}, errors.New("unknown Wayland portal display")
	}
	frame, err := s.nextFrame(ctx)
	if err != nil {
		return Result{}, err
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	w, h := int(s.format.Width), int(s.format.Height)
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		src := frame[y*w*4 : (y+1)*w*4]
		dst := img.Pix[y*img.Stride : (y+1)*img.Stride]
		for x := 0; x < w; x++ {
			dst[x*4+0] = src[x*4+2]
			dst[x*4+1] = src[x*4+1]
			dst[x*4+2] = src[x*4+0]
			dst[x*4+3] = 0xff
		}
	}
	data, err := encodeScreenshot(img)
	if err != nil {
		return Result{}, err
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	sw, sh := scaledScreenshotDimensions(w, h)
	return Result{OK: true, Action: "screenshot", Width: s.display.Bounds.Dx(), Height: s.display.Bounds.Dy(), ScreenshotWidth: sw, ScreenshotHeight: sh, DisplayBounds: s.display.Bounds, Screenshot: data, MIMEType: "image/jpeg"}, nil
}

func (p *portalWayland) Act(ctx context.Context, a Action) (Result, error) {
	ctx, done := p.operationContext(ctx)
	defer done()
	s, err := p.ensureSession(ctx)
	if err != nil {
		return Result{}, err
	}
	needsPointer := a.Type == "move" || a.Type == "click" || a.Type == "scroll" || a.Type == "drag"
	needsKeyboard := a.Type == "type" || a.Type == "key"
	if needsPointer && s.devices&portalPointer == 0 {
		return Result{}, errors.New("Wayland portal did not grant pointer access")
	}
	if needsKeyboard && s.devices&portalKeyboard == 0 {
		return Result{}, errors.New("Wayland portal did not grant keyboard access")
	}
	move := func(x, y int) error {
		streamX, streamY, err := mapDesktopToPortalStream(s.display.Bounds, x, y)
		if err != nil {
			return err
		}
		return s.call(ctx, portalRemote+".NotifyPointerMotionAbsolute", map[string]dbus.Variant{}, s.streamID, streamX, streamY)
	}
	button := func(name string, state uint32) error {
		code, err := waylandButtonCode(name)
		if err != nil {
			return err
		}
		return s.call(ctx, portalRemote+".NotifyPointerButton", map[string]dbus.Variant{}, code, state)
	}
	key := func(sym uint32, state uint32) error {
		return s.call(ctx, portalRemote+".NotifyKeyboardKeysym", map[string]dbus.Variant{}, int32(sym), state)
	}
	switch a.Type {
	case "move":
		err = move(a.X, a.Y)
	case "click":
		code, codeErr := waylandButtonCode(a.Button)
		if codeErr != nil {
			return Result{}, codeErr
		}
		err = move(a.X, a.Y)
		clicks := a.Clicks
		if clicks == 0 {
			clicks = 1
		}
		for i := 0; i < clicks && err == nil; i++ {
			err = button(a.Button, 1)
			if err == nil {
				releaseCtx, cancel := context.WithTimeout(context.Background(), time.Second)
				err = s.call(releaseCtx, portalRemote+".NotifyPointerButton", map[string]dbus.Variant{}, code, uint32(0))
				cancel()
			}
		}
	case "drag":
		code, codeErr := waylandButtonCode(a.Button)
		if codeErr != nil {
			return Result{}, codeErr
		}
		err = move(a.X, a.Y)
		if err == nil {
			err = button(a.Button, 1)
		}
		pressed := err == nil
		if err == nil {
			err = move(a.ToX, a.ToY)
		}
		if pressed {
			releaseCtx, cancel := context.WithTimeout(context.Background(), time.Second)
			releaseErr := s.call(releaseCtx, portalRemote+".NotifyPointerButton", map[string]dbus.Variant{}, code, uint32(0))
			cancel()
			if err == nil {
				err = releaseErr
			}
		}
	case "scroll":
		err = move(a.X, a.Y)
		if err == nil && a.DeltaY != 0 {
			err = s.call(ctx, portalRemote+".NotifyPointerAxisDiscrete", map[string]dbus.Variant{}, uint32(0), int32(a.DeltaY))
		}
		if err == nil && a.DeltaX != 0 {
			err = s.call(ctx, portalRemote+".NotifyPointerAxisDiscrete", map[string]dbus.Variant{}, uint32(1), int32(a.DeltaX))
		}
	case "type":
		for _, r := range a.Text {
			sym, ok := unicodeKeysym(r)
			if !ok {
				err = fmt.Errorf("unsupported Wayland text character %q", r)
				break
			}
			err = key(sym, 1)
			releaseCtx, cancel := context.WithTimeout(context.Background(), time.Second)
			releaseErr := s.call(releaseCtx, portalRemote+".NotifyKeyboardKeysym", map[string]dbus.Variant{}, int32(sym), uint32(0))
			cancel()
			if err == nil {
				err = releaseErr
			}
			if err != nil {
				break
			}
		}
	case "key":
		keys := make([]uint32, 0, len(a.Keys))
		for _, name := range a.Keys {
			sym, ok := namedKeysym(name)
			if !ok {
				return Result{}, fmt.Errorf("unsupported Wayland key %q", name)
			}
			keys = append(keys, sym)
		}
		err = runKeySequence(ctx, keys,
			func(v uint32) error { return key(v, 1) },
			func(v uint32) error {
				releaseCtx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				return s.call(releaseCtx, portalRemote+".NotifyKeyboardKeysym", map[string]dbus.Variant{}, int32(v), uint32(0))
			})
	default:
		return Result{}, fmt.Errorf("unsupported Wayland action %q", a.Type)
	}
	if err != nil {
		return Result{}, err
	}
	return Result{OK: true, Action: a.Type, Message: "Wayland portal action completed"}, nil
}

func (p *portalWayland) operationContext(ctx context.Context) (context.Context, func()) {
	merged, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(p.rootCtx, cancel)
	return merged, func() {
		stop()
		cancel()
	}
}

func (p *portalWayland) Close() error {
	p.mu.Lock()
	s := p.active
	p.active = nil
	p.mu.Unlock()
	if s == nil {
		return nil
	}
	return s.close(true)
}

func (p *portalWayland) EmergencyStop() error {
	p.stop()
	p.mu.Lock()
	p.stopped = true
	p.restoreToken = ""
	s := p.active
	p.active = nil
	p.mu.Unlock()
	if s != nil {
		if err := s.close(true); err != nil {
			return err
		}
	}
	return nil
}

func (p *portalWayland) ensureSession(ctx context.Context) (*portalDesktopSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return nil, errors.New("Wayland computer-use session is stopped")
	}
	if p.active != nil && !p.active.closed.Load() {
		return p.active, nil
	}
	if !pipewire.IsAvailable() {
		return nil, errors.New("PipeWire client library is unavailable")
	}
	if !p.reusableAvailable(ctx) {
		return nil, errors.New("compositor does not advertise a reusable ScreenCast/RemoteDesktop session")
	}
	root, cancel := context.WithCancel(ctx)
	stopRoot := context.AfterFunc(p.rootCtx, cancel)
	defer func() { stopRoot(); cancel() }()
	restoreToken := p.restoreToken
	p.restoreToken = ""
	persistent := false
	if persistentPortalAuthorizationEnabled() {
		persistent = true
		// A previous session's token is single-use even when an in-memory copy
		// exists. Remove the credential-store copy before passing either copy to
		// the portal so a failed restore cannot leave a stale second token behind.
		if stored, tokenErr := takePortalRestoreToken(); tokenErr == nil {
			if restoreToken == "" {
				restoreToken = stored
			}
		}
	}
	started, err := p.startSession(root, restoreToken, persistent)
	if err != nil {
		return nil, err
	}
	p.restoreToken = started.restoreToken
	p.active = started
	return started, nil
}

func (p *portalWayland) reusableAvailable(ctx context.Context) bool {
	sourceTypes, sourceErr := portalUintProperty(ctx, portalScreenCast, "AvailableSourceTypes")
	deviceTypes, deviceErr := portalUintProperty(ctx, portalRemote, "AvailableDeviceTypes")
	return sourceErr == nil && deviceErr == nil && pipewire.IsAvailable() && sourceTypes&portalMonitor != 0 && deviceTypes&(portalKeyboard|portalPointer) != 0
}

func (p *portalWayland) startSession(ctx context.Context, restoreToken string, persistent bool) (*portalDesktopSession, error) {
	// The portal associates a Session with the D-Bus connection that created it.
	// Keep one connection for CreateSession, configuration, Start and the
	// PipeWire remote. Closing the connection after each request makes later
	// calls fail with Invalid session and also discards the session's Closed
	// signal subscription.
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, fmt.Errorf("connect to desktop portal: %w", err)
	}
	requestToken := func(prefix string) string { return fmt.Sprintf("featheragent_%s_%d", prefix, portalTokenID.Add(1)) }
	created, err := portalRequestCall(ctx, conn, portalRemote+".CreateSession", map[string]dbus.Variant{
		"handle_token":         dbus.MakeVariant(requestToken("create")),
		"session_handle_token": dbus.MakeVariant(requestToken("session")),
	})
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("create RemoteDesktop session: %w", err)
	}
	handle, ok := created["session_handle"].Value().(string)
	if !ok || !dbus.ObjectPath(handle).IsValid() {
		_ = conn.Close()
		return nil, errors.New("RemoteDesktop portal returned an invalid session handle")
	}
	path := dbus.ObjectPath(handle)
	opened := false
	defer func() {
		if !opened {
			closePortalSessionOnConn(conn, path)
			_ = conn.Close()
		}
	}()
	availableDevices, err := portalUintProperty(ctx, portalRemote, "AvailableDeviceTypes")
	if err != nil || availableDevices&(portalKeyboard|portalPointer) == 0 {
		return nil, errors.New("RemoteDesktop portal advertises no usable input devices")
	}
	selectDevices := map[string]dbus.Variant{
		"handle_token": dbus.MakeVariant(requestToken("devices")),
		"types":        dbus.MakeVariant(availableDevices & (portalKeyboard | portalPointer)),
	}
	if version, versionErr := portalUintProperty(ctx, portalRemote, "version"); versionErr == nil && version >= 2 {
		persistMode := uint32(0)
		if persistent {
			persistMode = 2
		}
		selectDevices["persist_mode"] = dbus.MakeVariant(persistMode)
	}
	if restoreToken != "" {
		selectDevices["restore_token"] = dbus.MakeVariant(restoreToken)
	}
	if _, err = portalRequestCall(ctx, conn, portalRemote+".SelectDevices", path, selectDevices); err != nil {
		return nil, fmt.Errorf("select RemoteDesktop devices: %w", err)
	}
	sources := map[string]dbus.Variant{
		"handle_token": dbus.MakeVariant(requestToken("sources")),
		"types":        dbus.MakeVariant(uint32(portalMonitor)),
		"multiple":     dbus.MakeVariant(false),
	}
	if cursorModes, cursorErr := portalUintProperty(ctx, portalScreenCast, "AvailableCursorModes"); cursorErr == nil {
		if cursorModes&2 != 0 {
			sources["cursor_mode"] = dbus.MakeVariant(uint32(2))
		} else if cursorModes&4 != 0 {
			sources["cursor_mode"] = dbus.MakeVariant(uint32(4))
		} else if cursorModes&1 != 0 {
			sources["cursor_mode"] = dbus.MakeVariant(uint32(1))
		}
	}
	if _, err = portalRequestCall(ctx, conn, portalScreenCast+".SelectSources", path, sources); err != nil {
		return nil, fmt.Errorf("select ScreenCast sources: %w", err)
	}
	started, err := portalRequestCall(ctx, conn, portalRemote+".Start", path, "", map[string]dbus.Variant{"handle_token": dbus.MakeVariant(requestToken("start"))})
	if err != nil {
		return nil, fmt.Errorf("start authorized Wayland desktop session: %w", err)
	}
	devices, ok := started["devices"].Value().(uint32)
	if !ok || devices&(portalPointer|portalKeyboard) == 0 {
		value, present := started["devices"]
		return nil, fmt.Errorf("Wayland portal did not grant pointer or keyboard access (devices_present=%t devices_type=%T devices_mask=0x%x)", present, value.Value(), devices)
	}
	restore, _ := started["restore_token"].Value().(string)
	if persistent && restore != "" {
		// Store the replacement token as soon as Start returns it. Later PipeWire
		// setup can fail independently, and the portal token is already single-use.
		if err := savePortalRestoreToken(restore); err != nil {
			return nil, fmt.Errorf("store portal restore token in OS credential store: %w", err)
		}
	}
	streams, ok := portalStreams(started["streams"].Value())
	if !ok || len(streams) != 1 {
		return nil, fmt.Errorf("Wayland portal returned %d usable screen streams, expected one", len(streams))
	}
	stream := streams[0]
	if stream.size.X <= 0 || stream.size.Y <= 0 {
		return nil, errors.New("Wayland portal returned invalid logical display size")
	}
	var fd int
	call := conn.Object(portalDesktopName, portalDesktopPath).CallWithContext(ctx, portalScreenCast+".OpenPipeWireRemote", 0, path, map[string]dbus.Variant{})
	if err = call.Store(&fd); err != nil {
		return nil, fmt.Errorf("open portal PipeWire remote: %w", err)
	}
	pw, err := pipewire.NewStreamTarget(fd, stream.nodeID, stream.serial, uint32(stream.size.X), uint32(stream.size.Y))
	_ = closeFD(fd)
	if err != nil {
		return nil, fmt.Errorf("connect to authorized PipeWire stream: %w", err)
	}
	pw.Start()
	type formatResult struct {
		format pipewire.VideoFormat
		err    error
	}
	formatCh := make(chan formatResult, 1)
	go func() {
		format, waitErr := pw.WaitFormat(5 * time.Second)
		formatCh <- formatResult{format: format, err: waitErr}
	}()
	var format pipewire.VideoFormat
	select {
	case <-ctx.Done():
		_ = pw.Close()
		return nil, ctx.Err()
	case result := <-formatCh:
		format, err = result.format, result.err
	}
	if err != nil {
		_ = pw.Close()
		return nil, fmt.Errorf("negotiate portal PipeWire stream: %w", err)
	}
	frameBytes := uint64(format.Width) * uint64(format.Height) * 4
	if format.Width == 0 || format.Height == 0 || frameBytes > maxPortalFrame {
		_ = pw.Close()
		return nil, fmt.Errorf("portal frame dimensions %dx%d exceed the %d-byte raw frame limit", format.Width, format.Height, maxPortalFrame)
	}
	s := &portalDesktopSession{
		conn: conn, path: path, streamID: stream.nodeID, pipe: pw, format: format, devices: devices,
		display: Display{ID: "wayland-portal-0", Bounds: image.Rect(int(stream.position.X), int(stream.position.Y), int(stream.position.X+stream.size.X), int(stream.position.Y+stream.size.Y)), Scale: float64(format.Width) / float64(stream.size.X), Primary: true},
		frames:  make(chan struct{}, 1), done: make(chan struct{}),
	}
	s.restoreToken = restore
	if err = s.watchClose(); err != nil {
		_ = pw.Close()
		return nil, err
	}
	go s.readFrames()
	opened = true
	return s, nil
}

func portalStreams(value any) ([]waylandPortalStream, bool) {
	var raw [][]any
	switch rows := value.(type) {
	case [][]any:
		raw = rows
	case []any:
		for _, row := range rows {
			if r, ok := row.([]any); ok {
				raw = append(raw, r)
			}
		}
	default:
		return nil, false
	}
	out := make([]waylandPortalStream, 0, len(raw))
	for _, row := range raw {
		if len(row) < 2 {
			continue
		}
		node, ok := row[0].(uint32)
		props, propsOK := row[1].(map[string]dbus.Variant)
		if !ok || !propsOK {
			continue
		}
		size, sizeOK := portalPoint(props["size"].Value())
		if !sizeOK {
			continue
		}
		position, _ := portalPoint(props["position"].Value())
		serial := ""
		if v, ok := props["pipewire-serial"].Value().(uint64); ok && v != 0 {
			serial = strconv.FormatUint(v, 10)
		}
		out = append(out, waylandPortalStream{nodeID: node, serial: serial, position: position, size: size})
	}
	return out, true
}

func mapDesktopToPortalStream(bounds image.Rectangle, x, y int) (float64, float64, error) {
	if bounds.Empty() || !image.Pt(x, y).In(bounds) {
		return 0, 0, errors.New("coordinates outside selected Wayland display")
	}
	return float64(x - bounds.Min.X), float64(y - bounds.Min.Y), nil
}

func portalPoint(v any) (image.Point, bool) {
	if pair, ok := v.([]int32); ok && len(pair) >= 2 {
		return image.Pt(int(pair[0]), int(pair[1])), true
	}
	if pair, ok := v.([2]int32); ok {
		return image.Pt(int(pair[0]), int(pair[1])), true
	}
	pair, ok := v.([]any)
	if !ok || len(pair) < 2 {
		return image.Point{}, false
	}
	x, okX := pair[0].(int32)
	y, okY := pair[1].(int32)
	return image.Pt(int(x), int(y)), okX && okY
}

func (s *portalDesktopSession) watchClose() error {
	signals := make(chan *dbus.Signal, 4)
	s.conn.Signal(signals)
	if err := s.conn.AddMatchSignal(dbus.WithMatchObjectPath(s.path), dbus.WithMatchInterface(portalSession), dbus.WithMatchMember("Closed")); err != nil {
		return err
	}
	go func() {
		select {
		case <-s.done:
		case sig := <-signals:
			if sig != nil && sig.Path == s.path {
				_ = s.close(false)
			}
		}
	}()
	return nil
}

func (s *portalDesktopSession) readFrames() {
	frameSize := int(s.format.Width * s.format.Height * 4)
	for {
		frame := make([]byte, frameSize)
		if _, err := io.ReadFull(s.pipe, frame); err != nil {
			s.frameMu.Lock()
			s.frameErr = err
			s.frameMu.Unlock()
			_ = s.close(false)
			return
		}
		s.frameMu.Lock()
		s.frame = frame
		s.frameErr = nil
		s.frameMu.Unlock()
		select {
		case s.frames <- struct{}{}:
		default:
		}
		select {
		case <-s.done:
			return
		default:
		}
	}
}

func (s *portalDesktopSession) nextFrame(ctx context.Context) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.closed.Load() {
		return nil, errors.New("Wayland portal session is closed or revoked")
	}
	s.frameMu.RLock()
	if s.frame != nil {
		frame := append([]byte(nil), s.frame...)
		s.frameMu.RUnlock()
		if s.closed.Load() {
			return nil, errors.New("Wayland portal session is closed or revoked")
		}
		return frame, nil
	}
	if s.frameErr != nil {
		err := s.frameErr
		s.frameMu.RUnlock()
		return nil, err
	}
	s.frameMu.RUnlock()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.done:
		return nil, errors.New("Wayland portal session closed")
	case <-s.frames:
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s.frameMu.RLock()
		defer s.frameMu.RUnlock()
		if s.frameErr != nil {
			return nil, s.frameErr
		}
		if s.frame == nil {
			return nil, errors.New("PipeWire stream closed before delivering a frame")
		}
		frame := append([]byte(nil), s.frame...)
		if s.closed.Load() {
			return nil, errors.New("Wayland portal session is closed or revoked")
		}
		return frame, nil
	}
}

func (s *portalDesktopSession) call(ctx context.Context, method string, options map[string]dbus.Variant, args ...any) error {
	if s.closed.Load() {
		return errors.New("Wayland portal session is closed or revoked")
	}
	all := make([]any, 0, len(args)+2)
	all = append(all, s.path, options)
	all = append(all, args...)
	return s.conn.Object(portalDesktopName, portalDesktopPath).CallWithContext(ctx, method, 0, all...).Err
}

func (s *portalDesktopSession) close(closePortal bool) error {
	var result error
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		close(s.done)
		if s.pipe != nil {
			result = errors.Join(result, s.pipe.Close())
		}
		if closePortal && s.conn != nil {
			closeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
			result = errors.Join(result, s.conn.Object(portalDesktopName, s.path).CallWithContext(closeCtx, "org.freedesktop.portal.Session.Close", 0).Err)
			cancel()
		}
		if s.conn != nil {
			result = errors.Join(result, s.conn.Close())
		}
	})
	return result
}

func portalRequestCall(ctx context.Context, conn *dbus.Conn, method string, args ...any) (map[string]dbus.Variant, error) {
	signals := make(chan *dbus.Signal, 4)
	conn.Signal(signals)
	defer conn.RemoveSignal(signals)
	match := []dbus.MatchOption{dbus.WithMatchInterface(portalRequest), dbus.WithMatchMember("Response")}
	if err := conn.AddMatchSignal(match...); err != nil {
		return nil, err
	}
	defer conn.RemoveMatchSignal(match...)
	var request dbus.ObjectPath
	if err := conn.Object(portalDesktopName, portalDesktopPath).CallWithContext(ctx, method, 0, args...).Store(&request); err != nil {
		return nil, fmt.Errorf("invoke %s: %w", method, err)
	}
	for {
		select {
		case <-ctx.Done():
			closeCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			_ = conn.Object(portalDesktopName, request).CallWithContext(closeCtx, "org.freedesktop.portal.Request.Close", 0).Err
			cancel()
			return nil, ctx.Err()
		case sig := <-signals:
			if sig == nil || sig.Path != request || len(sig.Body) < 2 {
				continue
			}
			code, ok := sig.Body[0].(uint32)
			if !ok {
				return nil, errors.New("invalid desktop portal response")
			}
			if code != 0 {
				return nil, fmt.Errorf("desktop portal request denied or cancelled (response %d)", code)
			}
			results, ok := sig.Body[1].(map[string]dbus.Variant)
			if !ok {
				return nil, errors.New("desktop portal returned malformed results")
			}
			return results, nil
		}
	}
}

func portalHasInterface(ctx context.Context, name string) (bool, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return false, err
	}
	defer conn.Close()
	var xml string
	if err := conn.Object(portalDesktopName, portalDesktopPath).CallWithContext(ctx, "org.freedesktop.DBus.Introspectable.Introspect", 0).Store(&xml); err != nil {
		return false, err
	}
	return strings.Contains(xml, name), nil
}

func portalUintProperty(ctx context.Context, iface, property string) (uint32, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	var v dbus.Variant
	if err := conn.Object(portalDesktopName, portalDesktopPath).CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0, iface, property).Store(&v); err != nil {
		return 0, err
	}
	u, ok := v.Value().(uint32)
	if !ok {
		return 0, fmt.Errorf("portal property %s has unexpected type %T", property, v.Value())
	}
	return u, nil
}

func closePortalSessionOnConn(conn *dbus.Conn, path dbus.ObjectPath) {
	if conn == nil || path == "" || !path.IsValid() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	_ = conn.Object(portalDesktopName, path).CallWithContext(ctx, "org.freedesktop.portal.Session.Close", 0).Err
	cancel()
}

func closeFD(fd int) error {
	return syscall.Close(fd)
}

func waylandButtonCode(name string) (int32, error) {
	switch name {
	case "", "left":
		return 272, nil
	case "right":
		return 273, nil
	case "middle":
		return 274, nil
	default:
		return 0, fmt.Errorf("unsupported pointer button %q", name)
	}
}

func unicodeKeysym(r rune) (uint32, bool) {
	if r <= 0 || r > math.MaxInt32 {
		return 0, false
	}
	if r <= 0xff {
		return uint32(r), true
	}
	return 0x01000000 | uint32(r), true
}

func namedKeysym(name string) (uint32, bool) {
	name = normalizeKeyName(name)
	if len(name) == 1 {
		return uint32(name[0]), true
	}
	keys := map[string]uint32{
		"escape": 0xff1b, "esc": 0xff1b, "enter": 0xff0d, "return": 0xff0d,
		"tab": 0xff09, "space": 0x20, "backspace": 0xff08, "delete": 0xffff,
		"left": 0xff51, "up": 0xff52, "right": 0xff53, "down": 0xff54,
		"home": 0xff50, "end": 0xff57, "pageup": 0xff55, "pagedown": 0xff56,
		"shift": 0xffe1, "rightshift": 0xffe2, "ctrl": 0xffe3, "rightctrl": 0xffe4,
		"alt": 0xffe9, "rightalt": 0xffea, "super": 0xffeb, "rightsuper": 0xffec,
		"insert": 0xff63, "capslock": 0xffe5, "minus": 0x2d, "equal": 0x3d, "bracketleft": 0x5b, "bracketright": 0x5d,
		"semicolon": 0x3b, "apostrophe": 0x27, "grave": 0x60, "backslash": 0x5c, "comma": 0x2c, "period": 0x2e, "slash": 0x2f,
	}
	for i := 1; i <= 12; i++ {
		if name == fmt.Sprintf("f%d", i) {
			return uint32(0xffbd + i), true
		}
	}
	sym, ok := keys[name]
	return sym, ok
}
