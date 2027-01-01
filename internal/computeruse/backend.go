// Package computeruse defines the replaceable desktop-control boundary.
package computeruse

import (
	"context"
	"errors"
	"image"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
)

type Display struct {
	ID      string          `json:"id"`
	Bounds  image.Rectangle `json:"bounds"`
	Scale   float64         `json:"scale"`
	Primary bool            `json:"primary"`
}
type Capabilities struct {
	Platform      string `json:"platform"`
	Session       string `json:"session"`
	Supported     bool   `json:"supported"`
	Screenshot    bool   `json:"screenshot"`
	WindowCapture bool   `json:"window_capture"`
	Mouse         bool   `json:"mouse"`
	Keyboard      bool   `json:"keyboard"`
	SessionReuse  bool   `json:"session_reuse,omitempty"`
	// PersistentAuthorization reports backend support for requesting a
	// persistent grant. The operating system or compositor still decides
	// whether to grant it.
	PersistentAuthorization bool      `json:"persistent_authorization,omitempty"`
	EmergencyStop           bool      `json:"emergency_stop,omitempty"`
	Displays                []Display `json:"displays,omitempty"`
	Limitations             []string  `json:"limitations,omitempty"`
}
type Action struct {
	Type    string   `json:"type"`
	Display string   `json:"display,omitempty"`
	X       int      `json:"x,omitempty"`
	Y       int      `json:"y,omitempty"`
	ToX     int      `json:"to_x,omitempty"`
	ToY     int      `json:"to_y,omitempty"`
	Button  string   `json:"button,omitempty"`
	Clicks  int      `json:"clicks,omitempty"`
	DeltaX  int      `json:"delta_x,omitempty"`
	DeltaY  int      `json:"delta_y,omitempty"`
	Text    string   `json:"text,omitempty"`
	Keys    []string `json:"keys,omitempty"`
}
type Result struct {
	InputContext     *InputContext   `json:"input_context,omitempty"`
	OK               bool            `json:"ok"`
	Action           string          `json:"action"`
	Message          string          `json:"message,omitempty"`
	Width            int             `json:"width,omitempty"`
	Height           int             `json:"height,omitempty"`
	ScreenshotWidth  int             `json:"screenshot_width,omitempty"`
	ScreenshotHeight int             `json:"screenshot_height,omitempty"`
	DisplayBounds    image.Rectangle `json:"display_bounds,omitempty"`
	Screenshot       []byte          `json:"-"`
	MIMEType         string          `json:"mime_type,omitempty"`
}
type Backend interface {
	Capabilities(context.Context) (Capabilities, error)
	Displays(context.Context) ([]Display, error)
	Screenshot(context.Context, string) (Result, error)
	Act(context.Context, Action) (Result, error)
	Close() error
}

// PersistentAuthorizationBackend exposes OS-managed persistent consent without
// weakening FeatherAgent's per-action permission checks. Implementations must
// store restore credentials only in an OS credential store.
type PersistentAuthorizationBackend interface {
	Authorization(context.Context) (AuthorizationState, error)
	SetPersistentAuthorization(context.Context, bool) (AuthorizationState, error)
}

type EmergencyStopBackend interface{ EmergencyStop() error }

type AuthorizationState struct {
	Supported            bool   `json:"supported"`
	Enabled              bool   `json:"enabled"`
	TokenSaved           bool   `json:"token_saved"`
	Active               bool   `json:"active"`
	Revocable            bool   `json:"revocable"`
	OSRevocationRequired bool   `json:"os_revocation_required,omitempty"`
	Message              string `json:"message,omitempty"`
}

type nativeLifecycle struct {
	ctx            context.Context
	cancel         context.CancelFunc
	stopped        atomic.Bool
	inputTarget    atomic.Uintptr
	inputTargetPID atomic.Uint32
}

func newNativeLifecycle() *nativeLifecycle {
	ctx, cancel := context.WithCancel(context.Background())
	return &nativeLifecycle{ctx: ctx, cancel: cancel}
}

func (l *nativeLifecycle) stop() {
	if l != nil && l.stopped.CompareAndSwap(false, true) {
		l.cancel()
	}
}

func (l *nativeLifecycle) operationContext(parent context.Context) (context.Context, func(), error) {
	if l == nil {
		return parent, func() {}, nil
	}
	if l.stopped.Load() {
		return nil, nil, errors.New("computer-use backend is emergency-stopped for this runtime")
	}
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(l.ctx, cancel)
	if err := ctx.Err(); err != nil {
		stop()
		cancel()
		return nil, nil, errors.New("computer-use backend is emergency-stopped for this runtime")
	}
	return ctx, func() {
		stop()
		cancel()
	}, nil
}

var ErrUnsupported = errors.New("computer use is unsupported in this environment")

// normalizeKeyName makes model-facing key names case- and separator-insensitive.
// The canonical names intentionally describe physical keys, not produced text.
func normalizeKeyName(name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	n = strings.NewReplacer("-", "", "_", "", " ", "").Replace(n)
	switch n {
	case "esc":
		return "escape"
	case "return":
		return "enter"
	case "spacebar":
		return "space"
	case "del":
		return "delete"
	case "ins":
		return "insert"
	case "pgup", "prior":
		return "pageup"
	case "pgdn", "pgdown", "next":
		return "pagedown"
	case "arrowleft":
		return "left"
	case "arrowright":
		return "right"
	case "arrowup":
		return "up"
	case "arrowdown":
		return "down"
	case "ctrl", "control", "ctl", "leftctrl", "leftcontrol", "controlleft", "ctrlleft", "ctrll", "controll":
		return "ctrl"
	case "rightctrl", "rightcontrol", "controlright", "ctrlright", "ctrlr", "controlr":
		return "rightctrl"
	case "alt", "option", "leftalt", "leftoption", "optionleft", "altleft", "altl", "optionl":
		return "alt"
	case "altgr", "altgraph", "rightalt", "rightoption", "optionright", "altright", "altr", "optionr":
		return "rightalt"
	case "shift", "leftshift", "shiftleft", "shiftl":
		return "shift"
	case "rightshift", "shiftright", "shiftr":
		return "rightshift"
	case "super", "meta", "cmd", "command", "win", "windows", "winlogo", "windowskey", "leftsuper", "leftmeta", "leftcmd", "leftcommand", "leftwin", "superl", "metal", "cmdl", "commandl", "winl":
		return "super"
	case "rightsuper", "rightmeta", "rightcmd", "rightcommand", "rightwin", "superr", "metar", "cmdr", "commandr", "winr":
		return "rightsuper"
	case "escapekey":
		return "escape"
	case "comma":
		return "comma"
	case "period", "dot":
		return "period"
	case "semicolon":
		return "semicolon"
	case "apostrophe", "quote":
		return "apostrophe"
	case "grave", "backtick":
		return "grave"
	case "bracketleft", "leftbracket":
		return "bracketleft"
	case "bracketright", "rightbracket":
		return "bracketright"
	case "backslash":
		return "backslash"
	case "slash":
		return "slash"
	case "minus", "hyphen":
		return "minus"
	case "equal", "equals":
		return "equal"
	}
	return n
}

// runKeySequence releases every attempted key in reverse order, including a
// key whose down event returned an error because the OS may have accepted it.
func runKeySequence(ctx context.Context, keys []uint32, press, release func(uint32) error) error {
	var first error
	attempted := make([]uint32, 0, len(keys))
	for _, key := range keys {
		if err := ctx.Err(); err != nil {
			first = err
			break
		}
		attempted = append(attempted, key)
		if err := press(key); err != nil {
			first = err
			break
		}
	}
	for i := len(attempted) - 1; i >= 0; i-- {
		if err := release(attempted[i]); err != nil && first == nil {
			first = err
		}
	}
	return first
}

type Unavailable struct{ Reason string }

func (u Unavailable) Capabilities(context.Context) (Capabilities, error) {
	return Capabilities{Platform: runtime.GOOS, Session: sessionType(), Limitations: []string{u.reason()}}, nil
}
func (Unavailable) Displays(context.Context) ([]Display, error) { return nil, ErrUnsupported }
func (Unavailable) Screenshot(context.Context, string) (Result, error) {
	return Result{}, ErrUnsupported
}
func (Unavailable) Act(context.Context, Action) (Result, error) { return Result{}, ErrUnsupported }
func (Unavailable) Close() error                                { return nil }
func (u Unavailable) reason() string {
	if u.Reason != "" {
		return u.Reason
	}
	if runtime.GOOS == "linux" && sessionType() == "wayland" {
		return "Wayland capture and input require compositor portal permissions; no portal backend is configured"
	}
	if runtime.GOOS == "linux" && sessionType() == "x11" {
		return "X11 backend is not installed in this build"
	}
	return "native desktop backend is not installed in this build"
}
func sessionType() string {
	if runtime.GOOS == "linux" {
		if getenv("WAYLAND_DISPLAY") != "" {
			return "wayland"
		}
		if getenv("DISPLAY") != "" {
			return "x11"
		}
		return "headless"
	}
	return "native"
}

var getenv = lookupEnv

type Mock struct {
	mu           sync.Mutex
	DisplaysList []Display
	Image        []byte
	Actions      []Action
	Fail         error
	CloseCount   int
}

// waylandBackend is implemented only by the Linux CGO portal adapter. Native
// remains replaceable and the non-Wayland platform backends keep their own
// implementations.
type waylandBackend interface {
	Capabilities(context.Context) (Capabilities, error)
	Displays(context.Context) ([]Display, error)
	Screenshot(context.Context, string) (Result, error)
	Act(context.Context, Action) (Result, error)
	Close() error
}

func (m *Mock) Capabilities(ctx context.Context) (Capabilities, error) {
	d, e := m.Displays(ctx)
	return Capabilities{Platform: "mock", Supported: e == nil, Screenshot: e == nil, Mouse: e == nil, Keyboard: e == nil, Displays: d}, e
}
func (m *Mock) Displays(context.Context) ([]Display, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Fail != nil {
		return nil, m.Fail
	}
	return append([]Display(nil), m.DisplaysList...), nil
}
func (m *Mock) Screenshot(ctx context.Context, id string) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Fail != nil {
		return Result{}, m.Fail
	}
	for _, d := range m.DisplaysList {
		if d.ID == id || (id == "" && d.Primary) {
			return Result{OK: true, Action: "screenshot", Width: d.Bounds.Dx(), Height: d.Bounds.Dy(), ScreenshotWidth: d.Bounds.Dx(), ScreenshotHeight: d.Bounds.Dy(), DisplayBounds: d.Bounds, Screenshot: append([]byte(nil), m.Image...)}, nil
		}
	}
	return Result{}, errors.New("unknown display")
}
func (m *Mock) Act(ctx context.Context, a Action) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Fail != nil {
		return Result{}, m.Fail
	}
	m.Actions = append(m.Actions, a)
	return Result{OK: true, Action: a.Type}, nil
}
func (m *Mock) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.CloseCount++
	return nil
}
