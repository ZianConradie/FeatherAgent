package deployment

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/featheragent/featheragent/internal/transport"
)

func compatibilityServer(t *testing.T, compatibility int, status int) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/hello" {
			http.NotFound(w, r)
			return
		}
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version": transport.Version,
			"result":  transport.Hello{Protocol: transport.Version, Compatibility: compatibility},
		})
	}))
	t.Cleanup(server.Close)
	return server
}

func writeGatewayIdentity(t *testing.T, pid int, token string) {
	t.Helper()
	path := filepath.Join(os.TempDir(), "featheragent-gateway-"+strconv.Itoa(pid)+".identity")
	if err := os.WriteFile(path, []byte(token), 0600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(path) })
}

func liveTestProcess(t *testing.T) *exec.Cmd {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX signal liveness check required")
	}
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return cmd
}

func TestProbeAcceptsMatchingCompatibility(t *testing.T) {
	server := compatibilityServer(t, transport.Compatibility, http.StatusOK)
	m := &Manager{Dir: t.TempDir()}
	info := Info{PID: os.Getpid(), URL: server.URL, Token: strings.Repeat("t", 32), Protocol: transport.Version}
	if err := m.probe(info); err != nil {
		t.Fatal(err)
	}
}

func TestProbeRejectsOlderOrDifferentCompatibility(t *testing.T) {
	for name, server := range map[string]*httptest.Server{
		"missing handshake": compatibilityServer(t, 0, http.StatusNotFound),
		"older contract":    compatibilityServer(t, transport.Compatibility-1, http.StatusOK),
	} {
		t.Run(name, func(t *testing.T) {
			m := &Manager{Dir: t.TempDir()}
			info := Info{PID: os.Getpid(), URL: server.URL, Token: strings.Repeat("t", 32), Protocol: transport.Version}
			err := m.probe(info)
			if !errors.Is(err, ErrGatewayIncompatible) {
				t.Fatalf("probe error = %v, want ErrGatewayIncompatible", err)
			}
		})
	}
}

func TestStartRefusesIncompatibleLiveGatewayWithoutTerminatingIt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX liveness check required")
	}
	process := liveTestProcess(t)
	token := strings.Repeat("t", 32)
	writeGatewayIdentity(t, process.Process.Pid, token)
	server := compatibilityServer(t, 0, http.StatusNotFound)

	m := &Manager{Dir: t.TempDir()}
	info := Info{PID: process.Process.Pid, URL: server.URL, Token: token, Protocol: transport.Version}
	if err := m.write(info); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Start(context.Background()); !errors.Is(err, ErrGatewayIncompatible) {
		t.Fatalf("Start error = %v, want ErrGatewayIncompatible", err)
	}
	if !processAlive(process.Process.Pid) {
		t.Fatal("incompatible gateway process was terminated")
	}
	stored, err := m.load()
	if err != nil || stored.Token != token || stored.PID != process.Process.Pid {
		t.Fatalf("connection metadata was replaced: %+v %v", stored, err)
	}
}

func TestConnectionErrorsExplainIncompatibleGatewayWithoutRestart(t *testing.T) {
	process := liveTestProcess(t)
	token := strings.Repeat("t", 32)
	writeGatewayIdentity(t, process.Process.Pid, token)
	server := compatibilityServer(t, 0, http.StatusNotFound)

	m := &Manager{Dir: t.TempDir()}
	if err := m.write(Info{PID: process.Process.Pid, URL: server.URL, Token: token, Protocol: transport.Version}); err != nil {
		t.Fatal(err)
	}
	_, err := m.Connection()
	if !errors.Is(err, ErrGatewayIncompatible) {
		t.Fatalf("Connection error = %v, want ErrGatewayIncompatible", err)
	}
	if !strings.Contains(err.Error(), "left running") {
		t.Fatalf("error is not actionable: %v", err)
	}
	if !processAlive(process.Process.Pid) {
		t.Fatal("incompatible gateway process was terminated")
	}
}

func TestConnectionReportsMissingGatewayAsNotRunning(t *testing.T) {
	m := &Manager{Dir: t.TempDir()}
	_, err := m.Connection()
	if !errors.Is(err, ErrGatewayNotRunning) {
		t.Fatalf("Connection error = %v, want ErrGatewayNotRunning", err)
	}
}
