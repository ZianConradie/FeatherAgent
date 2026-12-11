//go:build !windows

package config

import (
	"fmt"
	"os"
)

func SecureCredentialFile(string) error { return nil }

func verifyCredentialSecurity(path string, info os.FileInfo) error {
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Errorf("credentials file %s is accessible by group or others (mode %04o); run chmod 600 %s", path, perm, path)
	}
	return nil
}
