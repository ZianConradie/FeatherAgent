package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// LoadCredentials loads the global credentials.sh fragment written by the
// setup wizard so development binaries behave like the installed wrapper. The
// file is private by contract: group- or world-readable files are rejected
// instead of silently trusting a secret that other users can read.
func LoadCredentials() error {
	dir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	return LoadCredentialFile(filepath.Join(dir, "featheragent", "credentials.sh"))
}

// LoadCredentialFile applies export assignments from a shell-style credential
// file to the process environment. Existing environment variables win, so a
// user can always override a stored value without editing the file.
func LoadCredentialFile(path string) error {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("credentials file %s is not a regular file", path)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Errorf("credentials file %s is accessible by group or others (mode %04o); run chmod 600 %s", path, perm, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	for index, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !strings.HasPrefix(line, "export ") {
			return fmt.Errorf("%s:%d: only export NAME=value lines are supported", path, index+1)
		}
		assignment := strings.TrimSpace(strings.TrimPrefix(line, "export "))
		equals := strings.IndexByte(assignment, '=')
		if equals <= 0 {
			return fmt.Errorf("%s:%d: export assignment is missing a name", path, index+1)
		}
		name := assignment[:equals]
		if !validCredentialEnvName(name) {
			return fmt.Errorf("%s:%d: %q is not a valid environment variable name", path, index+1, name)
		}
		value, err := decodeShellValue(assignment[equals+1:])
		if err != nil {
			return fmt.Errorf("%s:%d: %w", path, index+1, err)
		}
		if _, exists := os.LookupEnv(name); exists {
			continue
		}
		if err := os.Setenv(name, value); err != nil {
			return err
		}
	}
	return nil
}

// validCredentialEnvName matches the names the setup wizard can generate.
func validCredentialEnvName(name string) bool {
	if name == "" || name[0] >= '0' && name[0] <= '9' {
		return false
	}
	for i := 0; i < len(name); i++ {
		b := name[i]
		if b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' {
			continue
		}
		return false
	}
	return true
}

// decodeShellValue decodes the single-quoted, double-quoted and backslash
// forms that shellQuote can write. It never invokes a shell.
func decodeShellValue(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	var out strings.Builder
	for i := 0; i < len(raw); {
		switch raw[i] {
		case '\'':
			i++
			start := i
			for i < len(raw) && raw[i] != '\'' {
				i++
			}
			if i >= len(raw) {
				return "", errors.New("unterminated single quote")
			}
			out.WriteString(raw[start:i])
			i++
		case '"':
			i++
			for i < len(raw) && raw[i] != '"' {
				if raw[i] == '\\' && i+1 < len(raw) {
					i++
					switch raw[i] {
					case 'n':
						out.WriteByte('\n')
					case 't':
						out.WriteByte('\t')
					case 'r':
						out.WriteByte('\r')
					default:
						out.WriteByte(raw[i])
					}
					i++
					continue
				}
				out.WriteByte(raw[i])
				i++
			}
			if i >= len(raw) {
				return "", errors.New("unterminated double quote")
			}
			i++
		case '\\':
			if i+1 < len(raw) {
				i++
				out.WriteByte(raw[i])
			}
			i++
		case ' ', '\t':
			i++
		case '#':
			// A comment can only follow a completed assignment; stop here.
			i = len(raw)
		default:
			out.WriteByte(raw[i])
			i++
		}
	}
	return out.String(), nil
}
