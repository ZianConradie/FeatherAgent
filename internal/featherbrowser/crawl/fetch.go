package crawl

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/featheragent/featheragent/internal/featherbrowser/network"
)

var (
	ErrRobots            = errors.New("robots policy disallows access")
	ErrRobotsUnavailable = errors.New("robots policy unavailable")
	ErrBudget            = errors.New("crawl resource limit reached")
	ErrRedirect          = errors.New("crawl redirect rejected")
	errNotFound          = errors.New("crawl resource not found")
)

type httpStatusError struct{ status int }

func (e *httpStatusError) Error() string { return fmt.Sprintf("HTTP status %d", e.status) }
func (e *httpStatusError) Is(target error) bool {
	return target == errNotFound && (e.status == 404 || e.status == 410)
}
func (e *httpStatusError) retryable() bool {
	return e.status == 408 || e.status == 425 || e.status == 429 || e.status >= 500
}

type Network interface {
	Do(context.Context, network.Request) (*network.Response, error)
}
type robotEntry struct {
	ready chan struct{}
	rules robots
	err   error
}

func privateResponse(h http.Header) bool {
	cc := strings.ToLower(strings.Join(h.Values("Cache-Control"), ","))
	return len(h.Values("Set-Cookie")) > 0 || strings.Join(h.Values("Vary"), "") != "" || strings.Contains(cc, "private") || strings.Contains(cc, "no-store")
}

type transport struct {
	net            Network
	scope          scope
	opts           Options
	mu             sync.Mutex
	robots         map[string]*robotEntry
	next           map[string]time.Time
	delays         map[string]time.Duration
	headers        map[string]string
	private        map[string]bool
	allowed        map[string]bool
	used, reserved int64
	requests       int
	limited        bool
	changed        chan struct{}
}

func newTransport(n Network, s scope, o Options) *transport {
	return &transport{net: n, scope: s, opts: o, robots: map[string]*robotEntry{}, next: map[string]time.Time{}, delays: map[string]time.Duration{}, headers: map[string]string{}, private: map[string]bool{}, allowed: map[string]bool{}, changed: make(chan struct{})}
}
func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// paceDelay reserves a dispatch slot or returns the time until one is available.
func (t *transport) paceDelay(host string, now time.Time) time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	if at := t.next[host]; at.After(now) {
		return at.Sub(now)
	}
	t.next[host] = now.Add(max(t.opts.Delay, t.delays[host]))
	return 0
}

// pace rechecks the deadline after waking, including cooldowns learned while
// waiting. This controls dispatch to the shared network client.
func (t *transport) pace(ctx context.Context, host string) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		delay := t.paceDelay(host, time.Now())
		if delay <= 0 {
			return nil
		}
		if err := sleep(ctx, delay); err != nil {
			return err
		}
	}
}

func (t *transport) observeRetryAfter(host, value string) {
	value = strings.TrimSpace(value)
	if value == "" {
		return
	}
	var until time.Time
	if seconds, err := strconv.ParseUint(value, 10, 64); err == nil {
		seconds = min(seconds, uint64(86400))
		until = time.Now().Add(time.Duration(seconds) * time.Second)
	} else if at, err := http.ParseTime(value); err == nil {
		until = at
	} else {
		return
	}
	t.mu.Lock()
	if until.After(t.next[host]) {
		t.next[host] = until
	}
	t.mu.Unlock()
}

// reserve limits concurrent reads before issuing a request. Failed reads are
// charged their reservation because their partial body size is unknown.
func (t *transport) reserve(ctx context.Context, cap int64) (int64, error) {
	for {
		t.mu.Lock()
		if t.requests >= t.opts.MaxRequests {
			t.limited = true
			t.mu.Unlock()
			return 0, ErrBudget
		}
		available := t.opts.MaxBytes - t.used - t.reserved
		if available > 0 {
			n := min(available, cap)
			t.reserved += n
			t.requests++
			t.mu.Unlock()
			return n, nil
		}
		if t.reserved == 0 {
			t.limited = true
			t.mu.Unlock()
			return 0, ErrBudget
		}
		ch := t.changed
		t.mu.Unlock()
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-ch:
		}
	}
}
func (t *transport) release(n, used int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.reserved -= n
	t.used += min(n, max(int64(0), used))
	close(t.changed)
	t.changed = make(chan struct{})
}
func (t *transport) stats() (int, int64) { t.mu.Lock(); defer t.mu.Unlock(); return t.requests, t.used }
func (t *transport) raw(ctx context.Context, raw string, cap int64) (*network.Response, error) {
	for attempt := 0; ; attempt++ {
		if err := t.pace(ctx, origin(raw)); err != nil {
			return nil, err
		}
		n, err := t.reserve(ctx, cap)
		if err != nil {
			return nil, err
		}
		op, cancel := context.WithTimeout(ctx, t.opts.RequestTimeout)
		r, err := t.net.Do(op, network.Request{Method: "GET", URL: raw, Headers: http.Header{"User-Agent": {Agent + "/0.1"}}, NoRedirect: true, NoRetry: true, MaxBytes: n})
		cancel()
		if err != nil {
			t.release(n, n)
			if n < cap && (errors.Is(err, network.ErrResponseTooLarge) || errors.Is(err, network.ErrDecompressedTooLarge)) {
				t.mu.Lock()
				t.limited = true
				t.mu.Unlock()
				return nil, ErrBudget
			}
			return nil, err
		}
		t.release(n, r.DownloadedBytes)
		t.observeRetryAfter(origin(raw), r.Headers.Get("Retry-After"))
		if r.DownloadedBytes == 0 && len(r.Body) > 0 {
			return nil, errors.New("invalid network byte accounting")
		}
		retry := r.StatusCode == 408 || r.StatusCode == 425 || r.StatusCode == 429 || r.StatusCode == 500 || r.StatusCode == 502 || r.StatusCode == 503 || r.StatusCode == 504
		if !retry || attempt >= t.opts.Retries {
			return r, nil
		}
		wait := time.Duration(200*(1<<attempt)) * time.Millisecond
		if v := strings.TrimSpace(r.Headers.Get("Retry-After")); v != "" {
			var d time.Duration
			if sec, e := strconv.ParseInt(v, 10, 64); e == nil && sec >= 0 && sec <= 86400 {
				d = time.Duration(sec) * time.Second
			} else if at, e := http.ParseTime(v); e == nil {
				d = time.Until(at)
			} else {
				return r, nil
			}
			if d > 5*time.Second {
				return r, nil
			}
			wait = max(wait, d)
		}
		if err = sleep(ctx, wait); err != nil {
			return nil, err
		}
	}
}
func (t *transport) check(ctx context.Context, raw string) error {
	n, e := Normalize(raw)
	if e != nil {
		return e
	}
	if !t.scope.allows(n) {
		return ErrScope
	}
	host := origin(n)
	t.mu.Lock()
	if t.scope.mode == "unrestricted" && domainHostname(n) != t.scope.domain && !t.allowed[domainHostname(n)] {
		t.mu.Unlock()
		if score(n, t.opts.Query) == 0 {
			return ErrScope
		}
		t.mu.Lock()
		t.allowed[domainHostname(n)] = true
	}
	entry, ok := t.robots[host]
	if !ok {
		if len(t.robots) >= 256 {
			t.limited = true
			t.mu.Unlock()
			return ErrBudget
		}
		entry = &robotEntry{ready: make(chan struct{})}
		t.robots[host] = entry
		t.mu.Unlock()
		rules, loadErr := t.loadRobots(ctx, host)
		t.mu.Lock()
		entry.rules = rules
		entry.err = loadErr
		t.delays[host] = rules.delay
		close(entry.ready)
		t.mu.Unlock()
	} else {
		t.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-entry.ready:
		}
	}
	if entry.err != nil {
		return entry.err
	}
	if !entry.rules.allows(n) {
		return ErrRobots
	}
	return nil
}
func (t *transport) loadRobots(ctx context.Context, host string) (robots, error) {
	raw := host + "/robots.txt"
	for i := 0; i <= t.opts.MaxRedirects; i++ {
		r, e := t.raw(ctx, raw, 512<<10)
		if e != nil {
			if errors.Is(e, ErrBudget) || errors.Is(e, context.Canceled) || errors.Is(e, context.DeadlineExceeded) {
				return robots{denied: true}, e
			}
			return robots{denied: true}, fmt.Errorf("%w: %w", ErrRobotsUnavailable, e)
		}
		if r.StatusCode >= 200 && r.StatusCode < 300 {
			return parseRobots(r.Body), nil
		}
		if r.StatusCode == 404 || r.StatusCode == 410 {
			return robots{}, nil
		}
		if r.StatusCode >= 300 && r.StatusCode < 400 {
			next, e := resolve(raw, r.Headers.Get("Location"))
			if e != nil || r.Headers.Get("Location") == "" || origin(next) != host {
				return robots{denied: true}, nil
			}
			raw = next
			continue
		}
		if r.StatusCode >= 500 || r.StatusCode == 429 {
			return robots{denied: true}, fmt.Errorf("%w: %w", ErrRobotsUnavailable, &httpStatusError{r.StatusCode})
		}
		return robots{denied: true}, nil
	}
	return robots{denied: true}, nil
}
func (t *transport) page(ctx context.Context, raw string, cap int64) (string, *network.Response, error) {
	seen := map[string]bool{}
	for i := 0; i <= t.opts.MaxRedirects; i++ {
		if seen[raw] {
			return "", nil, ErrRedirect
		}
		seen[raw] = true
		if err := t.check(ctx, raw); err != nil {
			return "", nil, err
		}
		r, e := t.raw(ctx, raw, cap)
		if e != nil {
			return "", nil, e
		}
		if r.StatusCode >= 300 && r.StatusCode < 400 {
			loc := r.Headers.Get("Location")
			if loc == "" {
				return "", nil, ErrRedirect
			}
			raw, e = resolve(raw, loc)
			if e != nil {
				return "", nil, ErrRedirect
			}
			continue
		}
		if r.StatusCode == 404 || r.StatusCode == 410 {
			return raw, r, &httpStatusError{r.StatusCode}
		}
		if r.StatusCode < 200 || r.StatusCode >= 300 {
			return raw, r, &httpStatusError{r.StatusCode}
		}
		return raw, r, nil
	}
	return "", nil, ErrRedirect
}

// Browser traffic goes through the same scope, robots, pacing and byte
// accounting as the HTTP tier. Redirects are exposed to Chromium for checking
// again on the next intercepted request.
func (t *transport) Do(ctx context.Context, q network.Request) (*network.Response, error) {
	if q.Method != "GET" {
		return nil, ErrScope
	}
	if err := t.check(ctx, q.URL); err != nil {
		return nil, err
	}
	key, err := Normalize(q.URL)
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	if _, exists := t.headers[key]; !exists && len(t.headers) >= 4096 {
		t.limited = true
		t.mu.Unlock()
		return nil, ErrBudget
	}
	if _, exists := t.headers[key]; !exists {
		t.headers[key] = ""
	}
	t.mu.Unlock()
	r, err := t.raw(ctx, q.URL, 4<<20)
	t.mu.Lock()
	if err != nil {
		t.private[key] = true
	} else {
		a, b := directives(t.headers[key])
		c, d := directives(strings.Join(r.Headers.Values("X-Robots-Tag"), ","))
		var flags []string
		if a || c {
			flags = append(flags, "noindex")
		}
		if b || d {
			flags = append(flags, "nofollow")
		}
		t.headers[key] = strings.Join(flags, ",")
		t.private[key] = t.private[key] || privateResponse(r.Headers) || q.Headers.Get("Cookie") != "" || q.Headers.Get("Authorization") != ""
	}
	t.mu.Unlock()
	return r, err
}
func (t *transport) Get(ctx context.Context, raw string) (*network.Response, error) {
	_, r, e := t.page(ctx, raw, 4<<20)
	return r, e
}

// authorize records the domain of an explicitly relevant discovered link.
func (t *transport) authorize(raw string) {
	t.mu.Lock()
	t.allowed[domainHostname(raw)] = true
	t.mu.Unlock()
}

func (t *transport) limitHit() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.limited
}
