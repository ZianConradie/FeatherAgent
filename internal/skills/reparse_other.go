//go:build !windows

package skills

import "os"

func isReparsePoint(_ string, _ os.FileInfo) bool {
	return false
}
