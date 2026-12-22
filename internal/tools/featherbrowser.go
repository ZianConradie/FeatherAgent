package tools

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	fb "github.com/featheragent/featheragent/internal/featherbrowser"
)

// Provenance of the embedded FeatherBrowser components copied into
// internal/featherbrowser. See internal/featherbrowser/UPSTREAM.md.
const (
	FeatherBrowserVersion = "v0.1.0"
	FeatherBrowserCommit  = "9ec6349e716a1b5a1adfb219870771b936076278"
)

// FeatherBrowserOptions configures the embedded FeatherBrowser runtime used
// by the web tools. DataDir and CacheDir are explicit so tests never touch a
// user's real application data; production callers pass FeatherAgent's own
// application data directory.
type FeatherBrowserOptions struct {
	// DataDir is the base directory for embedded state. When CacheDir is
	// empty the cache lives in <DataDir>/cache and screenshots in
	// <DataDir>/screenshots.
	DataDir      string
	CacheDir     string
	CacheMode    string
	Engine       string
	Executable   string
	Offline      bool
	AllowPrivate bool
	Timeout      time.Duration
	CacheTTL     time.Duration
	MaxChars     int
	// Client injects an already configured client (tests or embedding).
	// The tool runtime does not close an injected client.
	Client *fb.Client
}

// FeatherBrowserConfig maps embedded runtime options onto FeatherBrowser's
// shared configuration model.
func FeatherBrowserConfig(opts FeatherBrowserOptions) fb.Config {
	cfg := fb.DefaultConfig()
	if opts.Timeout > 0 {
		cfg.Network.Timeout = fb.Duration(opts.Timeout)
	}
	if opts.MaxChars > 0 {
		cfg.Extract.MaxChars = opts.MaxChars
	}
	if opts.CacheTTL > 0 {
		cfg.Cache.TTL = fb.Duration(opts.CacheTTL)
	}
	if opts.CacheDir != "" {
		cfg.Cache.Dir = opts.CacheDir
	} else if opts.DataDir != "" {
		cfg.Cache.Dir = filepath.Join(opts.DataDir, "cache")
	}
	if opts.CacheMode != "" {
		cfg.Cache.Mode = opts.CacheMode
	}
	if opts.Engine != "" {
		cfg.Browser.Engine = opts.Engine
	}
	if opts.Offline {
		cfg.Security.Offline = true
	}
	if opts.AllowPrivate {
		cfg.Security.AllowPrivateNetwork = true
	}
	return cfg
}

// FeatherBrowserTools owns the embedded FeatherBrowser client plus bounded
// browser-session and background-crawl registries for one FeatherAgent
// runtime. All model calls go through the tool types below; the registries
// are never shared between agents or sessions.
type FeatherBrowserTools struct {
	client *fb.Client
	owns   bool
	cfg    fb.Config
	opts   FeatherBrowserOptions

	screenshotDir string

	ctx    context.Context
	cancel context.CancelFunc

	mu       sync.Mutex
	sessions map[string]*fbBrowserHandle
	jobs     map[string]*fbCrawlHandle
	closed   bool
	nextJob  atomic.Uint64
	nextName atomic.Uint64
	now      func() time.Time
}

type fbBrowserHandle struct {
	session  *fb.BrowserSession
	engine   string
	lastUsed time.Time
	tab      string
}

type fbCrawlHandle struct {
	job        *fb.CrawlJob
	cancel     context.CancelFunc
	started    time.Time
	finished   bool
	finishedAt time.Time
	result     *fb.CrawlResponse
}

const (
	fbMaxSessions    = 4
	fbMaxJobs        = 64
	fbMaxScreenshots = 32
	fbSessionIdle    = 5 * time.Minute
	fbFinishedRetain = 10 * time.Minute
)

var fbSessionName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// NewFeatherBrowserTools constructs the embedded runtime. Availability
// failures (for example a missing browser executable) do not fail
// construction; individual tools report actionable errors instead.
func NewFeatherBrowserTools(opts FeatherBrowserOptions) (*FeatherBrowserTools, error) {
	cfg := FeatherBrowserConfig(opts)
	if opts.Client != nil {
		cfg = opts.Client.Config()
	}
	if cfg.Cache.Dir == "" && opts.DataDir != "" {
		cfg.Cache.Dir = filepath.Join(opts.DataDir, "cache")
	}
	ctx, cancel := context.WithCancel(context.Background())
	t := &FeatherBrowserTools{
		cfg:      cfg,
		opts:     opts,
		ctx:      ctx,
		cancel:   cancel,
		sessions: map[string]*fbBrowserHandle{},
		jobs:     map[string]*fbCrawlHandle{},
		now:      time.Now,
	}
	base := opts.DataDir
	if base == "" && cfg.Cache.Dir != "" {
		base = filepath.Dir(cfg.Cache.Dir)
	}
	if base != "" {
		t.screenshotDir = filepath.Join(base, "screenshots")
	}
	if opts.Client != nil {
		t.client = opts.Client
	} else {
		client, err := fb.New(cfg)
		if err != nil {
			cancel()
			return nil, err
		}
		t.client = client
		t.owns = true
	}
	return t, nil
}

// Client exposes the embedded client for integration tests and diagnostics.
// Callers must not close it while tools may still run.
func (t *FeatherBrowserTools) Client() *fb.Client {
	if t == nil {
		return nil
	}
	return t.client
}

// Available reports whether a client is configured.
func (t *FeatherBrowserTools) Available() bool { return t != nil && t.client != nil }

// Close cancels session-scoped work, closes browser sessions and jobs and
// releases an owned client. It is safe to call more than once.
func (t *FeatherBrowserTools) Close() error {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil
	}
	t.closed = true
	sessions := make([]*fbBrowserHandle, 0, len(t.sessions))
	for key, h := range t.sessions {
		sessions = append(sessions, h)
		delete(t.sessions, key)
	}
	jobs := make([]*fbCrawlHandle, 0, len(t.jobs))
	for key, h := range t.jobs {
		jobs = append(jobs, h)
		delete(t.jobs, key)
	}
	client := t.client
	owns := t.owns
	t.mu.Unlock()

	t.cancel()
	var errs []error
	for _, h := range sessions {
		errs = append(errs, h.session.Close())
	}
	for _, h := range jobs {
		h.job.Cancel()
		if h.cancel != nil {
			h.cancel()
		}
	}
	if owns && client != nil {
		errs = append(errs, client.Close())
	}
	return errors.Join(errs...)
}

func (t *FeatherBrowserTools) ensureOpen() error {
	if t == nil || t.client == nil {
		return errors.New("WEB_UNAVAILABLE: FeatherBrowser web backend is not configured")
	}
	t.mu.Lock()
	closed := t.closed
	t.mu.Unlock()
	if closed {
		return errors.New("WEB_UNAVAILABLE: FeatherBrowser web backend is closed")
	}
	return nil
}

// pruneLocked removes idle sessions and retired jobs. Caller holds t.mu.
func (t *FeatherBrowserTools) pruneLocked() {
	now := t.now()
	for key, h := range t.sessions {
		if now.Sub(h.lastUsed) > fbSessionIdle {
			_ = h.session.Close()
			delete(t.sessions, key)
		}
	}
	for key, h := range t.jobs {
		if h.finished && h.result != nil {
			finished := h.finishedAt
			if finished.IsZero() {
				finished = h.started
			}
			if now.Sub(finished) > fbFinishedRetain {
				if h.cancel != nil {
					h.cancel()
				}
				delete(t.jobs, key)
			}
		}
	}
}

func (t *FeatherBrowserTools) session(name string, engine string, private bool) (*fbBrowserHandle, bool, error) {
	if !fbSessionName.MatchString(name) {
		return nil, false, errors.New("session must be 1-64 letters, digits, underscores or hyphens")
	}
	return t.openSession(name, name, engine, private)
}

// openSession creates or reuses a session under an internal map key. User
// sessions use their validated name as both key and label; ephemeral sessions
// use a reserved key so a user-chosen session name can never collide with or
// close runtime-owned temporary sessions.
func (t *FeatherBrowserTools) openSession(key, label string, engine string, private bool) (*fbBrowserHandle, bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, false, errors.New("WEB_UNAVAILABLE: FeatherBrowser web backend is closed")
	}
	t.pruneLocked()
	if h, ok := t.sessions[key]; ok {
		if engine != "" && engine != "auto" && engine != h.engine {
			return nil, false, fmt.Errorf("session %q already uses the %s engine", label, h.engine)
		}
		h.lastUsed = t.now()
		return h, false, nil
	}
	// Make room by closing the least-recently used session when at the cap.
	if len(t.sessions) >= fbMaxSessions {
		var oldestKey string
		var oldest time.Time
		for key, h := range t.sessions {
			if oldestKey == "" || h.lastUsed.Before(oldest) {
				oldestKey, oldest = key, h.lastUsed
			}
		}
		if oldestKey != "" {
			_ = t.sessions[oldestKey].session.Close()
			delete(t.sessions, oldestKey)
		}
	}
	selected := engine
	if selected == "" {
		selected = t.cfg.Browser.Engine
	}
	if selected == "" {
		selected = "auto"
	}
	executable := t.opts.Executable
	if selected == "chromium" {
		// Resolve and verify Chromium before entering the browser engine so a
		// missing or non-executable path reports an actionable error instead
		// of starting an allocator that cannot launch.
		resolved, ok := t.chromiumAvailable()
		if !ok {
			return nil, false, errors.New("BROWSER_UNAVAILABLE: Chromium executable not found; set web.browser_executable or use engine http")
		}
		executable = resolved
	}
	session, err := t.client.OpenBrowser(t.ctx, fb.BrowserOptions{Engine: selected, Executable: executable, Private: private})
	if err != nil {
		return nil, false, err
	}
	resolved := "http"
	if selected == "chromium" {
		resolved = "chromium"
	}
	h := &fbBrowserHandle{session: session, engine: resolved, lastUsed: t.now()}
	t.sessions[key] = h
	return h, true, nil
}

func (t *FeatherBrowserTools) touchSession(h *fbBrowserHandle) {
	t.mu.Lock()
	h.lastUsed = t.now()
	t.mu.Unlock()
}

func (t *FeatherBrowserTools) closeSession(name string) error {
	t.mu.Lock()
	h, ok := t.sessions[name]
	if ok {
		delete(t.sessions, name)
	}
	t.mu.Unlock()
	if !ok {
		return nil
	}
	return h.session.Close()
}

func (t *FeatherBrowserTools) lookupJob(id string) (*fbCrawlHandle, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pruneLocked()
	h, ok := t.jobs[id]
	if !ok {
		return nil, fmt.Errorf("unknown crawl job %q", id)
	}
	return h, nil
}

func (t *FeatherBrowserTools) registerJob(job *fb.CrawlJob, cancel context.CancelFunc) (string, error) {
	id := fmt.Sprintf("crawl-%d", t.nextJob.Add(1))
	t.mu.Lock()
	t.pruneLocked()
	if len(t.jobs) >= fbMaxJobs {
		var oldestKey string
		var oldest time.Time
		for key, h := range t.jobs {
			if !h.finished {
				continue
			}
			finished := h.finishedAt
			if finished.IsZero() {
				finished = h.started
			}
			if oldestKey == "" || finished.Before(oldest) {
				oldestKey, oldest = key, finished
			}
		}
		if oldestKey == "" {
			t.mu.Unlock()
			return "", errors.New("CRAWL_LIMIT: background crawl job limit reached; wait for or cancel existing jobs")
		}
		if h := t.jobs[oldestKey]; h != nil && h.cancel != nil {
			h.cancel()
		}
		delete(t.jobs, oldestKey)
	}
	t.jobs[id] = &fbCrawlHandle{job: job, cancel: cancel, started: t.now()}
	t.mu.Unlock()
	go func() {
		<-job.Done()
		t.mu.Lock()
		if h, ok := t.jobs[id]; ok {
			snapshot := job.Snapshot()
			h.result = &snapshot
			h.finished = true
			h.finishedAt = t.now()
		}
		t.mu.Unlock()
	}()
	return id, nil
}

// chromiumAvailable reports whether an executable is configured or found in
// a small set of standard locations. It never launches the browser.
func (t *FeatherBrowserTools) chromiumAvailable() (string, bool) {
	if t == nil {
		return "", false
	}
	if t.opts.Executable != "" {
		if info, err := os.Stat(t.opts.Executable); err == nil && !info.IsDir() {
			return t.opts.Executable, true
		}
		return "", false
	}
	var candidates []string
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "chrome"} {
		if path, err := exec.LookPath(name); err == nil {
			candidates = append(candidates, path)
		}
	}
	switch runtime.GOOS {
	case "darwin":
		candidates = append(candidates,
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Chromium.app/Contents/MacOS/Chromium")
	case "windows":
		for _, root := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LOCALAPPDATA")} {
			if root == "" {
				continue
			}
			candidates = append(candidates,
				filepath.Join(root, "Google", "Chrome", "Application", "chrome.exe"),
				filepath.Join(root, "Chromium", "Application", "chrome.exe"))
		}
	}
	for _, path := range candidates {
		if path == "" {
			continue
		}
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path, true
		}
	}
	return "", false
}

// helper: truncate by Unicode code points.
func truncateFBText(s string, max int) (string, bool) {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s, false
	}
	count := 0
	for i := range s {
		if count == max {
			return s[:i], true
		}
		count++
	}
	return s, false
}

func fbString(dst *string, src *string) {
	if src == nil {
		return
	}
	*dst = *src
}

func fbDuration(value string) (fb.Duration, error) {
	if strings.TrimSpace(value) == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("invalid duration %q: %w", value, err)
	}
	if d < 0 {
		return 0, fmt.Errorf("duration %q must not be negative", value)
	}
	return fb.Duration(d), nil
}

func writeFBScreenshot(dir string, data []byte) (string, error) {
	if dir == "" {
		return "", errors.New("screenshot directory is not configured")
	}
	if len(data) == 0 {
		return "", errors.New("browser returned an empty screenshot")
	}
	if len(data) > 8<<20 {
		return "", errors.New("screenshot exceeds 8 MiB limit")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	var token [8]byte
	if _, err := rand.Read(token[:]); err != nil {
		return "", err
	}
	name := "shot-" + time.Now().UTC().Format("20060102T150405.000000000") + "-" + hex.EncodeToString(token[:]) + ".png"
	path := filepath.Join(dir, name)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	pruneFBScreenshots(dir, fbMaxScreenshots)
	return path, nil
}

// pruneFBScreenshots bounds persisted screenshot files to the newest keep
// entries. Only runtime-generated shot-*.png names are considered, so
// pre-existing user files in the directory are never removed.
func pruneFBScreenshots(dir string, keep int) {
	if keep <= 0 {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var shots []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, "shot-") && strings.HasSuffix(name, ".png") {
			shots = append(shots, name)
		}
	}
	if len(shots) <= keep {
		return
	}
	sort.Strings(shots)
	for _, name := range shots[:len(shots)-keep] {
		_ = os.Remove(filepath.Join(dir, name))
	}
}

func compactJSON(v any) string {
	encoded, err := json.Marshal(v)
	if err != nil {
		return `{}`
	}
	return string(encoded)
}
