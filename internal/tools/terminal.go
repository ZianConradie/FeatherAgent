package tools

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/rtk"
)

const (
	maxProcessOutput    = 4 << 20
	maxModelOutputBytes = 32 << 10
)

// TerminalTool only runs commands when explicitly enabled by a controlled caller.
// PlanMode, when set, reports whether commands must run in the read-only
// Bubblewrap sandbox. BwrapPath is an optional override for tests.
type TerminalTool struct {
	WorkDir    string
	Shell      string
	Manager    *ProcessManager
	Enabled    bool
	RTK        *rtk.Compressor
	PlanMode   func() bool
	BwrapPath  string
	TokenCount func(string) int
}

func (t *TerminalTool) ObserveProgressKeys(raw json.RawMessage) []string {
	var in struct {
		WorkDir string `json:"workdir"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return nil
	}
	path := in.WorkDir
	if !filepath.IsAbs(path) {
		path = filepath.Join(t.WorkDir, path)
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil
	}
	return []string{"dir:" + path}
}

func (t *TerminalTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{Name: "terminal", Description: "Run shell commands. For failures or truncated output, use process action=log with process_id.", Parameters: json.RawMessage(`{"type":"object","properties":{"command":{"type":"string","minLength":1},"timeout":{"type":"integer","minimum":1,"maximum":86400,"description":"Seconds, not milliseconds."},"workdir":{"type":"string"},"pty":{"type":"boolean"}},"required":["command"]}`)}
}

func (t *TerminalTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	return t.ExecuteWithEvents(ctx, args, nil)
}

func (t *TerminalTool) ExecuteWithEvents(ctx context.Context, args json.RawMessage, emit func(agent.ToolEvent) bool) (string, error) {
	if !t.Enabled {
		return "", errors.New("terminal execution is disabled for this runtime")
	}
	if t.Manager == nil {
		return "", errors.New("process manager is required")
	}
	var in struct {
		Command string `json:"command"`
		Timeout int    `json:"timeout"`
		WorkDir string `json:"workdir"`
		PTY     bool   `json:"pty"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return "", err
	}
	if strings.TrimSpace(in.Command) == "" {
		return "", errors.New("The command argument is empty. Retry with a complete, non-empty shell command.")
	}
	if in.Timeout == 0 {
		in.Timeout = 120
	}
	if in.Timeout < 1 || in.Timeout > 86400 {
		return "", errors.New("timeout must be between 1 and 86400 seconds")
	}
	plan := t.PlanMode != nil && t.PlanMode()
	if plan && in.PTY {
		return "", errors.New("plan mode does not support interactive pty commands")
	}
	if plan && in.Timeout > 600 {
		return "", errors.New("plan mode does not allow background service execution")
	}
	workdir, err := t.resolveWorkDir(in.WorkDir)
	if err != nil {
		return "", err
	}
	if in.Timeout > 600 {
		if t.Manager.Classifier == nil {
			return "", errors.New("timeouts above 600 seconds require a service classifier; model-based classification is deferred")
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		service, classifyErr := t.Manager.Classifier.ClassifyService(ctx, in.Command, workdir)
		if classifyErr != nil {
			return "", fmt.Errorf("service classification: %w", classifyErr)
		}
		if service {
			id, startErr := t.startBackground(ctx, in.Command, workdir)
			if startErr != nil {
				return "", startErr
			}
			return "status: running\nprocess_id: " + id, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if t.Manager.IsClosed() {
		return "", errors.New("process manager is closed")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	runCtx, cancel := context.WithTimeout(ctx, time.Duration(in.Timeout)*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	if plan {
		cmd, err = t.sandboxedShellCommand(runCtx, in.Command, workdir)
	} else {
		cmd = shellCommandWithShell(runCtx, in.Command, workdir, t.Shell)
	}
	if err != nil {
		return "", err
	}
	spool, err := newOutputSpool()
	if err != nil {
		return "", err
	}
	entry := &processEntry{id: newProcessID(), output: spool, started: time.Now(), workdir: workdir, command: in.Command, done: make(chan struct{}), owner: t.Manager.owner, cancel: cancel}
	entry.process = newExecManagedProcess(cmd)
	if in.PTY && runtime.GOOS == "windows" {
		entry.process = newPlatformPTYProcess(cmd)
	}
	start := time.Now()
	out := &streamBuffer{outputSpool: spool, emit: emit, cancel: cancel}
	var ptyFile *os.File
	var closePTY func()
	if in.PTY && runtime.GOOS != "windows" {
		ptyFile, closePTY, err = setupPTY(cmd)
		if err != nil {
			_ = spool.Remove()
			return "", err
		}
	}
	if ptyFile == nil && !(in.PTY && runtime.GOOS == "windows") {
		cmd.Stdout, cmd.Stderr = out, out
	}
	if err := entry.process.Start(); err != nil {
		if closePTY != nil {
			closePTY()
		}
		_ = spool.Remove()
		return "", err
	}
	if _, ok := entry.process.(*execManagedProcess); ok {
		if err := processStarted(cmd); err != nil {
			_ = entry.process.Cancel()
			_, _ = entry.process.Wait()
			_ = entry.process.Cleanup()
			if ptyFile != nil {
				_ = ptyFile.Close()
				closePTY()
			}
			_ = spool.Remove()
			return "", err
		}
	}
	if in.PTY && runtime.GOOS == "windows" {
		entry.stdin, err = entry.process.StdinPipe()
		if err != nil {
			_ = entry.process.Cancel()
			_, _ = entry.process.Wait()
			_ = entry.process.Cleanup()
			_ = spool.Remove()
			return "", err
		}
	}
	if err := t.Manager.register(entry); err != nil {
		_ = entry.process.Cancel()
		_, _ = entry.process.Wait()
		_ = entry.process.Cleanup()
		if ptyFile != nil {
			_ = ptyFile.Close()
			closePTY()
		}
		_ = spool.Remove()
		return "", err
	}
	var ptyDone chan struct{}
	if ptyFile != nil {
		ptyDone = make(chan struct{})
		go func() {
			defer close(ptyDone)
			buf := make([]byte, 4096)
			for {
				n, readErr := ptyFile.Read(buf)
				if n > 0 {
					_, _ = out.WriteStream(buf[:n], "pty")
				}
				if readErr != nil {
					return
				}
			}
		}()
	}
	if cp, ok := entry.process.(interface{ OutputFile() *os.File }); ok {
		ptyFile = cp.OutputFile()
		ptyDone = make(chan struct{})
		go func() {
			defer close(ptyDone)
			buf := make([]byte, 4096)
			for {
				n, e := ptyFile.Read(buf)
				if n > 0 {
					_, _ = out.WriteStream(buf[:n], "pty")
				}
				if e != nil {
					return
				}
			}
		}()
	}
	type waitResultType struct {
		code int
		err  error
	}
	waitResult := make(chan waitResultType, 1)
	waitFinished := make(chan struct{})
	go func() {
		defer close(waitFinished)
		code, waitErr := entry.process.Wait()
		waitResult <- waitResultType{code, waitErr}
	}()
	var exitCode int
	var waitErr error
	if _, isConPTY := entry.process.(nativeConPTYProcess); isConPTY {
		select {
		case result := <-waitResult:
			exitCode, waitErr = result.code, result.err
		case <-runCtx.Done():
			_ = entry.process.Cancel()
			result := <-waitResult
			exitCode, waitErr = result.code, result.err
		}
	} else {
		result := <-waitResult
		exitCode, waitErr = result.code, result.err
	}
	if ptyFile != nil {
		if runtime.GOOS != "windows" {
			_ = ptyFile.Close()
		}
		<-ptyDone
		if closePTY != nil {
			closePTY()
		}
	}
	_ = entry.process.Cleanup()
	waitErr = t.Manager.finish(entry, exitCode, waitErr)
	elapsed := time.Since(start)
	output := spool.String()
	truncated := spool.Truncated()
	modelOutput := output
	compression := rtk.Result{Output: output, OriginalBytes: len(output)}
	if t.RTK != nil {
		compression = t.RTK.Compress(ctx, in.Command, output)
		if compression.Applied {
			modelOutput = compression.Output
		}
	}
	modelOutputTruncated := false
	if len(modelOutput) > maxModelOutputBytes {
		modelOutput, _ = truncateText(modelOutput, maxModelOutputBytes)
		modelOutputTruncated = true
	}
	rtkOriginalTokens, rtkCompressedTokens, rtkSavedTokens := 0, 0, 0
	if compression.Applied && t.TokenCount != nil {
		rtkOriginalTokens = t.TokenCount(output)
		rtkCompressedTokens = t.TokenCount(modelOutput)
		if rtkOriginalTokens > rtkCompressedTokens {
			rtkSavedTokens = rtkOriginalTokens - rtkCompressedTokens
		}
	}
	code := exitCode
	if waitErr != nil {
		var exit *exec.ExitError
		if !errors.As(waitErr, &exit) {
			return "", waitErr
		}
	}
	payloadFields := map[string]any{
		"process_id":             entry.id,
		"command":                in.Command,
		"workdir":                workdir,
		"exit_code":              code,
		"output":                 output,
		"duration_ms":            elapsed.Milliseconds(),
		"truncated":              truncated,
		"output_bytes":           spool.Size(),
		"output_file":            spool.Path(),
		"rtk_applied":            compression.Applied,
		"rtk_filter":             compression.Filter,
		"rtk_original_bytes":     compression.OriginalBytes,
		"rtk_compressed_bytes":   compression.CompressedBytes,
		"rtk_error":              compression.Err,
		"model_output_truncated": modelOutputTruncated,
	}
	if compression.Applied && t.TokenCount != nil {
		payloadFields["rtk_original_tokens"] = rtkOriginalTokens
		payloadFields["rtk_compressed_tokens"] = rtkCompressedTokens
		payloadFields["rtk_saved_tokens"] = rtkSavedTokens
	}
	if plan {
		payloadFields["sandbox"] = "bwrap"
	}
	payload, _ := json.Marshal(payloadFields)
	eventType := agent.EventProcessComplete
	if waitErr != nil || runCtx.Err() != nil {
		eventType = agent.EventProcessFailed
	}
	if emit != nil && !emit(agent.ToolEvent{Type: agent.EventProcessExitOutput, Output: output, Stream: "combined"}) {
		return "", runCtx.Err()
	}
	if emit != nil && !emit(agent.ToolEvent{Type: eventType, Data: payload}) {
		return "", runCtx.Err()
	}
	result := fmt.Sprintf("process_id: %s\nexit_code: %d\nduration_ms: %d\noutput_bytes: %d\ntruncated: %t\noutput_file: %s\n", entry.id, code, elapsed.Milliseconds(), spool.Size(), truncated, spool.Path())
	if plan {
		result += "sandbox: bwrap\n"
	}
	if t.RTK != nil {
		result += fmt.Sprintf("rtk_applied: %t\nrtk_filter: %s\nrtk_original_bytes: %d\nrtk_compressed_bytes: %d\n", compression.Applied, compression.Filter, compression.OriginalBytes, compression.CompressedBytes)
		if compression.Applied && t.TokenCount != nil {
			result += fmt.Sprintf("rtk_original_tokens: %d\nrtk_compressed_tokens: %d\nrtk_saved_tokens: %d\n", rtkOriginalTokens, rtkCompressedTokens, rtkSavedTokens)
		}
	}
	switch {
	case modelOutputTruncated:
		result += fmt.Sprintf("output (first %d KiB; full output in output_file; use process log %s for more):\n", maxModelOutputBytes>>10, entry.id)
	case compression.Applied:
		result += "output (RTK compressed; use process log for complete output):\n"
	case truncated:
		result += "output (first 4 MiB; use process log for complete output):\n"
	}
	result += modelOutput
	if waitErr != nil {
		if runCtx.Err() != nil {
			return result, fmt.Errorf("command stopped: %w; process_id: %s", runCtx.Err(), entry.id)
		}
		return result, fmt.Errorf("command exited with code %d; process_id: %s", code, entry.id)
	}
	return result, nil
}

func (t *TerminalTool) resolveWorkDir(requested string) (string, error) {
	base := t.WorkDir
	if base == "" {
		base, _ = os.Getwd()
	}
	base, err := filepath.Abs(base)
	if err != nil {
		return "", err
	}
	path := requested
	if path == "" {
		path = base
	} else if !filepath.IsAbs(path) {
		path = filepath.Join(base, path)
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("workdir %q is not a directory", path)
	}
	return path, nil
}

type streamBuffer struct {
	outputSpool *outputSpool
	emit        func(agent.ToolEvent) bool
	cancel      context.CancelFunc
}

func (b *streamBuffer) Write(p []byte) (int, error) { return b.WriteStream(p, "combined") }
func (b *streamBuffer) WriteStream(p []byte, stream string) (int, error) {
	n, err := b.outputSpool.Write(p)
	if len(p) > 0 && b.emit != nil && !b.emit(agent.ToolEvent{Type: agent.EventToolOutput, Output: string(p), Stream: stream}) {
		b.cancel()
	}
	return n, err
}

type processEntry struct {
	id         string
	process    ManagedProcess
	stdin      io.WriteCloser
	stdinMu    sync.Mutex
	output     *outputSpool
	started    time.Time
	workdir    string
	command    string
	owner      string
	purpose    string
	done       chan struct{}
	mu         sync.Mutex
	err        error
	exitCode   int
	pollOffset int64
	handedOff  bool
	cancel     context.CancelFunc
}

type ServiceClassifier interface {
	ClassifyService(context.Context, string, string) (bool, error)
}

type ProcessManager struct {
	mu         sync.Mutex
	items      map[string]*processEntry
	owner      string
	parent     *ProcessManager
	Classifier ServiceClassifier
	closed     bool
}

func NewProcessManager() *ProcessManager {
	return &ProcessManager{items: map[string]*processEntry{}, owner: newProcessOwnerID()}
}

func newProcessOwnerID() string {
	var id [16]byte
	if _, err := rand.Read(id[:]); err == nil {
		return "p-" + hex.EncodeToString(id[:])
	}
	return fmt.Sprintf("p-%d", time.Now().UnixNano())
}

var processIDCounter atomic.Uint64
var processIDNamespace = newProcessOwnerID()

func newProcessID() string {
	prefix := processIDNamespace[len(processIDNamespace)-8:]
	return fmt.Sprintf("p-%s-%d", prefix, processIDCounter.Add(1))
}

func (m *ProcessManager) register(entry *processEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("process manager is closed")
	}
	if _, exists := m.items[entry.id]; exists {
		return errors.New("duplicate process id")
	}
	m.items[entry.id] = entry
	return nil
}

func (m *ProcessManager) finish(entry *processEntry, exitCode int, err error) error {
	err = errors.Join(err, entry.output.Close())
	entry.stdinMu.Lock()
	if entry.stdin != nil {
		_ = entry.stdin.Close()
		entry.stdin = nil
	}
	entry.stdinMu.Unlock()
	entry.mu.Lock()
	entry.err = err
	entry.exitCode = exitCode
	entry.mu.Unlock()
	select {
	case <-entry.done:
	default:
		close(entry.done)
	}
	return err
}

func (m *ProcessManager) Close() error {
	ownershipMu.Lock()
	defer ownershipMu.Unlock()
	m.mu.Lock()
	m.closed = true
	entries := make([]*processEntry, 0, len(m.items))
	for _, entry := range m.items {
		entries = append(entries, entry)
	}
	m.mu.Unlock()
	for _, entry := range entries {
		select {
		case <-entry.done:
			continue
		default:
		}
		_ = entry.stdinClose()
		if entry.cancel != nil {
			entry.cancel()
		}
		_ = entry.process.Cancel()
	}
	var errs []error
	for _, entry := range entries {
		select {
		case <-entry.done:
		case <-time.After(3 * time.Second):
			errs = append(errs, fmt.Errorf("process %s did not stop during cleanup", entry.id))
			continue
		}
		if err := entry.output.Remove(); err != nil {
			errs = append(errs, fmt.Errorf("remove output for %s: %w", entry.id, err))
		}
	}
	return errors.Join(errs...)
}

var ownershipMu sync.Mutex

func (m *ProcessManager) SetParent(parent *ProcessManager) error {
	if parent == m {
		return errors.New("process manager cannot be its own parent")
	}
	ownershipMu.Lock()
	defer ownershipMu.Unlock()
	for ancestor := parent; ancestor != nil; {
		if ancestor == m {
			return errors.New("process manager parent would create an ownership cycle")
		}
		ancestor.mu.Lock()
		if ancestor.closed {
			ancestor.mu.Unlock()
			return errors.New("parent process manager is closed")
		}
		next := ancestor.parent
		ancestor.mu.Unlock()
		ancestor = next
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("process manager is closed")
	}
	m.parent = parent
	return nil
}

func (m *ProcessManager) handoff(entry *processEntry, purpose string) error {
	ownershipMu.Lock()
	defer ownershipMu.Unlock()
	m.mu.Lock()
	parent := m.parent
	if parent == nil {
		m.mu.Unlock()
		return errors.New("process handoff requires a parent process manager")
	}
	parent.mu.Lock()
	if m.closed || parent.closed {
		parent.mu.Unlock()
		m.mu.Unlock()
		return errors.New("process manager is closed")
	}
	if m.items[entry.id] != entry {
		parent.mu.Unlock()
		m.mu.Unlock()
		return errors.New("process is no longer owned by this manager")
	}
	delete(m.items, entry.id)
	parent.items[entry.id] = entry
	entry.mu.Lock()
	entry.owner = parent.owner
	entry.purpose = purpose
	entry.handedOff = true
	entry.mu.Unlock()
	parent.mu.Unlock()
	m.mu.Unlock()
	return nil
}

func (m *ProcessManager) Owner() string { return m.owner }
func (m *ProcessManager) IsClosed() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closed
}
func (m *ProcessManager) Path(id string) (string, error) {
	entry, err := m.lookup(id)
	if err != nil {
		return "", err
	}
	return entry.output.Path(), nil
}
func (m *ProcessManager) lookup(prefix string) (*processEntry, error) {
	if strings.TrimSpace(prefix) == "" {
		return nil, errors.New("process_id is required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var found *processEntry
	for id, entry := range m.items {
		if strings.HasPrefix(id, prefix) {
			if found != nil {
				return nil, fmt.Errorf("process id prefix %q is ambiguous", prefix)
			}
			found = entry
		}
	}
	if found == nil {
		return nil, fmt.Errorf("process %q not found", prefix)
	}
	return found, nil
}

func (entry *processEntry) stdinClose() error {
	entry.stdinMu.Lock()
	defer entry.stdinMu.Unlock()
	if entry.stdin == nil {
		return nil
	}
	stdin := entry.stdin
	entry.stdin = nil
	return stdin.Close()
}

func (t *TerminalTool) startBackground(ctx context.Context, command, workdir string) (string, error) {
	if !t.Enabled {
		return "", errors.New("terminal execution is disabled for this runtime")
	}
	if t.PlanMode != nil && t.PlanMode() {
		return "", errors.New("plan mode does not allow background processes")
	}
	manager := t.Manager
	if manager == nil {
		return "", errors.New("process manager is required for background execution")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	cmdCtx, cancel := context.WithCancel(context.Background())
	spool, err := newOutputSpool()
	if err != nil {
		cancel()
		return "", err
	}
	cmd := shellCommandWithShell(cmdCtx, command, workdir, t.Shell)
	entry := &processEntry{id: newProcessID(), process: newExecManagedProcess(cmd), output: spool, started: time.Now(), workdir: workdir, command: command, owner: manager.owner, done: make(chan struct{}), cancel: cancel}
	pipe, err := entry.process.StdinPipe()
	if err != nil {
		cancel()
		_ = spool.Remove()
		return "", err
	}
	entry.stdin = pipe
	cmd.Stdout, cmd.Stderr = spool, spool
	if err := entry.process.Start(); err != nil {
		cancel()
		_ = pipe.Close()
		_ = spool.Remove()
		return "", err
	}
	if err := processStarted(cmd); err != nil {
		cancel()
		_ = entry.process.Cancel()
		_, _ = entry.process.Wait()
		_ = entry.process.Cleanup()
		_ = pipe.Close()
		_ = spool.Remove()
		return "", err
	}
	if err := manager.register(entry); err != nil {
		cancel()
		_ = entry.process.Cancel()
		_, _ = entry.process.Wait()
		_ = entry.process.Cleanup()
		_ = pipe.Close()
		_ = spool.Remove()
		return "", err
	}
	go func() {
		code, waitErr := entry.process.Wait()
		_ = entry.process.Cleanup()
		manager.finish(entry, code, waitErr)
	}()
	return entry.id, nil
}

func (t *TerminalTool) Close() error {
	if t.Manager == nil {
		return nil
	}
	return t.Manager.Close()
}

var _ io.Writer = (*outputSpool)(nil)
var _ io.Writer = (*streamBuffer)(nil)
