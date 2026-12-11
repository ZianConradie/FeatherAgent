// Package rtk integrates FeatherAgent's stripped-down RTK companion binary.
//
// RTK performs command-specific output compression. FeatherAgent executes a
// command exactly once and pipes the captured output into the companion's
// stdin, so compression never re-runs the command. Any failure falls back to
// the bounded raw output.
package rtk

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// DefaultTimeout bounds the companion invocation. RTK targets well under a
// second per command; a timeout is treated as an unavailable compressor.
const DefaultTimeout = 5 * time.Second

// Result describes one compression attempt.
type Result struct {
	Output          string
	OriginalBytes   int
	CompressedBytes int
	Filter          string
	Applied         bool
	Err             string
}

// Stats accumulates sizes for future /usage reporting.
type Stats struct {
	Runs            int64
	OriginalBytes   int64
	CompressedBytes int64
	Applied         int64
}

// Compressor invokes the RTK companion's `pipe` command.
type Compressor struct {
	Path    string
	Timeout time.Duration

	mu              sync.Mutex
	runs            atomic.Int64
	originalBytes   atomic.Int64
	compressedBytes atomic.Int64
	applied         atomic.Int64
}

// New returns a compressor for the first available companion binary. An empty
// path disables compression gracefully.
func New(path string) *Compressor {
	return &Compressor{Path: FindBinary(path), Timeout: DefaultTimeout}
}

// FindBinary resolves the companion binary. An explicit path wins, then an
// environment override, then the installed name and finally the development
// build produced under integrations/rtk.
func FindBinary(explicit string) string {
	for _, candidate := range []string{explicit, os.Getenv("FEATHERAGENT_RTK_BIN")} {
		if candidate == "" {
			continue
		}
		if filepath.IsAbs(candidate) || strings.ContainsAny(candidate, `/\`) {
			if resolved := resolveExecutable(candidate); resolved != "" {
				return resolved
			}
			continue
		}
		if resolved := resolveExecutable(candidate); resolved != "" {
			return resolved
		}
	}
	for _, name := range []string{"feather-rtk", "rtk"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}

	if executable, err := os.Executable(); err == nil {
		base := filepath.Dir(executable)
		for _, candidate := range []string{filepath.Join(base, "feather-rtk"+executableSuffix()), filepath.Join(base, "integrations", "rtk", "target", "release", "feather-rtk"+executableSuffix()), filepath.Join(base, "..", "lib", "featheragent", "feather-rtk"+executableSuffix())} {
			if resolved := resolveExecutable(candidate); resolved != "" {
				return resolved
			}
		}
	}
	for _, relative := range []string{
		filepath.Join("integrations", "rtk", "target", "release", "feather-rtk"+executableSuffix()),
		filepath.Join("integrations", "rtk", "target", "debug", "feather-rtk"+executableSuffix()),
	} {
		if resolved := resolveExecutable(relative); resolved != "" {
			return resolved
		}
	}
	return ""
}

func executableSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// resolveExecutable validates a configured executable and applies Windows
// executable lookup semantics, including PATHEXT when an extension is omitted.
func resolveExecutable(candidate string) string {
	if candidate == "" {
		return ""
	}
	if path, err := exec.LookPath(candidate); err == nil {
		return path
	}
	if filepath.IsAbs(candidate) || strings.ContainsAny(candidate, `/\`) {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			if absolute, err := filepath.Abs(candidate); err == nil {
				return absolute
			}
		}
	}
	return ""
}

// Available reports whether a companion binary was found.
func (c *Compressor) Available() bool {
	return c != nil && c.Path != ""
}

// Compress sends output through RTK. It never returns an error: unavailable,
// unsupported, failed or non-improving compression yields the original output
// with Applied=false and a diagnostic in Err.
func (c *Compressor) Compress(ctx context.Context, command, output string) Result {
	result := Result{Output: output, OriginalBytes: len(output)}
	if output == "" {
		return result
	}
	if !c.Available() {
		result.Err = "RTK companion binary is not available"
		return result
	}
	filter := FilterForCommand(command)
	result.Filter = filter
	args := []string{"pipe"}
	if filter != "" {
		args = append(args, "-f", filter)
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, c.Path, args...)
	cmd.Stdin = strings.NewReader(output)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	c.runs.Add(1)
	c.originalBytes.Add(int64(len(output)))
	if err != nil {
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			result.Err = "RTK compression timed out"
		} else if stderr.Len() > 0 {
			result.Err = "RTK compression failed: " + strings.TrimSpace(stderr.String())
		} else {
			result.Err = "RTK compression failed: " + err.Error()
		}
		return result
	}
	compressed := stdout.String()
	result.CompressedBytes = len(compressed)
	c.compressedBytes.Add(int64(len(compressed)))
	if compressed == "" {
		result.Err = "RTK returned empty output"
		return result
	}
	if len(compressed) >= len(output) {
		// RTK normally enforces this itself; keep the guarantee here too.
		result.CompressedBytes = len(output)
		result.Err = "RTK output did not reduce the original"
		return result
	}
	result.Output = compressed
	result.Applied = true
	c.applied.Add(1)
	return result
}

// Stats returns accumulated compression sizes.
func (c *Compressor) Stats() Stats {
	if c == nil {
		return Stats{}
	}
	return Stats{
		Runs:            c.runs.Load(),
		OriginalBytes:   c.originalBytes.Load(),
		CompressedBytes: c.compressedBytes.Load(),
		Applied:         c.applied.Load(),
	}
}

// FilterForCommand selects the command-specific RTK filter. It returns an
// empty string when RTK's own auto-detection should decide.
func FilterForCommand(command string) string {
	tokens := strings.Fields(strings.TrimSpace(command))
	if len(tokens) == 0 {
		return ""
	}
	program := filepath.Base(tokens[0])
	sub := ""
	if len(tokens) > 1 {
		sub = tokens[1]
	}
	switch program {
	case "go":
		switch sub {
		case "test":
			return "go-test"
		case "build":
			return "go-build"
		}
	case "cargo":
		if sub == "test" {
			return "cargo-test"
		}
	case "pytest":
		return "pytest"
	case "grep":
		return "grep"
	case "rg":
		return "rg"
	case "find":
		return "find"
	case "fd":
		return "fd"
	case "git":
		switch sub {
		case "log":
			return "git-log"
		case "diff":
			return "git-diff"
		case "status":
			return "git-status"
		}
	case "tsc":
		return "tsc"
	case "vitest":
		return "vitest"
	case "prettier":
		return "prettier"
	case "mypy":
		return "mypy"
	case "ruff":
		switch sub {
		case "check":
			return "ruff-check"
		case "format":
			return "ruff-format"
		}
	case "sqlfluff":
		if sub == "lint" {
			return "sqlfluff-lint"
		}
	case "phpunit":
		return "phpunit"
	case "pest":
		return "pest"
	case "paratest":
		return "paratest"
	case "phpstan":
		return "phpstan"
	case "pint":
		return "pint"
	case "ecs":
		return "ecs"
	case "ctest":
		return "ctest"
	}
	return ""
}
