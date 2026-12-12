package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDDGSSetupUsesTargetVirtualenvPythonPath(t *testing.T) {
	root := t.TempDir()
	data, err := os.ReadFile(filepath.Join("..", "..", "integrations", "ddgs", "setup.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "Scripts/python.exe") || !strings.Contains(string(data), "bin/python") {
		t.Fatal("provisioner must handle POSIX and Windows venv layouts")
	}
	if runtime.GOOS == "windows" {
		t.Skip("bash provisioner execution is covered on Unix; target layout assertion applies everywhere")
	}
	fake := filepath.Join(root, "python fixture")
	record := filepath.Join(root, "invocations.txt")
	body := `#!/bin/sh
if [ "$1" = "-c" ]; then exit 0; fi
if [ "$1" = "-m" ] && [ "$2" = "venv" ]; then mkdir -p "$3/bin"; cat > "$3/bin/python" <<'EOF'
#!/bin/sh
printf '%s\n' "$*" >> "$PROVISION_LOG"
exit 0
EOF
chmod +x "$3/bin/python"; exit 0; fi
exit 1
`
	if err = os.WriteFile(fake, []byte(body), 0755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", filepath.Join("..", "..", "integrations", "ddgs", "setup.sh"))
	cmd.Env = append(os.Environ(), "PYTHON="+fake, "FEATHERAGENT_DDGS_VENV="+filepath.Join(root, "venv with spaces"), "FEATHERAGENT_DDGS_PYTHON=", "PROVISION_LOG="+record)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("provisioner failed: %v: %s", err, out)
	}
	calls, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(calls), "-m pip install") || !strings.Contains(string(calls), "requirements.lock") {
		t.Fatalf("expected isolated dependency install; calls=%q", calls)
	}
}
