package deployment

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// InstallUserService writes a per-user unit after explicit caller request.
// It never modifies system-wide service configuration.
func InstallUserService(executable string) error {
	if runtime.GOOS != "linux" {
		return errors.New("native service installation is currently supported only for Linux systemd user services")
	}
	if _, e := exec.LookPath("systemctl"); e != nil {
		return errors.New("systemctl is not available")
	}
	home, e := os.UserHomeDir()
	if e != nil {
		return e
	}
	dir := filepath.Join(home, ".config", "systemd", "user")
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	exe, e := filepath.Abs(executable)
	if e != nil {
		return e
	}
	content := fmt.Sprintf("[Unit]\nDescription=FeatherAgent local gateway\nAfter=default.target\n\n[Service]\nType=simple\nExecStart=%s --gateway-service\nRestart=on-failure\nRestartSec=2\n\n[Install]\nWantedBy=default.target\n", escapeUnit(exe))
	p := filepath.Join(dir, "featheragent-gateway.service")
	if e = os.WriteFile(p, []byte(content), 0600); e != nil {
		return e
	}
	if out, e := exec.Command("systemctl", "--user", "daemon-reload").CombinedOutput(); e != nil {
		return fmt.Errorf("systemd daemon-reload: %s", strings.TrimSpace(string(out)))
	}
	return nil
}
func RemoveUserService() error {
	if runtime.GOOS != "linux" {
		return errors.New("native service management is currently supported only on Linux")
	}
	home, e := os.UserHomeDir()
	if e != nil {
		return e
	}
	p := filepath.Join(home, ".config", "systemd", "user", "featheragent-gateway.service")
	if e = os.Remove(p); e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	out, e := exec.Command("systemctl", "--user", "daemon-reload").CombinedOutput()
	if e != nil {
		return fmt.Errorf("systemd daemon-reload: %s", strings.TrimSpace(string(out)))
	}
	return nil
}
func escapeUnit(s string) string { return "\"" + strings.ReplaceAll(s, "\"", "\\\"") + "\"" }
