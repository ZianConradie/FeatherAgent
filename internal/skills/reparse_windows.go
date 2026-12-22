//go:build windows

package skills

import (
	"os"

	"golang.org/x/sys/windows"
)

// isReparsePoint reports whether path is a symlink, junction, or other
// reparse point. Go's os.FileInfo only exposes symlinks via ModeSymlink on
// Windows, so junctions must be detected through the file attributes.
func isReparsePoint(path string, _ os.FileInfo) bool {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	attrs, err := windows.GetFileAttributes(ptr)
	if err != nil {
		return false
	}
	return attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}
