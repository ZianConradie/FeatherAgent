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

func NewDDGS(workingDir, configuredPython string) *DDGS {
	python := firstExisting(configuredPython, os.Getenv("FEATHERAGENT_DDGS_PYTHON"),
		filepath.Join(workingDir, "integrations", "ddgs", ".venv", "bin", "python"),
		filepath.Join("integrations", "ddgs", ".venv", "bin", "python"))
	script := firstExisting(os.Getenv("FEATHERAGENT_DDGS_SCRIPT"),
		filepath.Join(workingDir, "integrations", "ddgs", "ddgs_bridge.py"),
		filepath.Join("integrations", "ddgs", "ddgs_bridge.py"))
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

func (d *DDGS) Available() error {
	if d == nil || d.Python == "" || d.Script == "" {
		return errors.New("DDGS is unavailable; run integrations/ddgs/setup.sh or set FEATHERAGENT_DDGS_PYTHON")
	}
	return nil
}

func (d *DDGS) Search(ctx context.Context, query string, limit, recencyDays int) ([]SearchResult, error) {
	if err := d.Available(); err != nil {
		return nil, err
	}
	args := []string{d.Script, "search", "--query", query, "--limit", strconv.Itoa(limit)}
	if recencyDays > 0 {
		args = append(args, "--recency-days", strconv.Itoa(recencyDays))
	}
	out, err := d.run(ctx, args, nil)
	if err != nil {
		return nil, err
	}
	var results []SearchResult
	if err := json.Unmarshal(out, &results); err != nil {
		return nil, fmt.Errorf("decode DDGS response: %w", err)
	}
	return results, nil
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
			return nil, runCtx.Err()
		}
		detail := strings.TrimSpace(stderr.String())
		if len(detail) > 1000 {
			detail = detail[:1000]
		}
		if detail == "" {
			return nil, fmt.Errorf("DDGS bridge failed: %w", err)
		}
		return nil, fmt.Errorf("DDGS bridge failed: %s", detail)
	}
	if stdout.Len() > 8<<20 {
		return nil, errors.New("DDGS bridge response exceeded 8 MiB")
	}
	return stdout.Bytes(), nil
}
