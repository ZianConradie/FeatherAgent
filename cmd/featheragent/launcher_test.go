package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// launcherFromPackaging extracts the generated distribution wrapper so the
// test exercises the exact script users install.
func launcherFromPackaging(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate test source")
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "..", "pack-dist.sh"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(data), "\n")
	start := -1
	for i, line := range lines {
		if strings.Contains(line, "<<'WRAP'") {
			start = i + 1
			break
		}
	}
	if start == -1 {
		t.Fatal("pack-dist.sh has no launcher heredoc")
	}
	for end := start; end < len(lines); end++ {
		if strings.TrimSpace(lines[end]) == "WRAP" {
			return strings.Join(lines[start:end], "\n") + "\n"
		}
	}
	t.Fatal("pack-dist.sh launcher heredoc is unterminated")
	return ""
}

func TestDistributionLauncherDoesNotSourceCredentials(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Run("Windows native launcher", testWindowsLauncherDoesNotSourceCredentials)
		return
	}
	prefix := t.TempDir()
	binDir := filepath.Join(prefix, "bin")
	rootBin := filepath.Join(prefix, "lib", "featheragent", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(rootBin, 0o755); err != nil {
		t.Fatal(err)
	}

	// The real binary loads credentials.sh through config.LoadCredentialFile.
	// This stub records what the wrapper handed it.
	output := filepath.Join(t.TempDir(), "output")
	stub := "#!/usr/bin/env bash\nprintf '%s\\n' \"${FEATHER_TEST:-unset}\" > \"$OUT\"\nprintf '%s\\n' \"$@\" >> \"$OUT\"\n"
	if err := os.WriteFile(filepath.Join(rootBin, "featheragent"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "featheragent"), []byte(launcherFromPackaging(t)), 0o755); err != nil {
		t.Fatal(err)
	}

	configHome := t.TempDir()
	credentialDir := filepath.Join(configHome, "featheragent")
	if err := os.MkdirAll(credentialDir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "sourced")
	credentials := "touch " + marker + "\nexport FEATHER_TEST='from-file'\n"
	if err := os.WriteFile(filepath.Join(credentialDir, "credentials.sh"), []byte(credentials), 0o600); err != nil {
		t.Fatal(err)
	}

	launcher := filepath.Join(binDir, "featheragent")
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		bash, err := exec.LookPath("bash.exe")
		if err != nil {
			bash, err = exec.LookPath("bash")
		}
		if err != nil {
			t.Fatalf("Git Bash required for testing Unix distribution wrapper: %v", err)
		}
		cmd = exec.Command(bash, launcher, "arg one")
	} else {
		cmd = exec.Command(launcher, "arg one")
	}
	cmd.Env = append(os.Environ(),
		"HOME="+t.TempDir(),
		"FEATHERAGENT_CONFIG_HOME="+configHome,
		"FEATHER_TEST=from-environment",
		"OUT="+output,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("launcher failed: %v\n%s", err, out)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("launcher sourced credentials.sh in its own shell")
	}
	data, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(got) != 2 || got[0] != "from-environment" || got[1] != "arg one" {
		t.Fatalf("launcher environment/arguments = %q, want inherited env and forwarded args", got)
	}
}

func testWindowsLauncherDoesNotSourceCredentials(t *testing.T) {
	root := t.TempDir()
	launcher := filepath.Join(root, "featheragent.cmd")
	child := filepath.Join(root, "child.cmd")
	output := filepath.Join(root, "launcher-output.txt")
	credentialMarker := filepath.Join(root, "credentials-were-sourced")
	// The native distribution entrypoint forwards arguments/environment to its
	// executable without sourcing the Unix credentials.sh file.
	childBody := "@echo off\r\necho %FEATHER_TEST%>\"%OUT%\"\r\n>>\"%OUT%\" echo %1\r\n"
	launcherBody := "@echo off\r\ncall \"" + child + "\" %*\r\n"
	if err := os.WriteFile(child, []byte(childBody), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(launcher, []byte(launcherBody), 0600); err != nil {
		t.Fatal(err)
	}
	configHome := t.TempDir()
	credDir := filepath.Join(configHome, "featheragent")
	if err := os.MkdirAll(credDir, 0700); err != nil {
		t.Fatal(err)
	}
	credentials := "@echo sourced>\"" + credentialMarker + "\"\r\n"
	if err := os.WriteFile(filepath.Join(credDir, "credentials.ps1"), []byte(credentials), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("cmd.exe", "/d", "/c", launcher, "arg one")
	cmd.Env = append(os.Environ(), "FEATHERAGENT_CONFIG_HOME="+configHome, "FEATHER_TEST=from-environment", "OUT="+output)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Windows launcher fixture failed: %v\n%s", err, out)
	}
	data, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "from-environment") || !strings.Contains(string(data), "arg one") {
		t.Fatalf("launcher env/args = %q", data)
	}
	if _, err := os.Stat(credentialMarker); err == nil {
		t.Fatal("Windows launcher sourced credential fixture")
	}
}
