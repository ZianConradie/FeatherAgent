package deployment

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func withProcessStatus(t *testing.T, status processStatus) {
	t.Helper()
	previous := inspectProcess
	inspectProcess = func(int) processStatus { return status }
	t.Cleanup(func() { inspectProcess = previous })
}

func securityTestInfo() Info {
	return Info{
		PID:      424242,
		URL:      "http://127.0.0.1:43210",
		Token:    strings.Repeat("t", 32),
		Started:  time.Now().UTC(),
		Protocol: "v1",
	}
}

func assertStoredInfo(t *testing.T, m *Manager, want Info) {
	t.Helper()
	stored, err := m.load()
	if err != nil {
		t.Fatalf("connection metadata was removed or rejected: %v", err)
	}
	if stored.PID != want.PID || stored.Token != want.Token || stored.URL != want.URL {
		t.Fatalf("connection metadata changed: got %+v want %+v", stored, want)
	}
}

func TestUnverifiableGatewayProcessIsNeverReplaced(t *testing.T) {
	m := &Manager{Dir: filepath.Join(t.TempDir(), "gateway")}
	info := securityTestInfo()
	if err := m.write(info); err != nil {
		t.Fatal(err)
	}
	if err := writeIdentityFile(identityPath(info.PID), info.Token); err != nil {
		t.Fatal(err)
	}
	withProcessStatus(t, processUnverifiable)

	if _, err := m.Status(); !errors.Is(err, ErrGatewayUnavailable) {
		t.Fatalf("Status error = %v, want ErrGatewayUnavailable", err)
	}
	if _, err := m.Connection(); !errors.Is(err, ErrGatewayUnavailable) {
		t.Fatalf("Connection error = %v, want ErrGatewayUnavailable", err)
	}
	if _, err := m.Start(context.Background()); !errors.Is(err, ErrGatewayUnavailable) {
		t.Fatalf("Start error = %v, want ErrGatewayUnavailable", err)
	}
	if err := m.Stop(context.Background()); !errors.Is(err, ErrGatewayUnavailable) {
		t.Fatalf("Stop error = %v, want ErrGatewayUnavailable", err)
	}
	assertStoredInfo(t, m, info)
}

func TestLiveGatewayWithUnverifiableIdentityIsNeverReplaced(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, info Info)
	}{
		{
			name: "missing identity",
			setup: func(t *testing.T, info Info) {
				_ = os.Remove(identityPath(info.PID))
			},
		},
		{
			name: "mismatched identity",
			setup: func(t *testing.T, info Info) {
				if err := writeIdentityFile(identityPath(info.PID), strings.Repeat("w", 32)); err != nil {
					t.Fatal(err)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &Manager{Dir: filepath.Join(t.TempDir(), "gateway")}
			info := securityTestInfo()
			if err := m.write(info); err != nil {
				t.Fatal(err)
			}
			tc.setup(t, info)
			t.Cleanup(func() { _ = os.Remove(identityPath(info.PID)) })
			withProcessStatus(t, processAlive)

			if _, err := m.Start(context.Background()); !errors.Is(err, ErrGatewayUnavailable) {
				t.Fatalf("Start error = %v, want ErrGatewayUnavailable", err)
			}
			if err := m.Stop(context.Background()); !errors.Is(err, ErrGatewayUnavailable) {
				t.Fatalf("Stop error = %v, want ErrGatewayUnavailable", err)
			}
			assertStoredInfo(t, m, info)
		})
	}
}

func TestStartIgnoresStaleIdentityForRecycledPID(t *testing.T) {
	m := &Manager{
		Dir:        filepath.Join(t.TempDir(), "gateway"),
		Executable: filepath.Join(t.TempDir(), "missing-featheragent"),
	}
	info := securityTestInfo()
	if err := m.write(info); err != nil {
		t.Fatal(err)
	}
	identity := identityPath(os.Getpid())
	t.Cleanup(func() { _ = os.Remove(identity) })
	if err := writeIdentityFile(identity, strings.Repeat("s", 32)); err != nil {
		t.Fatal(err)
	}
	withProcessStatus(t, processDead)

	if _, err := m.Start(context.Background()); err == nil || strings.Contains(err.Error(), "already registered as a gateway") {
		t.Fatalf("Start error = %v, want stale PID identity to be ignored and launch to fail", err)
	}
	if _, err := os.Stat(identity); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale identity for reused PID was not removed: %v", err)
	}
}

func TestConfirmedDeadGatewayCleansStaleMetadata(t *testing.T) {
	m := &Manager{Dir: filepath.Join(t.TempDir(), "gateway")}
	info := securityTestInfo()
	withProcessStatus(t, processDead)
	identity := identityPath(info.PID)
	t.Cleanup(func() { _ = os.Remove(identity) })
	writeStale := func() {
		t.Helper()
		if err := m.write(info); err != nil {
			t.Fatal(err)
		}
		if err := writeIdentityFile(identity, info.Token); err != nil {
			t.Fatal(err)
		}
	}
	assertClean := func(operation string) {
		t.Helper()
		p, _, _ := m.paths()
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s did not remove stale metadata: %v", operation, err)
		}
		if _, err := os.Stat(identity); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s did not remove stale identity: %v", operation, err)
		}
	}

	writeStale()
	status, err := m.Status()
	if err != nil || status.Running {
		t.Fatalf("Status = %+v, %v; want stopped without error", status, err)
	}
	assertClean("Status")

	writeStale()
	if _, err := m.Connection(); !errors.Is(err, ErrGatewayNotRunning) {
		t.Fatalf("Connection error = %v, want ErrGatewayNotRunning", err)
	}
	assertClean("Connection")

	writeStale()
	if err := m.Stop(context.Background()); err != nil {
		t.Fatalf("Stop error = %v", err)
	}
	assertClean("Stop")
}
