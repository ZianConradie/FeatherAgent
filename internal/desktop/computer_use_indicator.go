package desktop

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/wailsapp/wails/v3/pkg/application"
)

type computerUseCall struct {
	Session string `json:"session"`
	CallID  string `json:"call_id"`
	Action  string `json:"action"`
	Display string `json:"display,omitempty"`
	X       int    `json:"x,omitempty"`
	Y       int    `json:"y,omitempty"`
	ToX     int    `json:"to_x,omitempty"`
	ToY     int    `json:"to_y,omitempty"`
	Hidden  bool   `json:"hidden,omitempty"`
	Click   bool   `json:"click,omitempty"`
}

type computerUseIndicator struct {
	mu         sync.Mutex
	fileMu     sync.Mutex
	app        *application.App
	stopAllFn  func() error
	calls      map[string]computerUseCall
	completed  map[string]bool
	full       map[string]application.Window
	native     map[string]indicatorOverlay
	bounds     map[string]application.Rect
	stop       application.Window
	nativeStop indicatorOverlay
	closed     bool
	stopToken  string
	watchOnce  sync.Once
}

const computerUseFeedbackLifetime = 3 * time.Second

func newComputerUseIndicator(app *application.App, stopAll func() error) *computerUseIndicator {
	return &computerUseIndicator{app: app, stopAllFn: stopAll, calls: map[string]computerUseCall{}, completed: map[string]bool{}, full: map[string]application.Window{}, native: map[string]indicatorOverlay{}, bounds: map[string]application.Rect{}}
}

func (b *Backend) clearComputerUseIndicator(session string) {
	b.mu.Lock()
	indicator := b.computerUseIndicator
	b.mu.Unlock()
	if indicator != nil {
		indicator.clearSession(session)
	}
}

func (b *Backend) finishComputerUseTurn(session string) {
	b.mu.Lock()
	indicator := b.computerUseIndicator
	b.mu.Unlock()
	if indicator != nil {
		indicator.finishSession(session)
	}
}

func (b *Backend) handleComputerUseEvent(session string, ev agent.Event) {
	call := ev.Call
	if call == nil || call.Name != "computer_use" || call.ID == "" {
		return
	}
	b.mu.Lock()
	if b.computerUseIndicator == nil && b.app != nil {
		b.computerUseIndicator = newComputerUseIndicator(b.app, b.EmergencyStopActiveComputerUse)
	}
	i := b.computerUseIndicator
	b.mu.Unlock()
	if i == nil {
		return
	}
	switch string(ev.Type) {
	case "tool.started":
		var args struct {
			Action  string `json:"action"`
			Display string `json:"display"`
			X       int    `json:"x"`
			Y       int    `json:"y"`
			ToX     int    `json:"to_x"`
			ToY     int    `json:"to_y"`
		}
		if json.Unmarshal(call.Arguments, &args) != nil || !indicatorAction(args.Action) {
			return
		}
		i.set(computerUseCall{Session: session, CallID: call.ID, Action: args.Action, Display: args.Display, X: args.X, Y: args.Y, ToX: args.ToX, ToY: args.ToY, Hidden: args.Action == "screenshot", Click: args.Action == "click"})
	case "tool.completed":
		i.complete(session, call.ID)
	case "tool.failed":
		i.remove(session, call.ID)
	}
}

func indicatorAction(action string) bool {
	switch action {
	case "screenshot", "move", "click", "scroll", "drag", "type", "key":
		return true
	default:
		return false
	}
}

func (i *computerUseIndicator) set(call computerUseCall) {
	i.mu.Lock()
	if i.closed {
		i.mu.Unlock()
		return
	}
	for key, current := range i.calls {
		if current.Session == call.Session && i.completed[key] {
			delete(i.calls, key)
			delete(i.completed, key)
		}
	}
	key := call.Session + "\x00" + call.CallID
	i.calls[key] = call
	delete(i.completed, key)
	visible := !call.Hidden
	if visible {
		i.showWindowsLocked()
		for _, w := range i.full {
			w.Show()
		}
		if i.stop != nil {
			i.stop.Show()
		}
	} else {
		i.hideWindowsLocked()
	}
	state := call
	if visible {
		i.updateWindowsLocked(state)
	}
	i.mu.Unlock()
	_ = i.writeWaylandState(&state)
	i.watchWaylandStop()
}

func (i *computerUseIndicator) remove(session, callID string) {
	i.mu.Lock()
	key := session + "\x00" + callID
	delete(i.calls, key)
	delete(i.completed, key)
	active := i.latestLocked()
	if active == nil {
		i.hideWindowsLocked()
	} else if active.Hidden {
		i.hideWindowsLocked()
	} else {
		i.showWindowsLocked()
		for _, w := range i.full {
			w.Show()
		}
		if i.stop != nil {
			i.stop.Show()
		}
		i.updateWindowsLocked(*active)
	}
	i.mu.Unlock()
	if active == nil {
		_ = i.writeWaylandState(nil)
	} else {
		_ = i.writeWaylandState(active)
	}
}

// complete leaves a short feedback window after successful visible actions.
// The GNOME Shell extension polls runtime state, and a portal click often
// completes faster than its 100 ms polling interval. Retaining the action for
// a short, bounded interval lets the user see the cursor, tint, and click
// animation while preserving immediate cleanup for failures and cancellation.
func (i *computerUseIndicator) complete(session, callID string) {
	i.mu.Lock()
	key := session + "\x00" + callID
	call, ok := i.calls[key]
	if ok && !call.Hidden && !i.closed {
		i.completed[key] = true
	}
	i.mu.Unlock()
	if !ok || call.Hidden {
		i.remove(session, callID)
		return
	}
	time.AfterFunc(computerUseFeedbackLifetime, func() {
		i.remove(session, callID)
	})
}

func (i *computerUseIndicator) latestLocked() *computerUseCall {
	var out *computerUseCall
	for _, call := range i.calls {
		if out == nil || call.CallID > out.CallID {
			copy := call
			out = &copy
		}
	}
	return out
}

func (i *computerUseIndicator) clearSession(session string) {
	i.mu.Lock()
	for key, call := range i.calls {
		if call.Session == session {
			delete(i.calls, key)
			delete(i.completed, key)
		}
	}
	active := i.latestLocked()
	if active == nil || active.Hidden {
		i.hideWindowsLocked()
	} else {
		i.showWindowsLocked()
		for _, w := range i.full {
			w.Show()
		}
		if i.stop != nil {
			i.stop.Show()
		}
		i.updateWindowsLocked(*active)
	}
	i.mu.Unlock()
	if active == nil {
		_ = i.writeWaylandState(nil)
	} else {
		_ = i.writeWaylandState(active)
	}
}

// finishSession clears any unfinished calls while leaving successful visible
// actions for their bounded feedback interval. A completed agent turn often
// follows a very short native action, so clearing all indicator state on the
// turn event would prevent GNOME Shell from ever displaying that feedback.
func (i *computerUseIndicator) finishSession(session string) {
	i.mu.Lock()
	for key, call := range i.calls {
		if call.Session == session && !i.completed[key] {
			delete(i.calls, key)
		}
	}
	active := i.latestLocked()
	if active == nil || active.Hidden {
		i.hideWindowsLocked()
	} else {
		i.showWindowsLocked()
		for _, w := range i.full {
			w.Show()
		}
		if i.stop != nil {
			i.stop.Show()
		}
		i.updateWindowsLocked(*active)
	}
	i.mu.Unlock()
	if active == nil {
		_ = i.writeWaylandState(nil)
	} else {
		_ = i.writeWaylandState(active)
	}
}

func (i *computerUseIndicator) activeSessions() []string {
	i.mu.Lock()
	defer i.mu.Unlock()
	seen := map[string]bool{}
	var out []string
	for _, call := range i.calls {
		if !seen[call.Session] {
			seen[call.Session] = true
			out = append(out, call.Session)
		}
	}
	return out
}

func (i *computerUseIndicator) showWindowsLocked() application.Window {
	if i.app == nil || isWaylandSession() {
		return nil
	}
	screens := i.app.Screen.GetAll()
	if len(screens) == 0 {
		return nil
	}
	if len(i.full) == 0 && len(i.native) == 0 {
		i.bounds = map[string]application.Rect{}
		for index, screen := range screens {
			name := fmt.Sprintf("computer-use-overlay-%d", index)
			if runtime.GOOS == "windows" {
				if overlay, ok := newNativeIndicatorOverlay(screen.Bounds); ok {
					i.native[name] = overlay
					i.bounds[name] = screen.Bounds
				}
				continue
			}
			w := i.app.Window.NewWithOptions(application.WebviewWindowOptions{
				Name: name, Title: "FeatherAgent Computer Use", Width: screen.Bounds.Width, Height: screen.Bounds.Height,
				X: screen.Bounds.X - screen.WorkArea.X, Y: screen.Bounds.Y - screen.WorkArea.Y,
				Screen: screen, InitialPosition: application.WindowXY, Frameless: true, AlwaysOnTop: true,
				BackgroundType: application.BackgroundTypeTransparent, IgnoreMouseEvents: true,
				URL: "/computer-use-indicator.html?mode=overlay",
				Mac: application.MacWindow{Backdrop: application.MacBackdropTransparent, WindowLevel: application.MacWindowLevelFloating,
					CollectionBehavior: application.MacWindowCollectionBehaviorCanJoinAllSpaces | application.MacWindowCollectionBehaviorFullScreenAuxiliary},
			})
			if runtime.GOOS == "linux" {
				if err := setX11WindowInputTransparent(w.NativeWindow()); err != nil {
					// If a click-through region cannot be established, discard the
					// fullscreen overlay rather than intercept user input.
					w.Close()
					continue
				}
			}
			w.SetAlwaysOnTop(true)
			w.Show()
			i.full[name] = w
			i.bounds[name] = screen.Bounds
		}
	}
	for _, overlay := range i.native {
		overlay.show()
	}
	if runtime.GOOS == "windows" {
		if i.nativeStop == nil {
			screen := i.app.Screen.GetPrimary()
			if screen == nil {
				screen = screens[0]
			}
			if stop, ok := newNativeIndicatorStop(screen.Bounds, func() { _ = i.stopAll() }); ok {
				i.nativeStop = stop
			}
		}
		if i.nativeStop != nil {
			i.nativeStop.show()
			return nil
		}
	}
	if i.stop == nil {
		screen := i.app.Screen.GetPrimary()
		if screen == nil {
			screen = screens[0]
		}
		i.stop = i.app.Window.NewWithOptions(application.WebviewWindowOptions{
			Name: "computer-use-emergency-stop", Title: "FeatherAgent Computer Use", Width: 270, Height: 48,
			X: max(0, screen.Bounds.Width-290), Y: 12, Screen: screen, InitialPosition: application.WindowXY,
			Frameless: true, AlwaysOnTop: true, BackgroundType: application.BackgroundTypeTransparent,
			URL:     "/computer-use-indicator.html?mode=stop",
			Windows: application.WindowsWindow{ExStyle: 0x08000000 | 0x00000008 | 0x00000080 | 0x00200000, WebView2CompositionHosting: true}, // NOACTIVATE, TOPMOST, TOOLWINDOW, NOREDIRECTIONBITMAP
			Mac: application.MacWindow{Backdrop: application.MacBackdropTransparent, WindowLevel: application.MacWindowLevelStatus,
				WindowClass: application.MacWindowClassPanel, PanelPreferences: application.MacPanelPreferences{NonActivating: true, FloatingPanel: true},
				CollectionBehavior: application.MacWindowCollectionBehaviorCanJoinAllSpaces | application.MacWindowCollectionBehaviorFullScreenAuxiliary},
		})
		i.stop.SetAlwaysOnTop(true)
		if runtime.GOOS == "linux" {
			_ = setX11WindowNonActivating(i.stop.NativeWindow())
		}
	}
	return nil
}

func (i *computerUseIndicator) updateWindowsLocked(call computerUseCall) {
	if i.stop != nil {
		i.stop.ExecJS(fmt.Sprintf("window.__featherComputerUseSession&&window.__featherComputerUseSession(%q)", call.Session))
	}
	showCursor := call.Action == "move" || call.Action == "click" || call.Action == "scroll" || call.Action == "drag"
	x, y := call.X, call.Y
	if call.Action == "drag" {
		x, y = call.ToX, call.ToY
	}
	for name, window := range i.full {
		bounds := i.bounds[name]
		localX, localY := x-bounds.X, y-bounds.Y
		inside := showCursor && localX >= 0 && localY >= 0 && localX < bounds.Width && localY < bounds.Height
		window.ExecJS(fmt.Sprintf("window.__featherComputerUseUpdate&&window.__featherComputerUseUpdate(%q,%d,%d,%t,%t)", call.Action, localX, localY, call.Click && inside, inside))
	}
	for name, overlay := range i.native {
		bounds := i.bounds[name]
		inside := showCursor && x >= bounds.X && y >= bounds.Y && x < bounds.X+bounds.Width && y < bounds.Y+bounds.Height
		overlay.update(x, y, inside, call.Click && inside)
	}
}

func (i *computerUseIndicator) hideWindowsLocked() {
	if i.nativeStop != nil {
		i.nativeStop.hide()
	}
	for _, overlay := range i.native {
		overlay.hide()
	}
	for _, w := range i.full {
		w.Hide()
	}
	if i.stop != nil {
		i.stop.Hide()
	}
}

func (i *computerUseIndicator) close() {
	i.mu.Lock()
	if i.closed {
		i.mu.Unlock()
		return
	}
	i.closed = true
	if i.nativeStop != nil {
		i.nativeStop.close()
	}
	for _, overlay := range i.native {
		overlay.close()
	}
	for _, w := range i.full {
		w.Close()
	}
	if i.stop != nil {
		i.stop.Close()
	}
	i.calls = map[string]computerUseCall{}
	i.completed = map[string]bool{}
	i.mu.Unlock()
	_ = i.writeWaylandState(nil)
}

type waylandIndicatorState struct {
	Active    bool      `json:"active"`
	Hidden    bool      `json:"hidden"`
	Action    string    `json:"action,omitempty"`
	X         int       `json:"x,omitempty"`
	Y         int       `json:"y,omitempty"`
	Click     bool      `json:"click,omitempty"`
	StopToken string    `json:"stop_token,omitempty"`
	CallID    string    `json:"call_id,omitempty"`
	Updated   time.Time `json:"updated"`
}

func indicatorRuntimeDir() (string, error) {
	base := os.Getenv("XDG_RUNTIME_DIR")
	if base == "" {
		return "", errors.New("XDG_RUNTIME_DIR is unavailable; refusing persistent indicator state")
	}
	dir := filepath.Join(base, "featheragent", "computer-use-indicator")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return "", err
	}
	return dir, nil
}

func (i *computerUseIndicator) writeWaylandState(call *computerUseCall) error {
	if !isGNOMEWayland() {
		return nil
	}
	dir, err := indicatorRuntimeDir()
	if err != nil {
		return err
	}
	i.fileMu.Lock()
	defer i.fileMu.Unlock()
	// Callers may have captured a snapshot before waiting on fileMu. Resolve
	// against the current indicator state while writes are serialized so a
	// delayed active snapshot cannot resurrect an action after it was removed.
	i.mu.Lock()
	call = i.latestLocked()
	closed := i.closed
	i.mu.Unlock()
	if closed {
		call = nil
	}
	state := waylandIndicatorState{Updated: time.Now().UTC()}
	if call != nil {
		state.Active, state.Hidden, state.Action = true, call.Hidden, call.Action
		state.X, state.Y, state.Click = call.X, call.Y, call.Click
		state.CallID = call.CallID
	}
	if state.Active && i.stopToken == "" {
		i.stopToken = fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
	}
	if !state.Active {
		i.stopToken = ""
	}
	state.StopToken = i.stopToken
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "state.json")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if !state.Active {
		_ = os.Remove(filepath.Join(dir, "stop.json"))
	}
	return nil
}

func (i *computerUseIndicator) watchWaylandStop() {
	if !isGNOMEWayland() {
		return
	}
	i.watchOnce.Do(func() {
		go func() {
			ticker := time.NewTicker(100 * time.Millisecond)
			defer ticker.Stop()
			for range ticker.C {
				i.mu.Lock()
				if i.closed {
					i.mu.Unlock()
					return
				}
				active := i.latestLocked()
				i.mu.Unlock()
				if active != nil {
					_ = i.writeWaylandState(active)
				}
				i.fileMu.Lock()
				token := i.stopToken
				i.fileMu.Unlock()
				dir, err := indicatorRuntimeDir()
				if err != nil {
					continue
				}
				path := filepath.Join(dir, "stop.json")
				data, err := os.ReadFile(path)
				if err != nil {
					continue
				}
				var request struct {
					Token string `json:"token"`
				}
				_ = os.Remove(path)
				if json.Unmarshal(data, &request) == nil && token != "" && request.Token == token {
					if i.stopAll() == nil {
						return
					}
				}
			}
		}()
	})
}

func (i *computerUseIndicator) stopAll() error {
	ids := i.activeSessions()
	if len(ids) == 0 {
		return nil
	}
	if i.stopAllFn == nil {
		return fmt.Errorf("system overlay emergency stop is unavailable")
	}
	return i.stopAllFn()
}

func isGNOMEWayland() bool {
	return isWaylandSession() && strings.Contains(strings.ToLower(os.Getenv("XDG_CURRENT_DESKTOP")), "gnome")
}

func isWaylandSession() bool {
	return runtime.GOOS == "linux" && strings.EqualFold(os.Getenv("XDG_SESSION_TYPE"), "wayland") && (os.Getenv("WAYLAND_DISPLAY") != "" || os.Getenv("WAYLAND_SOCKET") != "")
}
