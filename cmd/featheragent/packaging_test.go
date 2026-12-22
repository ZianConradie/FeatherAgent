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
		root := packagingFixture(t, "v0.6.0", "0.1.0")
		sentinel := filepath.Join(root, "dist", "featheragent", "sentinel")
		writeFile(t, sentinel, "keep")
		writeFile(t, filepath.Join(root, "cmd", "featheragent", "main.go"),
			"package main\n\nconst version = \"v0.6.0\"\n")
		writeExecutable(t, filepath.Join(root, "bin", "featheragent"),
			"#!/usr/bin/env bash\nprintf '%s\\n' v0.5.0\n")

		out, err := runPackDist(t, root)
		if err == nil {
			t.Fatalf("pack-dist succeeded with stale featheragent binary:\n%s", out)
		}
		if !strings.Contains(out, "v0.5.0") || !strings.Contains(out, "v0.6.0") {
			t.Fatalf("version mismatch diagnostic missing versions:\n%s", out)
		}
		if data, readErr := os.ReadFile(sentinel); readErr != nil || string(data) != "keep" {
			t.Fatalf("failed packaging replaced existing distribution: %v %q", readErr, data)
		}
	})

	t.Run("stale RTK binary", func(t *testing.T) {
		root := packagingFixture(t, "v0.6.0", "0.1.0")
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
		root := packagingFixture(t, "v0.6.0", "0.1.0")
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
			"share/licenses/featherbrowser/LICENSE",
			"share/licenses/featherbrowser/THIRD_PARTY_NOTICES.md",
			"share/licenses/featherbrowser/licenses/BurntSushi-toml-COPYING.txt",
		} {
			if _, err := os.Stat(filepath.Join(root, "dist", "featheragent", rel)); err != nil {
				t.Fatalf("packaged notice %s missing: %v", rel, err)
			}
		}
		version, err := exec.Command(filepath.Join(root, "dist", "featheragent", "bin", "featheragent"), "--version").CombinedOutput()
		if err != nil || strings.TrimSpace(string(version)) != "v0.6.0" {
			t.Fatalf("packaged version = %q, %v", version, err)
		}
	})
}
