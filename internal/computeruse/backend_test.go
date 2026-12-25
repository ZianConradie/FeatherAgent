package computeruse

import (
	"context"
	"errors"
	"image"
	"reflect"
	"strings"
	"testing"
)

type persistentWaylandMock struct {
	*Mock
	state   AuthorizationState
	setCall *bool
}

func (m *persistentWaylandMock) Authorization(ctx context.Context) (AuthorizationState, error) {
	if err := ctx.Err(); err != nil {
		return AuthorizationState{}, err
	}
	return m.state, nil
}

func (m *persistentWaylandMock) SetPersistentAuthorization(ctx context.Context, enabled bool) (AuthorizationState, error) {
	if err := ctx.Err(); err != nil {
		return AuthorizationState{}, err
	}
	*m.setCall = enabled
	m.state.Enabled = enabled
	return m.state, nil
}

func TestNativeForwardsPersistentAuthorizationToWaylandBackend(t *testing.T) {
	enabled := false
	wayland := &persistentWaylandMock{Mock: &Mock{}, state: AuthorizationState{Supported: true, Revocable: true}, setCall: &enabled}
	native := Native{wayland: wayland, lifecycle: newNativeLifecycle()}

	state, err := native.Authorization(context.Background())
	if err != nil || !state.Supported || state.Enabled {
		t.Fatalf("initial authorization state=%+v err=%v", state, err)
	}
	state, err = native.SetPersistentAuthorization(context.Background(), true)
	if err != nil || !state.Enabled || !*wayland.setCall {
		t.Fatalf("enabled authorization state=%+v setCall=%t err=%v", state, *wayland.setCall, err)
	}
	state, err = native.SetPersistentAuthorization(context.Background(), false)
	if err != nil || state.Enabled || *wayland.setCall {
		t.Fatalf("revoked authorization state=%+v setCall=%t err=%v", state, *wayland.setCall, err)
	}
}

func TestNativeReportsPersistentAuthorizationUnsupportedOnOtherBackends(t *testing.T) {
	native := Native{wayland: &Mock{}}
	state, err := native.Authorization(context.Background())
	if err != nil || state.Supported || !strings.Contains(state.Message, "unsupported") {
		t.Fatalf("unsupported state=%+v err=%v", state, err)
	}
	state, err = native.SetPersistentAuthorization(context.Background(), true)
	if err != nil || state.Supported || !strings.Contains(state.Message, "unsupported") {
		t.Fatalf("unsupported set state=%+v err=%v", state, err)
	}
}

func TestNormalizeKeyNameAliases(t *testing.T) {
	cases := map[string]string{"SUPER": "super", "Ctrl": "ctrl", "CONTROL": "ctrl", "option": "alt", "ALTGR": "rightalt", "CMD": "super", "right-control": "rightctrl", "Arrow_Left": "left", "PgDn": "pagedown", "space bar": "space", "Esc": "escape", "Dot": "period"}
	for input, want := range cases {
		if got := normalizeKeyName(input); got != want {
			t.Errorf("normalizeKeyName(%q)=%q want %q", input, got, want)
		}
	}
}

func TestRunKeySequenceReleasesOnFailureAndCancellation(t *testing.T) {
	for _, tc := range []struct {
		name        string
		cancelAfter int
		failAt      int
		wantErr     bool
	}{
		{name: "press failure", failAt: 2, wantErr: true}, {name: "canceled after modifier", cancelAfter: 1, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var pressed, released []uint32
			err := runKeySequence(ctx, []uint32{1, 2, 3}, func(v uint32) error {
				pressed = append(pressed, v)
				if tc.cancelAfter > 0 && len(pressed) == tc.cancelAfter {
					cancel()
				}
				if tc.failAt > 0 && len(pressed) == tc.failAt {
					return errors.New("press failed")
				}
				return nil
			}, func(v uint32) error { released = append(released, v); return nil })
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v", err)
			}
			want := []uint32{1}
			if tc.failAt == 2 {
				want = []uint32{2, 1}
			}
			if !reflect.DeepEqual(released, want) {
				t.Fatalf("released=%v want %v", released, want)
			}
		})
	}
}

func TestRunKeySequenceContinuesReleaseAfterKeyUpFailure(t *testing.T) {
	var released []uint32
	err := runKeySequence(context.Background(), []uint32{1, 2, 3}, func(uint32) error { return nil }, func(v uint32) error {
		released = append(released, v)
		if v == 2 {
			return errors.New("key-up failed")
		}
		return nil
	})
	if err == nil {
		t.Fatal("expected key-up failure")
	}
	if !reflect.DeepEqual(released, []uint32{3, 2, 1}) {
		t.Fatalf("release order=%v", released)
	}
}

func TestMockDisplaySelectionAndCancellation(t *testing.T) {
	m := &Mock{DisplaysList: []Display{{ID: "left", Bounds: image.Rect(-100, 0, 0, 80)}, {ID: "main", Bounds: image.Rect(0, 0, 100, 80), Primary: true}}}
	if _, e := m.Screenshot(context.Background(), "main"); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := m.Screenshot(ctx, "main"); e == nil {
		t.Fatal("canceled screenshot succeeded")
	}
	if _, e := m.Screenshot(context.Background(), "missing"); e == nil {
		t.Fatal("unknown display accepted")
	}
}

func TestNativeEmergencyStopBlocksLaterOperations(t *testing.T) {
	native := Native{lifecycle: newNativeLifecycle()}
	if err := native.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := native.lifecycle.operationContext(context.Background()); err == nil {
		t.Fatal("emergency-stopped native backend accepted a later operation")
	}
	caps, err := native.Capabilities(context.Background())
	if err != nil || caps.Supported || caps.Screenshot || caps.Mouse || caps.Keyboard {
		t.Fatalf("stopped capabilities=%+v err=%v", caps, err)
	}
}
