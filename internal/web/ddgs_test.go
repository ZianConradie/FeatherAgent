package web

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestNewDDGSResolvedFromExecutableInstallationPath(t *testing.T) {
	// t.TempDir is unique per run, so this fake installation layout can never
	// collide with leftovers from earlier runs.
	root := t.TempDir()
	integrationsDDGS := filepath.Join(root, "integrations", "ddgs", ".venv", "bin")
	if err := os.MkdirAll(integrationsDDGS, 0o755); err != nil {
		t.Fatal(err)
	}
	python := filepath.Join(integrationsDDGS, "python")
	script := filepath.Join(root, "integrations", "ddgs", "ddgs_bridge.py")
	if tmpf, err := os.Create(python); err != nil {
		t.Fatal(err)
	} else {
		tmpf.Close()
	}
	if tmpf, err := os.Create(script); err != nil {
		t.Fatal(err)
	} else {
		tmpf.Close()
	}

	executable := filepath.Join(root, "bin", "featheragent")
	if err := os.MkdirAll(filepath.Dir(executable), 0o755); err != nil {
		t.Fatal(err)
	}
	if tmpf, err := os.Create(executable); err != nil {
		t.Fatal(err)
	} else {
		tmpf.Close()
	}

	searcher := newDDGS("", executable, envOf(""))
	if !sameCanonicalPath(searcher.Python, python) {
		t.Errorf("expected Python=%q; got %q", python, searcher.Python)
	}
	if !sameCanonicalPath(searcher.Script, script) {
		t.Errorf("expected Script=%q; got %q", script, searcher.Script)
	}
}

func TestNewDDGSDiscoversWindowsVirtualenvLayout(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "integrations", "ddgs", ".venv", "Scripts")
	if err := os.MkdirAll(bin, 0755); err != nil {
		t.Fatal(err)
	}
	python := filepath.Join(bin, "python.exe")
	script := filepath.Join(root, "integrations", "ddgs", "ddgs_bridge.py")
	createFile(t, python)
	createFile(t, script)
	executable := filepath.Join(root, "bin", "featheragent.exe")
	if err := os.MkdirAll(filepath.Dir(executable), 0755); err != nil {
		t.Fatal(err)
	}
	createFile(t, executable)
	searcher := newDDGS("", executable, envOf(""))
	if !sameCanonicalPath(searcher.Python, python) || !sameCanonicalPath(searcher.Script, script) {
		t.Fatalf("Windows venv layout not discovered: python=%q script=%q", searcher.Python, searcher.Script)
	}
}

func TestNewDDGSEmptyWhenNoTrustedInstallationPath(t *testing.T) {
	searcher := newDDGS("", "", envOf(""))
	if searcher.Python != "" {
		t.Errorf("expected empty Python; got %q", searcher.Python)
	}
	if searcher.Script != "" {
		t.Errorf("expected empty Script; got %q", searcher.Script)
	}
}

func TestNewDDGSDiscoversBridgeBesideConfiguredPythonOutsideExecutableTree(t *testing.T) {
	// A binary copied outside the checkout (for example /tmp/featheragent) has
	// no integrations tree above it. The explicitly configured interpreter
	// still identifies the bridge that ships beside its virtual environment.
	install := t.TempDir()
	python := filepath.Join(install, "share", "ddgs", ".venv", "bin", "python")
	script := filepath.Join(install, "share", "ddgs", "ddgs_bridge.py")
	if err := os.MkdirAll(filepath.Dir(python), 0o755); err != nil {
		t.Fatal(err)
	}
	createFile(t, python)
	createFile(t, script)

	outside := t.TempDir()
	executable := filepath.Join(outside, "featheragent")
	createFile(t, executable)

	searcher := newDDGS(python, executable, envOf(""))
	if !sameCanonicalPath(searcher.Python, python) {
		t.Errorf("expected configured Python=%q; got %q", python, searcher.Python)
	}
	if !sameCanonicalPath(searcher.Script, script) {
		t.Errorf("expected bridge beside configured Python=%q; got %q", script, searcher.Script)
	}
	if err := searcher.Available(); err != nil {
		t.Fatalf("searcher unavailable: %v", err)
	}
}

func TestNewDDGSDiscoversDistributionLayoutFromExecutable(t *testing.T) {
	root := t.TempDir()
	python := filepath.Join(root, "share", "ddgs", ".venv", "bin", "python")
	script := filepath.Join(root, "share", "ddgs", "ddgs_bridge.py")
	if err := os.MkdirAll(filepath.Dir(python), 0o755); err != nil {
		t.Fatal(err)
	}
	createFile(t, python)
	createFile(t, script)
	executable := filepath.Join(root, "bin", "featheragent")
	if err := os.MkdirAll(filepath.Dir(executable), 0o755); err != nil {
		t.Fatal(err)
	}
	createFile(t, executable)

	searcher := newDDGS("", executable, envOf(""))
	if !sameCanonicalPath(searcher.Python, python) || !sameCanonicalPath(searcher.Script, script) {
		t.Fatalf("distribution layout not discovered: python=%q script=%q", searcher.Python, searcher.Script)
	}
}

func TestDDGSAvailabilityDiagnosticsNameResolvedPaths(t *testing.T) {
	searcher := newDDGS("", "", envOf(""))
	err := searcher.Available()
	if err == nil {
		t.Fatal("empty searcher reported itself as available")
	}
	for _, expected := range []string{"python=", "script=", "FEATHERAGENT_DDGS_PYTHON", "FEATHERAGENT_DDGS_SCRIPT"} {
		if !strings.Contains(err.Error(), expected) {
			t.Fatalf("diagnostic %q lacks %q", err, expected)
		}
	}
}

func TestNewDDGSRespectsEnvironmentOverrides(t *testing.T) {
	root := t.TempDir()
	python := filepath.Join(root, "override_python")
	script := filepath.Join(root, "override_bridge.py")
	createFile(t, python)
	createFile(t, script)

	// The stub must be keyed by the real variable names: anything else is
	// never looked up by newDDGS.
	searcher := newDDGS("", "", envOf("FEATHERAGENT_DDGS_PYTHON="+python, "FEATHERAGENT_DDGS_SCRIPT="+script))
	if !sameCanonicalPath(searcher.Python, python) {
		t.Errorf("expected env Python=%q; got %q", python, searcher.Python)
	}
	if !sameCanonicalPath(searcher.Script, script) {
		t.Errorf("expected env Script=%q; got %q", script, searcher.Script)
	}
}

func TestNewDDGSDoesNotDiscoverFromWorkingDirectory(t *testing.T) {
	// A complete DDGS layout in the working directory is an untrusted project
	// checkout: it must never be picked up just because the process runs there.
	project := t.TempDir()
	python := filepath.Join(project, "integrations", "ddgs", ".venv", "bin", "python")
	script := filepath.Join(project, "integrations", "ddgs", "ddgs_bridge.py")
	if err := os.MkdirAll(filepath.Dir(python), 0o755); err != nil {
		t.Fatal(err)
	}
	createFile(t, python)
	createFile(t, script)
	t.Chdir(project)

	// The executable lives in a separate tree with no DDGS layout anywhere in
	// its ancestry, so the trusted search finds nothing at all.
	execRoot := t.TempDir()
	executable := filepath.Join(execRoot, "bin", "featheragent")
	if err := os.MkdirAll(filepath.Dir(executable), 0o755); err != nil {
		t.Fatal(err)
	}
	createFile(t, executable)

	searcher := newDDGS("", executable, envOf(""))
	// The working directory is deliberately never searched.
	if searcher.Python != "" {
		t.Errorf("working directory leaked into discovery; got Python=%q", searcher.Python)
	}
	if searcher.Script != "" {
		t.Errorf("working directory leaked into discovery; got Script=%q", searcher.Script)
	}
}

func TestNewDDGSIgnoresWorldWritableInstallationDirectory(t *testing.T) {
	// A bridge planted in a world-writable directory can have been written by
	// any local user, so such a directory is never a trusted installation path.
	root := t.TempDir()
	python := filepath.Join(root, "integrations", "ddgs", ".venv", "bin", "python")
	script := filepath.Join(root, "integrations", "ddgs", "ddgs_bridge.py")
	if err := os.MkdirAll(filepath.Dir(python), 0o755); err != nil {
		t.Fatal(err)
	}
	createFile(t, python)
	createFile(t, script)
	executable := filepath.Join(root, "bin", "featheragent")
	if err := os.MkdirAll(filepath.Dir(executable), 0o755); err != nil {
		t.Fatal(err)
	}
	createFile(t, executable)
	if runtime.GOOS == "windows" {
		t.Skip("Unix mode-bit trust fixture is covered on Unix; Windows ACL trust policy is separate")
	}
	if err := os.Chmod(root, 0o777); err != nil {
		t.Fatal(err)
	}

	searcher := newDDGS("", executable, envOf(""))
	if searcher.Python != "" {
		t.Errorf("world-writable directory leaked into discovery; got Python=%q", searcher.Python)
	}
	if searcher.Script != "" {
		t.Errorf("world-writable directory leaked into discovery; got Script=%q", searcher.Script)
	}
}

func createFile(t *testing.T, path string) {
	t.Helper()
	if tmpf, err := os.Create(path); err != nil {
		t.Fatal(err)
	} else {
		tmpf.Close()
	}
}

// envOf builds an envOf function suitable for newDDGS. The resulting
// envOf reports the chosen values for the named keys and "" for everything
// else, so tests can exercise environment overrides without touching real
// environment variables.
func envOf(entries ...string) func(string) string {
	m := map[string]string{}
	for _, e := range entries {
		for i := 0; i < len(e); i++ {
			if e[i] == '=' {
				k := e[:i]
				v := e[i+1:]
				m[k] = v
				break
			}
		}
	}
	return func(k string) string { return m[k] }
}
