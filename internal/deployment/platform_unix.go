//go:build !windows

package deployment

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"strconv"
	"syscall"
)

func validateCredentialFile(path string, st os.FileInfo) error {
	return validatePrivateFile(path, st, "gateway credential")
}

func validateIdentityFile(path string, st os.FileInfo) error {
	return validatePrivateFile(path, st, "gateway identity")
}

func validatePrivateFile(_ string, st os.FileInfo, kind string) error {
	if st.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("%s file permissions are too broad", kind)
	}
	u, ue := user.Current()
	if ue == nil {
		if sys, ok := st.Sys().(*syscall.Stat_t); ok && int(sys.Uid) != atoi(u.Uid) {
			return fmt.Errorf("%s belongs to another user", kind)
		}
	}
	return nil
}

func securePrivateFile(path string) error {
	return os.Chmod(path, 0600)
}

func checkProcess(pid int) processStatus {
	if pid < 1 {
		return processDead
	}
	p, e := os.FindProcess(pid)
	if e != nil {
		if errors.Is(e, os.ErrProcessDone) {
			return processDead
		}
		return processUnverifiable
	}
	e = p.Signal(syscall.Signal(0))
	switch {
	case e == nil:
		return processAlive
	case errors.Is(e, syscall.ESRCH), errors.Is(e, os.ErrProcessDone):
		return processDead
	case errors.Is(e, syscall.EPERM):
		return processUnverifiable
	default:
		return processUnverifiable
	}
}

func killProcess(pid int) error {
	p, e := os.FindProcess(pid)
	if e != nil {
		return e
	}
	return p.Signal(syscall.SIGTERM)
}

func detachedSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

func atoi(s string) int { n, _ := strconv.Atoi(s); return n }
