package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeExecutable(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func packagingFixture(t *testing.T, appVersion, rtkVersion string) string {
	t.Helper()
	root := t.TempDir()
	packDist, err := os.ReadFile(filepath.Join("..", "..", "pack-dist.sh"))
	if err != nil {
		t.Fatal(err)
	}
	writeExecutable(t, filepath.Join(root, "pack-dist.sh"), string(packDist))
	writeFile(t, filepath.Join(root, "cmd", "featheragent", "main.go"),
		"package main\n\nconst version = \""+appVersion+"\"\n")
	writeExecutable(t, filepath.Join(root, "bin", "featheragent"),
		"#!/usr/bin/env bash\nif [ \"${1:-}\" = --version ]; then printf '%s\\n' \""+appVersion+"\"; exit 0; fi\nexit 0\n")
	writeExecutable(t, filepath.Join(root, "integrations", "rtk", "target", "release", "feather-rtk"),
		"#!/usr/bin/env bash\nif [ \"${1:-}\" = --version ]; then printf 'feather-rtk %s\\n' \""+rtkVersion+"\"; exit 0; fi\nexit 0\n")
	writeFile(t, filepath.Join(root, "integrations", "rtk", "Cargo.toml"),
		"[workspace]\nmembers = [\".\"]\n\n[package]\nname = \"feather-rtk\"\nversion = \""+rtkVersion+"\"\n")
	writeFile(t, filepath.Join(root, "integrations", "rtk", "LICENSE"), "rtk license\n")
	writeFile(t, filepath.Join(root, "integrations", "rtk", "ATTRIBUTION.md"), "rtk attribution\n")
	for _, rel := range []string{
		"integrations/ddgs/ddgs_bridge.py",
		"integrations/ddgs/requirements.txt",
		"integrations/ddgs/requirements.lock",
		"integrations/ddgs/setup.sh",
		"integrations/ddgs/.venv/bin/python",
	} {
		writeFile(t, filepath.Join(root, rel), "fixture\n")
	}
	for _, rel := range []string{
		"internal/skills/bundled/featheragent/SKILL.md",
		"LICENSE",
		"THIRD_PARTY_NOTICES.md",
		"internal/featherbrowser/LICENSE",
		"internal/featherbrowser/THIRD_PARTY_NOTICES.md",
		"internal/featherbrowser/UPSTREAM.md",
		"internal/featherbrowser/licenses/BurntSushi-toml-COPYING.txt",
		"README.md",
		"SERVICE.md",
		"PROTOCOL.md",
		"RELEASE_NOTES_v0.9.0.md",
		"RELEASE_NOTES_v0.7.0.md",
		"RELEASE_NOTES_v0.6.1.md",
		"RELEASE_NOTES_v0.6.0.md",
		"LIVE_BENCHMARK.md",
		"TOKEN_BENCHMARK.md",
		"TUI_BENCHMARK.md",
		"CHANGELOG.md",
	} {
		writeFile(t, filepath.Join(root, rel), "fixture\n")
	}
	return root
}

func runPackDist(t *testing.T, root string) (string, error) {
	t.Helper()
	cmd := exec.Command("bash", filepath.Join(root, "pack-dist.sh"))
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestWindowsPowerShellScriptsSupportParamDefaults(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows PowerShell compatibility check")
	}
	powershell, err := exec.LookPath("powershell.exe")
	if err != nil {
		t.Skipf("Windows PowerShell unavailable: %v", err)
	}
	scripts, err := filepath.Glob(filepath.Join("..", "..", "packaging", "windows", "*.ps1"))
	if err != nil || len(scripts) == 0 {
		t.Fatalf("packaging scripts not found: %v", err)
	}
	for _, script := range scripts {
		data, err := os.ReadFile(script)
		if err != nil {
			t.Fatal(err)
		}
		inParam := false
		for _, line := range strings.Split(string(data), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "param(") {
				inParam = true
			}
			if inParam && strings.Contains(trimmed, "$PSScriptRoot") {
				t.Fatalf("%s evaluates $PSScriptRoot in a param default, which Windows PowerShell 5.1 leaves empty", filepath.Base(script))
			}
			if inParam && trimmed == ")" {
				inParam = false
			} else if inParam && strings.HasSuffix(trimmed, ")") {
				inParam = false
			}
			// Windows PowerShell 5.1 strips embedded double quotes from
			// single-quoted native arguments, so Python -c code must not rely
			// on that pattern.
			if strings.Contains(line, "-c '") && strings.Contains(line, `"`) {
				t.Fatalf("%s passes embedded double quotes through a single-quoted native argument", filepath.Base(script))
			}
		}
	}

	// Reproduce Windows PowerShell 5.1 invoking the packaged-style script with
	// its default VenvPath. A fake interpreter keeps provisioning offline while
	// exercising parameter binding and the interpreter validation error path.
	root := t.TempDir()
	data, err := os.ReadFile(filepath.Join("..", "..", "packaging", "windows", "setup-ddgs.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(root, "setup.ps1")
	writeFile(t, script, string(data))
	fakePython := filepath.Join(root, "python.cmd")
	writeFile(t, fakePython, "@exit /b 1\r\n")
	cmd := exec.Command(powershell, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script)
	cmd.Env = append(os.Environ(), "FEATHERAGENT_DDGS_PYTHON="+fakePython)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("setup script unexpectedly succeeded with failing interpreter:\n%s", out)
	}
	if strings.Contains(string(out), "Cannot bind argument") || !strings.Contains(string(out), "Python 3.10+ is required") {
		t.Fatalf("unexpected setup script failure:\n%s", out)
	}
}

func TestPackDistRejectsStaleBinaryVersions(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux distribution packaging helper is Linux-specific")
	}
	for _, cc := range []string{"bash", "awk", "tar", "sha256sum", "du"} {
		if _, err := exec.LookPath(cc); err != nil {
			t.Skipf("%s unavailable: %v", cc, err)
		}
	}

	t.Run("stale application binary", func(t *testing.T) {
		root := packagingFixture(t, "v0.9.0", "0.1.0")
		sentinel := filepath.Join(root, "dist", "featheragent", "sentinel")
		writeFile(t, sentinel, "keep")
		writeFile(t, filepath.Join(root, "cmd", "featheragent", "main.go"),
			"package main\n\nconst version = \"v0.9.0\"\n")
		writeExecutable(t, filepath.Join(root, "bin", "featheragent"),
			"#!/usr/bin/env bash\nprintf '%s\\n' v0.5.0\n")

		out, err := runPackDist(t, root)
		if err == nil {
			t.Fatalf("pack-dist succeeded with stale featheragent binary:\n%s", out)
		}
		if !strings.Contains(out, "v0.5.0") || !strings.Contains(out, "v0.9.0") {
			t.Fatalf("version mismatch diagnostic missing versions:\n%s", out)
		}
		if data, readErr := os.ReadFile(sentinel); readErr != nil || string(data) != "keep" {
			t.Fatalf("failed packaging replaced existing distribution: %v %q", readErr, data)
		}
	})

	t.Run("stale RTK binary", func(t *testing.T) {
		root := packagingFixture(t, "v0.9.0", "0.1.0")
		writeExecutable(t, filepath.Join(root, "integrations", "rtk", "target", "release", "feather-rtk"),
			"#!/usr/bin/env bash\nprintf '%s\\n' 'feather-rtk 0.0.9'\n")

		out, err := runPackDist(t, root)
		if err == nil {
			t.Fatalf("pack-dist succeeded with stale feather-rtk binary:\n%s", out)
		}
		if !strings.Contains(out, "feather-rtk 0.0.9") || !strings.Contains(out, "feather-rtk 0.1.0") {
			t.Fatalf("RTK version mismatch diagnostic missing versions:\n%s", out)
		}
	})

	t.Run("matching versions package and validate", func(t *testing.T) {
		root := packagingFixture(t, "v0.9.0", "0.1.0")
		out, err := runPackDist(t, root)
		if err != nil {
			t.Fatalf("pack-dist failed for matching versions: %v\n%s", err, out)
		}
		if _, err := os.Stat(filepath.Join(root, "dist", "featheragent-arch-x86_64.tar.gz")); err != nil {
			t.Fatalf("archive missing: %v", err)
		}
		if _, err := os.Stat(filepath.Join(root, "dist", "featheragent-arch-x86_64.tar.gz.sha256")); err != nil {
			t.Fatalf("checksum missing: %v", err)
		}
		for _, rel := range []string{
			"THIRD_PARTY_NOTICES.md",
			"uninstall.sh",
			"share/licenses/featherbrowser/LICENSE",
			"share/licenses/featherbrowser/THIRD_PARTY_NOTICES.md",
			"share/licenses/featherbrowser/licenses/BurntSushi-toml-COPYING.txt",
		} {
			if _, err := os.Stat(filepath.Join(root, "dist", "featheragent", rel)); err != nil {
				t.Fatalf("packaged notice %s missing: %v", rel, err)
			}
		}
		version, err := exec.Command(filepath.Join(root, "dist", "featheragent", "bin", "featheragent"), "--version").CombinedOutput()
		if err != nil || strings.TrimSpace(string(version)) != "v0.9.0" {
			t.Fatalf("packaged version = %q, %v", version, err)
		}
	})
}

func TestMacInstallerKeepsUserDataOnCopyFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bash installer")
	}
	build, err := os.ReadFile(filepath.Join("..", "..", "packaging", "macos", "build.sh"))
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(build), "<<'INSTALL'\n")
	if !ok {
		t.Fatal("missing installer template")
	}
	script, _, ok := strings.Cut(rest, "\nINSTALL\n")
	if !ok {
		t.Fatal("unterminated installer template")
	}
	root := t.TempDir()
	installer := filepath.Join(root, "install.sh")
	writeExecutable(t, installer, script)
	fakeBin := filepath.Join(root, "bin")
	if err := os.MkdirAll(fakeBin, 0755); err != nil {
		t.Fatal(err)
	}
	writeExecutable(t, filepath.Join(fakeBin, "cp"), "#!/bin/sh\nexit 1\n")
	prefix := filepath.Join(root, "prefix")
	data := filepath.Join(prefix, "lib", "featheragent", "sessions", "saved")
	if err := os.MkdirAll(filepath.Dir(data), 0755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, data, "keep")
	cmd := exec.Command("bash", installer)
	cmd.Env = append(os.Environ(), "FEATHERAGENT_PREFIX="+prefix, "PATH="+fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("installer unexpectedly succeeded: %s", out)
	}
	if got, err := os.ReadFile(data); err != nil || string(got) != "keep" {
		t.Fatalf("user data lost after failed upgrade: %q %v", got, err)
	}
}
