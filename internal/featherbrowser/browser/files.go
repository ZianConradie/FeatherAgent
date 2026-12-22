package browser

import (
	"context"
	"errors"
	"os"
	"runtime"
	"strings"
)

func writeDownload(ctx context.Context, dir, name string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if dir == "" || name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\:\x00") ||
		strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return ErrAction
	}
	base := strings.ToUpper(strings.SplitN(name, ".", 2)[0])
	if base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" ||
		len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '1' && base[3] <= '9' {
		return ErrAction
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || runtime.GOOS != "windows" && info.Mode().Perm()&0022 != 0 {
		return errors.New("download directory must be a trusted real directory")
	}
	// Anchor operations to the directory that was checked, so a rename or
	// symlink substitution cannot redirect the write after validation.
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		return ErrAction
	}
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	for len(data) > 0 && err == nil {
		if err = ctx.Err(); err != nil {
			break
		}
		n := min(len(data), 64<<10)
		var written int
		written, err = f.Write(data[:n])
		data = data[written:]
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		_ = root.Remove(name)
	}
	return err
}
