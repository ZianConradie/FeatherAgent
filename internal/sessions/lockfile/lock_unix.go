//go:build !windows

package lockfile

import (
	"golang.org/x/sys/unix"
	"os"
)

func Lock(f *os.File) error   { return unix.Flock(int(f.Fd()), unix.LOCK_EX) }
func Unlock(f *os.File) error { return unix.Flock(int(f.Fd()), unix.LOCK_UN) }
