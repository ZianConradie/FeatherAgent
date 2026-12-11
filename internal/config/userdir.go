package config

import (
	"os"
	"path/filepath"
)

// UserConfigDir returns the native per-user configuration root, while allowing
// tests and deployments to override it explicitly. Linux's XDG behavior remains
// exactly that of os.UserConfigDir.
func UserConfigDir() (string, error) {
	if override := os.Getenv("FEATHERAGENT_CONFIG_HOME"); override != "" {
		return filepath.Abs(override)
	}
	return os.UserConfigDir()
}
