package featherbrowser

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/featheragent/featheragent/internal/featherbrowser/browser"
	"github.com/featheragent/featheragent/internal/featherbrowser/extract"
	"github.com/featheragent/featheragent/internal/featherbrowser/security"
)

// BrowserOptions configures an isolated session. ProfileDir explicitly opts
// into a dedicated persistent Chromium profile. An empty path is temporary.
type BrowserOptions struct {
	Engine      string
	Executable  string
	ProfileDir  string
	Headed      bool
	Resources   []string
	Private     bool
	IdleTimeout time.Duration
}
type BrowserAction = browser.Action
type BrowserSnapshot = browser.Snapshot
type BrowserElement = browser.Element

// BrowserSession owns tabs and cookies until closed or its idle timeout expires.
type BrowserSession struct {
	owner    *Client
	life     context.Context
	cancel   context.CancelFunc
	inner    *browser.Session
	gate     chan struct{}
	done     chan struct{}
	finished chan struct{}
	mu       sync.Mutex
	timer    *time.Timer
	idle     time.Duration
	closed   bool
	stop     func() bool
	private  bool
	eligible *atomic.Bool
	chromium bool
}

func browserError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, browser.ErrEngine):
		return NewError("BROWSER_UNAVAILABLE", err.Error(), false, err)
	case errors.Is(err, browser.ErrNavigation):
		return NewError("BROWSER_ERROR", err.Error(), true, err)
	case errors.Is(err, browser.ErrAction):
		return NewError("ACTION_DENIED", err.Error(), false, err)
	case errors.Is(err, browser.ErrReference):
		return NewError("STALE_REFERENCE", err.Error(), false, err)
	case errors.Is(err, browser.ErrClosed):
		return NewError("SESSION_CLOSED", err.Error(), false, err)
	case errors.Is(err, browser.ErrLimit):
		return NewError("INVALID_ARGUMENT", err.Error(), false, err)
	default:
		return wrapExtractError(err)
	}
}

// OpenBrowser opens a session bound to ctx. Use a long-lived context for
// multiple operations and call Close when finished.
func (c *Client) OpenBrowser(ctx context.Context, o BrowserOptions) (*BrowserSession, error) {
	if err := validateContext(ctx); err != nil {
		return nil, err
	}
	if c == nil {
		return nil, browserError(browser.ErrClosed)
	}
	c.browserMu.Lock()
	defer c.browserMu.Unlock()
	if c.closed || c.network == nil {
		return nil, browserError(browser.ErrClosed)
	}
	if len(c.browsers) >= 4 {
		return nil, browserError(browser.ErrLimit)
	}
	if o.Engine == "" {
		o.Engine = c.cfg.Browser.Engine
	}
	if o.IdleTimeout == 0 {
		o.IdleTimeout = 5 * time.Minute
	}
	if o.IdleTimeout < time.Second || o.IdleTimeout > time.Hour {
		return nil, browserError(browser.ErrLimit)
	}
	for _, r := range o.Resources {
		if r != "image" && r != "media" && r != "font" {
			return nil, browserError(browser.ErrAction)
		}
	}
	if o.ProfileDir != "" && o.Engine != "chromium" {
		return nil, browserError(browser.ErrAction)
	}
	if o.ProfileDir != "" {
		if o.Private || c.cfg.Cache.Mode == "private" || c.cfg.Cache.Mode == "stateless" || c.cfg.Security.Offline {
			return nil, browserError(browser.ErrAction)
		}
		if err := prepareProfile(o.ProfileDir); err != nil {
			return nil, browserError(err)
		}
	}
	fetcher := &cachedFetcher{network: c.network, public: c.store, private: c.privateStore, ttl: c.cfg.Cache.TTL.Duration(), offline: c.cfg.Security.Offline, maxBytes: c.cfg.Network.MaxDecompressedBytes}
	eligible := new(atomic.Bool)
	fetch := func(ctx context.Context, raw string) (string, []byte, bool, error) {
		state := &fetchState{private: o.Private}
		f, err := fetcher.Fetch(context.WithValue(ctx, fetchStateKey{}, state), raw)
		if err != nil {
			eligible.Store(false)
			return "", nil, false, err
		}
		eligible.Store(state.indexable)
		return f.FinalURL, f.Body, f.Stale, nil
	}
	life, cancel := context.WithCancel(ctx)
	inner, err := browser.Open(life, c.network, browser.Options{Engine: o.Engine, Headless: c.cfg.Browser.Headless && !o.Headed, Executable: o.Executable, ProfileDir: o.ProfileDir, Resources: append([]string(nil), o.Resources...), Fetch: fetch, MaxRedirects: c.cfg.Network.MaxRedirects}, c.cfg.Security.Offline, c.cfg.Network.Timeout.Duration())
	if err != nil {
		cancel()
		return nil, browserError(err)
	}
	// A headed browser permits manual interaction outside the typed action
	// API. Treat all its rendered content as private for shared indexing.
	headed := o.Engine == "chromium" && (o.Headed || !c.cfg.Browser.Headless)
	s := &BrowserSession{owner: c, life: life, cancel: cancel, inner: inner, gate: make(chan struct{}, 1), done: make(chan struct{}), finished: make(chan struct{}), idle: o.IdleTimeout, private: o.Private || headed || o.ProfileDir != "" || c.cfg.Cache.Mode == "private" || c.cfg.Cache.Mode == "stateless", eligible: eligible, chromium: o.Engine == "chromium"}
	if c.browsers == nil {
		c.browsers = make(map[*BrowserSession]struct{})
	}
	c.browsers[s] = struct{}{}
	s.timer = time.AfterFunc(s.idle, func() { _ = s.Close() })
	s.mu.Lock()
	s.stop = context.AfterFunc(ctx, func() { _ = s.Close() })
	s.mu.Unlock()
	return s, nil
}

func prepareProfile(dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(abs, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return err
	}
	if !info.IsDir() || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return browser.ErrAction
	}
	marker := filepath.Join(abs, ".featherbrowser-profile")
	if st, err := os.Lstat(marker); err == nil {
		if !st.Mode().IsRegular() {
			return browser.ErrAction
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return browser.ErrAction
	}
	f, err := os.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	return f.Close()
}

func (s *BrowserSession) Close() error {
	s.mu.Lock()
	if s.closed {
		finished := s.finished
		s.mu.Unlock()
		<-finished
		return nil
	}
	s.closed = true
	s.cancel()
	close(s.done)
	if s.timer != nil {
		s.timer.Stop()
	}
	if s.stop != nil {
		s.stop()
	}
	s.mu.Unlock()
	err := s.inner.Close()
	// Wait for extraction or other work outside the inner session lock too.
	s.gate <- struct{}{}
	<-s.gate
	s.owner.browserMu.Lock()
	delete(s.owner.browsers, s)
	s.owner.browserMu.Unlock()
	close(s.finished)
	return err
}

func browserCall[T any](s *BrowserSession, ctx context.Context, fn func(context.Context) (T, error)) (T, error) {
	var zero T
	if ctx == nil {
		return zero, NewError("INVALID_ARGUMENT", "context must not be nil", false, nil)
	}
	select {
	case <-ctx.Done():
		return zero, browserError(ctx.Err())
	case <-s.done:
		return zero, browserError(browser.ErrClosed)
	case s.gate <- struct{}{}:
	}
	defer func() { <-s.gate }()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return zero, browserError(browser.ErrClosed)
	}
	s.timer.Stop()
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if !s.closed {
			s.timer.Reset(s.idle)
		}
		s.mu.Unlock()
	}()
	op, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.life, cancel)
	defer func() { stop(); cancel() }()
	if s.life.Err() != nil {
		cancel()
	}
	v, err := fn(op)
	return v, browserError(err)
}

func (s *BrowserSession) Navigate(ctx context.Context, tab, url string) (BrowserSnapshot, error) {
	return browserCall(s, ctx, func(ctx context.Context) (BrowserSnapshot, error) { return s.inner.Navigate(ctx, tab, url) })
}
func (s *BrowserSession) Read(ctx context.Context, tab, previous string) (BrowserSnapshot, error) {
	return browserCall(s, ctx, func(ctx context.Context) (BrowserSnapshot, error) { return s.inner.Read(ctx, tab, previous) })
}
func (s *BrowserSession) Act(ctx context.Context, tab string, a BrowserAction) (BrowserSnapshot, error) {
	return browserCall(s, ctx, func(ctx context.Context) (BrowserSnapshot, error) { return s.inner.Act(ctx, tab, a) })
}
func (s *BrowserSession) NewTab(ctx context.Context) (string, error) {
	return browserCall(s, ctx, func(ctx context.Context) (string, error) { return s.inner.NewTab(ctx) })
}
func (s *BrowserSession) CloseTab(ctx context.Context, tab string) error {
	_, err := browserCall(s, ctx, func(ctx context.Context) (bool, error) { return true, s.inner.CloseTab(tab) })
	return err
}
func (s *BrowserSession) Screenshot(ctx context.Context, tab string) ([]byte, error) {
	return browserCall(s, ctx, func(ctx context.Context) ([]byte, error) { return s.inner.Screenshot(ctx, tab) })
}

// Download requires explicit authorization and never overwrites an existing file.
func (s *BrowserSession) Download(ctx context.Context, url, dir, name string, authorized bool) error {
	_, err := browserCall(s, ctx, func(ctx context.Context) (bool, error) {
		return true, s.inner.Download(ctx, url, dir, name, authorized)
	})
	return err
}

// DownloadBytes retrieves an explicitly authorized download without writing
// sensitive content to a temporary file. The shared network byte limits apply.
func (s *BrowserSession) DownloadBytes(ctx context.Context, url string, authorized bool) ([]byte, error) {
	return browserCall(s, ctx, func(ctx context.Context) ([]byte, error) { return s.inner.DownloadBytes(ctx, url, authorized) })
}

// Extract converts the current rendered document with the shared extraction
// pipeline. It does not persist rendered pages, which may contain private data.
func (s *BrowserSession) Extract(ctx context.Context, tab string, request ExtractRequest) (ExtractResponse, error) {
	return browserCall(s, ctx, func(ctx context.Context) (ExtractResponse, error) {
		url, body, err := s.inner.HTML(ctx, tab)
		if err != nil {
			return ExtractResponse{}, err
		}
		if url == "" {
			return ExtractResponse{}, security.ErrInvalidURL
		}
		request.URL = url
		f := &extract.Fetched{URL: url, FinalURL: url, ContentType: "text/html", Body: body, StatusCode: 200, RetrievedAt: time.Now().UTC(), CacheStatus: "browser"}
		p := extract.NewPipeline(fixedFetcher{f}, s.owner.cfg.Extract.Format, s.owner.cfg.Extract.MaxChars)
		r, err := p.Extract(ctx, request)
		if err != nil {
			return ExtractResponse{}, err
		}
		return *r, nil
	})
}

// ExtractAndStore explicitly publishes the current document to the shared
// local index when the session and observed responses permit caching.
func (s *BrowserSession) ExtractAndStore(ctx context.Context, tab string, request ExtractRequest) (ExtractResponse, error) {
	return browserCall(s, ctx, func(ctx context.Context) (ExtractResponse, error) {
		url, body, err := s.inner.HTML(ctx, tab)
		if err != nil {
			return ExtractResponse{}, err
		}
		if url == "" {
			return ExtractResponse{}, security.ErrInvalidURL
		}
		request.URL = url
		f := &extract.Fetched{URL: url, FinalURL: url, ContentType: "text/html", Body: body, StatusCode: 200, RetrievedAt: time.Now().UTC(), CacheStatus: "browser"}
		p := extract.NewPipeline(fixedFetcher{f}, s.owner.cfg.Extract.Format, s.owner.cfg.Extract.MaxChars)
		r, err := p.Extract(ctx, request)
		if err != nil {
			return ExtractResponse{}, err
		}
		r.StorageStatus = "not_indexed"
		if !s.private && !request.Private && s.owner.store != nil && (s.chromium && s.inner.Cacheable() || !s.chromium && s.eligible.Load()) {
			generation, e := s.owner.store.Generation(ctx)
			if e == nil {
				r.StorageStatus = s.owner.indexDocument(ctx, &fetchState{fetched: f, indexable: true, generation: generation})
			}
		}
		if ctx.Err() != nil {
			return ExtractResponse{}, ctx.Err()
		}
		return *r, nil
	})
}

// BrowserAccessibleNode is a role and accessible name from Chromium's tree.
type BrowserAccessibleNode = browser.AccessibleNode

// Accessibility returns a compact accessibility tree for the current tab.
func (s *BrowserSession) Accessibility(ctx context.Context, tab string) ([]BrowserAccessibleNode, error) {
	return browserCall(s, ctx, func(ctx context.Context) ([]BrowserAccessibleNode, error) { return s.inner.Accessibility(ctx, tab) })
}
