//go:build linux && cgo

package computeruse

import (
	"context"
	"errors"
	"image"
	"os"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	keyring "github.com/zalando/go-keyring"
)

func TestLiveWaylandPortalCapabilities(t *testing.T) {
	if os.Getenv("FEATHER_TEST_LIVE_WAYLAND_PORTAL") != "1" {
		t.Skip("set FEATHER_TEST_LIVE_WAYLAND_PORTAL=1 to inspect the current user's portal capabilities")
	}
	if sessionType() != "wayland" {
		t.Skip("current session is not Wayland")
	}
	native := Native{wayland: newNativeWaylandBackend()}
	caps, err := native.Capabilities(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("current compositor capabilities: %+v", caps)
}

// TestLiveWaylandPersistentRestoreAcrossProcessRestart is a manually gated
// acceptance test. Run stage=grant, exit that Go test process, then run
// stage=restore in a fresh process. GNOME consent remains a human decision.
func TestLiveWaylandPersistentRestoreAcrossProcessRestart(t *testing.T) {
	stage := os.Getenv("FEATHER_TEST_LIVE_WAYLAND_PERSISTENT_STAGE")
	if stage == "" {
		t.Skip("set FEATHER_TEST_LIVE_WAYLAND_PERSISTENT_STAGE=grant or restore for an interactive GNOME acceptance test")
	}
	if stage != "grant" && stage != "restore" {
		t.Fatalf("invalid acceptance stage %q", stage)
	}
	if sessionType() != "wayland" {
		t.Skip("current session is not Wayland")
	}
	originalService := portalKeyringService
	portalKeyringService = "FeatherAgent Wayland Persistence Acceptance Test"
	defer func() { portalKeyringService = originalService }()
	keepToken := false
	defer func() {
		if !keepToken {
			_ = clearPortalPersistentAuthorization()
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	backend := newNativeWaylandBackend().(*portalWayland)
	defer backend.Close()
	if stage == "grant" {
		state, err := backend.SetPersistentAuthorization(ctx, true)
		if err != nil || !state.Enabled {
			t.Fatalf("enable persistent authorization state=%+v err=%v", state, err)
		}
		result, err := backend.Screenshot(ctx, "")
		if err != nil {
			t.Fatalf("first fixture screenshot failed: %v", err)
		}
		if len(result.Screenshot) == 0 {
			t.Fatal("first portal capture was empty")
		}
		clear(result.Screenshot)
		state, err = backend.Authorization(ctx)
		if err != nil || !state.TokenSaved {
			t.Fatalf("portal did not return a securely saved restore token: state=%+v err=%v", state, err)
		}
		keepToken = true
		t.Log("first portal capture succeeded; exit this process before running stage=restore")
		return
	}
	state, err := backend.Authorization(ctx)
	if err != nil || !state.Enabled || !state.TokenSaved {
		t.Fatalf("restore stage lacks stored authorization: state=%+v err=%v", state, err)
	}
	result, err := backend.Screenshot(ctx, "")
	if err != nil {
		t.Fatalf("portal did not restore the prior session without another consent dialog: %v", err)
	}
	if len(result.Screenshot) == 0 {
		t.Fatal("restored portal capture was empty")
	}
	clear(result.Screenshot)
	if _, err := backend.SetPersistentAuthorization(ctx, false); err != nil {
		t.Fatalf("clear local persistent authorization: %v", err)
	}
	t.Log("fresh process restored the authorized portal session and revoked FeatherAgent's local token")
}

func TestKeyMappingsAcceptAliasesShortcutsAndPunctuation(t *testing.T) {
	for name, want := range map[string]uint32{"SUPER": 0xffeb, "META": 0xffeb, "CTRL": 0xffe3, "ALT": 0xffe9, "right_shift": 0xffe2, "A": 0x61, "7": 0x37, "MINUS": 0x2d, "BRACKETLEFT": 0x5b, "F12": 0xffc9, "Arrow_Left": 0xff51, "INSERT": 0xff63} {
		got, ok := namedKeysym(name)
		if !ok || got != want {
			t.Errorf("namedKeysym(%q)=(%#x,%v), want %#x", name, got, ok, want)
		}
	}
	for name, want := range map[string]byte{"SUPER": 133, "CTRL": 37, "ALT": 64, "right_shift": 62, "A": 38, "7": 16, "MINUS": 20, "BRACKETLEFT": 34, "F12": 96, "Arrow_Left": 113, "INSERT": 118} {
		got, ok := keyCode(name)
		if !ok || got != want {
			t.Errorf("keyCode(%q)=(%d,%v), want %d", name, got, ok, want)
		}
	}
}

func TestPortalStreamsAndCoordinateMapping(t *testing.T) {
	rows := [][]any{{uint32(47), map[string]dbus.Variant{
		"position":        dbus.MakeVariant([]int32{-1728, 0}),
		"size":            dbus.MakeVariant([]int32{1728, 1117}),
		"pipewire-serial": dbus.MakeVariant(uint64(9123)),
	}}}
	streams, ok := portalStreams(rows)
	if !ok || len(streams) != 1 || streams[0].nodeID != 47 || streams[0].serial != "9123" || streams[0].position != image.Pt(-1728, 0) || streams[0].size != image.Pt(1728, 1117) {
		t.Fatalf("parsed streams = %+v, ok=%t", streams, ok)
	}
	bounds := image.Rect(-1728, 0, 0, 1117)
	x, y, err := mapDesktopToPortalStream(bounds, -864, 558)
	if err != nil || x != 864 || y != 558 {
		t.Fatalf("mapped point=(%v,%v), err=%v", x, y, err)
	}
	if _, _, err := mapDesktopToPortalStream(bounds, 0, 558); err == nil {
		t.Fatal("accepted point at the exclusive right edge")
	}
}

func TestWaylandButtonCodeRejectsUnknownButtons(t *testing.T) {
	for name, want := range map[string]int32{"": 272, "left": 272, "right": 273, "middle": 274} {
		got, err := waylandButtonCode(name)
		if err != nil || got != want {
			t.Fatalf("button %q code=%d err=%v, want %d", name, got, err, want)
		}
	}
	if _, err := waylandButtonCode("side"); err == nil {
		t.Fatal("unknown button was accepted")
	}
}

func TestWaylandPersistentAuthorizationCapabilityTracksPortalVersion(t *testing.T) {
	for _, test := range []struct {
		name    string
		version uint32
		err     error
		want    bool
	}{
		{name: "version one", version: 1, want: false},
		{name: "version two", version: 2, want: true},
		{name: "version three", version: 3, want: true},
		{name: "unknown version", err: errors.New("property unavailable"), want: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := remoteDesktopSupportsPersistence(test.version, test.err); got != test.want {
				t.Fatalf("persistence support = %t, want %t", got, test.want)
			}
		})
	}
}

func TestPortalRestoreTokenSurvivesBackendRestartInOSCredentialStore(t *testing.T) {
	keyring.MockInit()
	t.Cleanup(keyring.MockRestore)
	if !securePortalStoreAvailable() {
		t.Fatal("mock OS credential store should be available")
	}
	if err := keyring.Set(portalKeyringService, portalKeyringEnabled, "enabled"); err != nil {
		t.Fatal(err)
	}
	const token = "portal-restore-token-test-value"
	if err := savePortalRestoreToken(token); err != nil {
		t.Fatal(err)
	}
	// A new backend instance has no in-memory token and must recover the
	// single-use portal token from the OS credential store.
	newBackend := newNativeWaylandBackend().(*portalWayland)
	if newBackend.restoreToken != "" {
		t.Fatal("new backend unexpectedly had an in-memory token")
	}
	if !persistentPortalAuthorizationEnabled() {
		t.Fatal("persistent preference did not survive backend restart")
	}
	got, err := takePortalRestoreToken()
	if err != nil || got != token {
		t.Fatalf("restored token=%q err=%v", got, err)
	}
	if _, err := keyring.Get(portalKeyringService, portalKeyringToken); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("single-use token remained in credential store: %v", err)
	}
	if err := savePortalRestoreToken(token); err != nil {
		t.Fatal(err)
	}
	if err := clearPortalPersistentAuthorization(); err != nil {
		t.Fatal(err)
	}
	if persistentPortalAuthorizationEnabled() {
		t.Fatal("persistent authorization remained enabled after revoke")
	}
	if _, err := keyring.Get(portalKeyringService, portalKeyringToken); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("restore token remained after revoke: %v", err)
	}
}

func TestPortalFrameWaitHonorsCancellation(t *testing.T) {
	s := &portalDesktopSession{frames: make(chan struct{}, 1), done: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.nextFrame(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("nextFrame error=%v, want context.Canceled", err)
	}
	s.frame = []byte{1, 2, 3, 4}
	if err := s.close(false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.nextFrame(context.Background()); err == nil {
		t.Fatal("closed/revoked session returned a stale frame")
	}
}

func TestPortalSessionReusesForRepeatedFrameReads(t *testing.T) {
	s := &portalDesktopSession{frames: make(chan struct{}, 1), done: make(chan struct{}), frame: []byte{9, 8, 7, 6}}
	for i := 0; i < 20; i++ {
		frame, err := s.nextFrame(context.Background())
		if err != nil || string(frame) != string([]byte{9, 8, 7, 6}) {
			t.Fatalf("read %d frame=%v err=%v", i, frame, err)
		}
		frame[0] = 0
	}
	if s.frame[0] != 9 {
		t.Fatal("consumer frame changed the in-memory PipeWire frame")
	}
}

func TestEnsurePortalSessionReturnsSameAuthorizedSession(t *testing.T) {
	s := &portalDesktopSession{frames: make(chan struct{}, 1), done: make(chan struct{}), display: Display{ID: "fixture"}}
	p := &portalWayland{rootCtx: context.Background(), active: s}
	for i := 0; i < 20; i++ {
		got, err := p.ensureSession(context.Background())
		if err != nil || got != s {
			t.Fatalf("ensure call %d session=%p err=%v, want reused %p", i, got, err, s)
		}
	}
}

func TestWaylandEmergencyStopLatchesAndClosesSession(t *testing.T) {
	p := newNativeWaylandBackend().(*portalWayland)
	if err := p.EmergencyStop(); err != nil {
		t.Fatalf("Close error=%v", err)
	}
	if _, err := p.ensureSession(context.Background()); err == nil || err.Error() != "Wayland computer-use session is stopped" {
		t.Fatalf("ensureSession after emergency stop error=%v", err)
	}
	s := &portalDesktopSession{frames: make(chan struct{}, 1), done: make(chan struct{})}
	if err := s.close(false); err != nil || !s.closed.Load() {
		t.Fatalf("close error=%v closed=%t", err, s.closed.Load())
	}
	select {
	case <-s.done:
	default:
		t.Fatal("session close did not wake frame readers")
	}
}
