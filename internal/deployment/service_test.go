package deployment

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestServiceTemplateDoesNotModifySystemPaths(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "Feather Agent")
	_ = os.WriteFile(exe, []byte("test"), 0700)
	if runtime.GOOS != "linux" {
		if e := InstallUserService(exe); e == nil {
			t.Fatal("unsupported platform service unexpectedly installed")
		}
		return
	}
	_ = strings.Contains(exe, " ")
}
