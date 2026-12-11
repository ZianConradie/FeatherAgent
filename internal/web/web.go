// Package web provides the replaceable DDGS search backend and a conservative
// HTTP(S) page fetcher. Network content is always treated as untrusted data.
package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type SearchResult struct {
	Title   string `json:"title"`
	URL     string `json:"href"`
	Snippet string `json:"body"`
}

type Searcher interface {
	Search(context.Context, string, int, int) ([]SearchResult, error)
}

type Extractor interface {
	Extract(context.Context, []byte, string) (string, error)
}

// DDGS runs the pinned Python bridge in integrations/ddgs. It starts a fresh
// process per request and never leaves a background service running.
type DDGS struct {
	Python  string
	Script  string
	Timeout time.Duration
}

// searchAttempts bounds the automatic retry of transient DDGS bridge failures.
// Context cancellation and deadline expiration are never retried.
const searchAttempts = 2

func NewDDGS(configuredPython string) *DDGS {
	executable, _ := os.Executable()
	return newDDGS(configuredPython, executable, os.Getenv)
}

// newDDGS resolves the DDGS bridge from trusted installation paths only:
// the directory of the running executable (walking up a few levels) and
// explicit environment overrides. Working directories are deliberately
// never searched, and world-writable directories are never trusted, so a
// bridge placed in an untrusted directory is never executed.
func newDDGS(configuredPython, executable string, getenv func(string) string) *DDGS {
	var roots []string
	seen := map[string]bool{}
	addRoot := func(dir string) {
		if dir == "" {
			return
		}
		resolved, err := filepath.Abs(dir)
		if err != nil {
			resolved = filepath.Clean(dir)
		}
		if real, resolveErr := filepath.EvalSymlinks(resolved); resolveErr == nil {
			resolved = real
		}
		if !seen[resolved] && trustedInstallRoot(resolved) {
			seen[resolved] = true
			roots = append(roots, resolved)
		}
	}
	if executable != "" {
		if resolved, err := filepath.EvalSymlinks(executable); err == nil {
			executable = resolved
		}
		dir := filepath.Dir(executable)
		for depth := 0; depth < 5 && dir != ""; depth++ {
			addRoot(dir)
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	pythonCandidates := []string{configuredPython, getenv("FEATHERAGENT_DDGS_PYTHON")}
	scriptCandidates := []string{getenv("FEATHERAGENT_DDGS_SCRIPT")}
	venvPythonNames := []string{filepath.Join("bin", "python"), filepath.Join("Scripts", "python.exe")}
	for _, root := range roots {
		for _, relative := range []string{filepath.Join("integrations", "ddgs", ".venv"), filepath.Join("share", "ddgs", ".venv")} {
			for _, executable := range venvPythonNames {
				pythonCandidates = append(pythonCandidates, filepath.Join(root, relative, executable))
			}
		}
		scriptCandidates = append(scriptCandidates,
			filepath.Join(root, "integrations", "ddgs", "ddgs_bridge.py"),
			filepath.Join(root, "share", "ddgs", "ddgs_bridge.py"),
			filepath.Join(root, "ddgs_bridge.py"),
		)
	}
	// A configured or environment-selected interpreter is an explicit trust
	// decision, so the bridge that ships beside its virtual environment may be
	// used even when the executable itself lives outside the source checkout
	// (for example a binary copied to /tmp). Both the repo layout
	// (<ddgs>/.venv/bin/python -> <ddgs>/ddgs_bridge.py) and the distribution
	// layout (share/ddgs/.venv/bin/python -> share/ddgs/ddgs_bridge.py) are
	// covered because the bridge is two directories above the interpreter's
	// bin directory in both.
	for _, python := range pythonCandidates {
		if python == "" {
			continue
		}
		scriptCandidates = append(scriptCandidates,
			filepath.Join(filepath.Dir(python), "..", "..", "ddgs_bridge.py"),
			filepath.Join(filepath.Dir(python), "ddgs_bridge.py"),
		)
	}
	python := firstExisting(pythonCandidates...)
	script := firstExisting(scriptCandidates...)
	return &DDGS{Python: python, Script: script, Timeout: 30 * time.Second}
}

func firstExisting(paths ...string) string {
	for _, path := range paths {
		if path == "" {
			continue
		}
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path
		}
	}
	return ""
}

// trustedInstallRoot reports whether dir is a plausible installation
// location for the bundled DDGS components. The root itself must never be
// world-writable: components are read from directly beneath it and the
// sticky bit does not stop anyone from creating new files there. Ancestors
// must not let another user replace the root, so a world-writable ancestor
// is tolerated only when it is sticky (as /tmp is), which restricts removal
// and renaming to the owner. Unix permission bits do not exist on Windows,
// where the rooted-path check stands alone.
func trustedInstallRoot(dir string) bool {
	if dir == "" {
		return false
	}
	if runtime.GOOS == "windows" {
		return filepath.IsAbs(dir)
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	if info.Mode().Perm()&0o002 != 0 {
		return false
	}
	for parent := filepath.Dir(dir); ; parent = filepath.Dir(parent) {
		info, err = os.Stat(parent)
		if err != nil {
			return false
		}
		if info.Mode().Perm()&0o002 != 0 && info.Mode()&os.ModeSticky == 0 {
			return false
		}
		if parent == filepath.Dir(parent) {
			return true
		}
	}
}

func (d *DDGS) Available() error {
	if d == nil {
		return errors.New("DDGS is unavailable: no web backend is configured")
	}
	if d.Python != "" && d.Script != "" {
		return nil
	}
	return fmt.Errorf("DDGS is unavailable (python=%q, script=%q); run integrations/ddgs/setup.sh or set FEATHERAGENT_DDGS_PYTHON and FEATHERAGENT_DDGS_SCRIPT", d.Python, d.Script)
}

func (d *DDGS) Search(ctx context.Context, query string, limit, recencyDays int) ([]SearchResult, error) {
	if err := d.Available(); err != nil {
		return nil, err
	}
	args := []string{d.Script, "search", "--query", query, "--limit", strconv.Itoa(limit)}
	if recencyDays > 0 {
		args = append(args, "--recency-days", strconv.Itoa(recencyDays))
	}
	var lastErr error
	for attempt := 1; attempt <= searchAttempts; attempt++ {
		out, err := d.run(ctx, args, nil)
		if err == nil {
			var results []SearchResult
			if err := json.Unmarshal(out, &results); err != nil {
				return nil, fmt.Errorf("decode DDGS response: %w", err)
			}
			return results, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return nil, fmt.Errorf("DDGS search failed after %d attempt(s): %w", searchAttempts, lastErr)
}

func (d *DDGS) Extract(ctx context.Context, html []byte, pageURL string) (string, error) {
	if err := d.Available(); err != nil {
		return "", err
	}
	out, err := d.run(ctx, []string{d.Script, "extract", "--url", pageURL}, html)
	if err != nil {
		return "", err
	}
	text := strings.TrimSpace(string(out))
	if text == "" {
		return "", errors.New("page extractor returned no readable content")
	}
	return text, nil
}

func (d *DDGS) run(ctx context.Context, args []string, stdin []byte) ([]byte, error) {
	timeout := d.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, d.Python, args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if runCtx.Err() != nil {
			return nil, fmt.Errorf("DDGS bridge timed out after %s: %w", timeout, runCtx.Err())
		}
		detail := strings.TrimSpace(stderr.String())
		if len(detail) > 1000 {
			detail = detail[:1000]
		}
		if detail == "" {
			return nil, fmt.Errorf("DDGS bridge failed (%s): %w", d.Python, err)
		}
		return nil, fmt.Errorf("DDGS bridge failed (%s): %s", d.Python, detail)
	}
	if stdout.Len() > 8<<20 {
		return nil, errors.New("DDGS bridge response exceeded 8 MiB")
	}
	return stdout.Bytes(), nil
}
