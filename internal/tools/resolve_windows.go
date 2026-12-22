//go:build windows

package tools

import (
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

// resolveExistingPath returns the canonical path for an existing file or
// directory, following symlinks and reparse points such as junctions.
func resolveExistingPath(path string) (string, error) {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", &os.PathError{Op: "resolve", Path: path, Err: err}
	}
	handle, err := windows.CreateFile(ptr, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", &os.PathError{Op: "resolve", Path: path, Err: err}
	}
	defer windows.CloseHandle(handle)
	for size := 512; ; size *= 2 {
		buf := make([]uint16, size)
		n, err := windows.GetFinalPathNameByHandle(handle, &buf[0], uint32(len(buf)), 0)
		if err != nil {
			if err == syscall.ERROR_INSUFFICIENT_BUFFER || int(n) >= len(buf) {
				continue
			}
			return "", &os.PathError{Op: "resolve", Path: path, Err: err}
		}
		if int(n) >= len(buf) {
			continue
		}
		resolved := windows.UTF16ToString(buf[:n])
		switch {
		case len(resolved) >= 8 && resolved[:8] == `\\?\UNC\`:
			resolved = `\\` + resolved[8:]
		case len(resolved) >= 4 && resolved[:4] == `\\?\`:
			resolved = resolved[4:]
		}
		return filepath.Clean(resolved), nil
	}
}
