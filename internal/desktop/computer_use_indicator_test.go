package desktop

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func waitIndicatorState(t *testing.T, path string, wantActive bool) waylandIndicatorState {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil {
			var state waylandIndicatorState
			if json.Unmarshal(data, &state) == nil && state.Active == wantActive {
				return state
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("indicator state did not become active=%t", wantActive)
	return waylandIndicatorState{}
}

func TestWaylandIndicatorStateIsEphemeralAndHidesScreenshot(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Wayland indicator state is Linux-specific")
	}
	runtimeDir := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", runtimeDir)
	t.Setenv("XDG_SESSION_TYPE", "wayland")
	t.Setenv("WAYLAND_DISPLAY", "wayland-test")
	t.Setenv("XDG_CURRENT_DESKTOP", "GNOME")

	i := newComputerUseIndicator(nil, func() error { return nil })
	i.set(computerUseCall{Session: "session-1", CallID: "call-1", Action: "screenshot", Hidden: true})
	statePath := filepath.Join(runtimeDir, "featheragent", "computer-use-indicator", "state.json")
	state := waitIndicatorState(t, statePath, true)
	if !state.Hidden || state.Action != "screenshot" {
		t.Fatalf("screenshot state = %+v, want hidden screenshot", state)
	}
	if state.StopToken == "" {
		t.Fatal("active indicator did not create an emergency-stop token")
	}
	info, err := os.Stat(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("state file permissions = %o, want 600", info.Mode().Perm())
	}
	i.remove("session-1", "call-1")
	state = waitIndicatorState(t, statePath, false)
	if state.StopToken != "" {
		t.Fatal("inactive state retained its stop token")
	}
	i.close()
}

func TestWaylandIndicatorKeepsVisibleActionLongEnoughForShellPolling(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Wayland indicator state is Linux-specific")
	}
	runtimeDir := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", runtimeDir)
	t.Setenv("XDG_SESSION_TYPE", "wayland")
	t.Setenv("WAYLAND_DISPLAY", "wayland-test")
	t.Setenv("XDG_CURRENT_DESKTOP", "GNOME")

	i := newComputerUseIndicator(nil, func() error { return nil })
	defer i.close()
	i.set(computerUseCall{Session: "session-feedback", CallID: "call-click", Action: "click", X: 960, Y: 540, Click: true})
	statePath := filepath.Join(runtimeDir, "featheragent", "computer-use-indicator", "state.json")
	state := waitIndicatorState(t, statePath, true)
	if state.Action != "click" || !state.Click || state.X != 960 || state.Y != 540 {
		t.Fatalf("click state = %+v", state)
	}
	i.complete("session-feedback", "call-click")
	i.finishSession("session-feedback")
	time.Sleep(150 * time.Millisecond)
	state = waitIndicatorState(t, statePath, true)
	if state.Action != "click" || !state.Click {
		t.Fatalf("visible feedback was not retained: %+v", state)
	}
	state = waitIndicatorState(t, statePath, false)
	if state.StopToken != "" {
		t.Fatal("inactive indicator retained its emergency-stop token")
	}
}

func TestWaylandIndicatorDoesNotResurrectRemovedActionFromStaleSnapshot(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Wayland indicator state is Linux-specific")
	}
	runtimeDir := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", runtimeDir)
	t.Setenv("XDG_SESSION_TYPE", "wayland")
	t.Setenv("WAYLAND_DISPLAY", "wayland-test")
	t.Setenv("XDG_CURRENT_DESKTOP", "GNOME")

	i := newComputerUseIndicator(nil, func() error { return nil })
	defer i.close()
	i.set(computerUseCall{Session: "session-stale", CallID: "call-stale", Action: "click", X: 22, Y: 31})
	statePath := filepath.Join(runtimeDir, "featheragent", "computer-use-indicator", "state.json")
	waitIndicatorState(t, statePath, true)
	i.mu.Lock()
	stale := i.latestLocked()
	i.mu.Unlock()
	if stale == nil {
		t.Fatal("active call snapshot was missing")
	}
	i.remove(stale.Session, stale.CallID)
	if err := i.writeWaylandState(stale); err != nil {
		t.Fatal(err)
	}
	state := waitIndicatorState(t, statePath, false)
	if state.StopToken != "" {
		t.Fatal("stale write restored an emergency-stop token")
	}
}

func TestWaylandIndicatorEmergencyStopTokenStopsActiveSession(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Wayland indicator stop token is Linux-specific")
	}
	runtimeDir := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", runtimeDir)
	t.Setenv("XDG_SESSION_TYPE", "wayland")
	t.Setenv("WAYLAND_DISPLAY", "wayland-test")
	t.Setenv("XDG_CURRENT_DESKTOP", "GNOME")

	stopped := make(chan struct{}, 1)
	var i *computerUseIndicator
	i = newComputerUseIndicator(nil, func() error {
		ids := i.activeSessions()
		if len(ids) != 1 || ids[0] != "session-2" {
			return os.ErrInvalid
		}
		i.clearSession("session-2")
		stopped <- struct{}{}
		return nil
	})
	defer i.close()
	i.set(computerUseCall{Session: "session-2", CallID: "call-2", Action: "click", X: 12, Y: 20})
	statePath := filepath.Join(runtimeDir, "featheragent", "computer-use-indicator", "state.json")
	state := waitIndicatorState(t, statePath, true)
	stopPath := filepath.Join(filepath.Dir(statePath), "stop.json")
	writeStopRequest := func(token string) {
		t.Helper()
		data := []byte(`{"token":"` + token + `"}`)
		tmp := stopPath + ".tmp"
		if err := os.WriteFile(tmp, data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, stopPath); err != nil {
			t.Fatal(err)
		}
	}
	writeStopRequest("wrong")
	select {
	case <-stopped:
		t.Fatal("invalid stop token stopped Computer Use")
	case <-time.After(150 * time.Millisecond):
	}
	writeStopRequest(state.StopToken)
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("valid emergency-stop token was not handled")
	}
	waitIndicatorState(t, statePath, false)
}
