// Package crawl implements bounded, policy-aware local crawling.
package crawl

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/featheragent/featheragent/internal/featherbrowser/browser"
	"github.com/featheragent/featheragent/internal/featherbrowser/extract"
	"github.com/featheragent/featheragent/internal/featherbrowser/network"
	"github.com/featheragent/featheragent/internal/featherbrowser/security"
)

type Options struct {
	URL, Scope, Query, Order, Engine                                                string
	MaxPages, MaxDepth, Workers, MaxRequests, MaxOutputChars, Retries, MaxRedirects int
	MaxBytes                                                                        int64
	MaxDuration, RequestTimeout, Delay                                              time.Duration
	DisableSitemaps                                                                 bool
	Seeds                                                                           []string
	BrowserExecutable                                                               string
}
type Page struct {
	URL           string    `json:"url"`
	Title         string    `json:"title,omitempty"`
	Chars         int       `json:"chars,omitempty"`
	SourceURL     string    `json:"source_url,omitempty"`
	Canonical     string    `json:"canonical,omitempty"`
	Depth         int       `json:"depth"`
	DocumentID    string    `json:"document_id,omitempty"`
	Revision      string    `json:"revision,omitempty"`
	RetrievedAt   time.Time `json:"retrieved_at,omitempty"`
	StorageStatus string    `json:"storage_status,omitempty"`
	DuplicateOf   string    `json:"duplicate_of,omitempty"`
	NoIndex       bool      `json:"noindex,omitempty"`
	Stale         bool      `json:"stale,omitempty"`
}
type Failure struct {
	URL        string `json:"url"`
	Depth      int    `json:"depth"`
	Code       string `json:"code"`
	StatusCode int    `json:"status_code,omitempty"`
	Retryable  bool   `json:"retryable,omitempty"`
}
type Result struct {
	State           string    `json:"state"`
	Reason          string    `json:"reason,omitempty"`
	Index           []Page    `json:"index"`
	Failures        []Failure `json:"failures"`
	Attempted       int       `json:"attempted"`
	Requests        int       `json:"requests"`
	Bytes           int64     `json:"bytes"`
	Pending         int       `json:"pending"`
	InFlight        int       `json:"in_flight"`
	Warnings        []string  `json:"warnings,omitempty"`
	OutputTruncated bool      `json:"output_truncated,omitempty"`
}
type Process func(context.Context, *extract.Fetched) (Page, error)
type item struct {
	url               string
	depth, seq, score int
}
type fetched struct {
	item    item
	source  *extract.Fetched
	links   linkSet
	err     error
	private bool
}

var ErrOptions = errors.New("invalid crawl options")

func validate(o Options) (scope, error) {
	s, e := makeScope(o.URL, o.Scope)
	if e != nil {
		return s, e
	}
	if o.Order != "bfs" && o.Order != "dfs" && o.Order != "relevance" || o.Engine != "http" && o.Engine != "chromium" ||
		o.MaxPages < 1 || o.MaxPages > 10000 || o.MaxDepth < 0 || o.MaxDepth > 100 || o.Workers < 1 || o.Workers > 32 ||
		o.MaxRequests < 1 || o.MaxRequests > 100000 || o.MaxBytes < 1 || o.MaxOutputChars < 1024 || o.MaxOutputChars > 10<<20 ||
		o.MaxDuration <= 0 || o.MaxDuration > 24*time.Hour || o.RequestTimeout <= 0 || o.RequestTimeout > time.Hour ||
		o.Delay < 0 || o.Delay > 24*time.Hour || o.Retries < 0 || o.Retries > 2 || o.MaxRedirects < 0 || o.MaxRedirects > 20 ||
		len(o.Query) > 8192 || len(o.Seeds) > 500 {
		return s, ErrOptions
	}
	if (o.Order == "relevance" || o.Scope == "unrestricted") && strings.TrimSpace(o.Query) == "" {
		return s, ErrOptions
	}
	if o.Engine == "chromium" && o.Workers > 4 {
		return s, ErrOptions
	}
	return s, nil
}

// Validate checks options without starting network work.
func Validate(o Options) error { _, err := validate(o); return err }

// Job owns a cancellable crawl. Pause drains dispatched work; Resume
// continues the same frontier. Snapshots are defensive copies.
type Job struct {
	mu         sync.Mutex
	result     Result
	pause      bool
	wake       chan struct{}
	done       chan struct{}
	cancel     context.CancelFunc
	ctx        context.Context
	transport  *transport
	opts       Options
	scope      scope
	process    Process
	invalidate func(context.Context, *extract.Fetched) error
	output     int
}

func Start(ctx context.Context, n Network, o Options, process Process, invalidate ...func(context.Context, *extract.Fetched) error) (*Job, error) {
	if ctx == nil || n == nil || process == nil {
		return nil, ErrOptions
	}
	s, e := validate(o)
	if e != nil {
		return nil, e
	}
	life, cancel := context.WithTimeout(ctx, o.MaxDuration)
	j := &Job{ctx: life, cancel: cancel, opts: o, scope: s, process: process, transport: newTransport(n, s, o), wake: make(chan struct{}), done: make(chan struct{}), output: 512}
	if len(invalidate) > 0 {
		j.invalidate = invalidate[0]
	}
	j.result = Result{State: "running", Index: []Page{}, Failures: []Failure{}}
	go j.run()
	return j, nil
}
func (j *Job) signal() { close(j.wake); j.wake = make(chan struct{}) }
func (j *Job) Pause() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.result.State != "running" {
		return false
	}
	j.pause = true
	j.result.State = "pausing"
	j.signal()
	return true
}
func (j *Job) Resume() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	if !j.pause {
		return false
	}
	j.pause = false
	j.result.State = "running"
	j.signal()
	return true
}
func (j *Job) Cancel()               { j.cancel() }
func (j *Job) Done() <-chan struct{} { return j.done }
func (j *Job) Snapshot() Result {
	j.mu.Lock()
	defer j.mu.Unlock()
	r := j.result
	r.Index = append([]Page{}, r.Index...)
	r.Failures = append([]Failure{}, r.Failures...)
	r.Warnings = append([]string(nil), r.Warnings...)
	r.Requests, r.Bytes = j.transport.stats()
	return r
}
func (j *Job) Wait(ctx context.Context) (Result, error) {
	if ctx == nil {
		return Result{}, ErrOptions
	}
	select {
	case <-j.done:
		return j.Snapshot(), nil
	case <-ctx.Done():
		return j.Snapshot(), ctx.Err()
	}
}
func (j *Job) gate() bool {
	for {
		j.mu.Lock()
		if !j.pause {
			j.mu.Unlock()
			return j.ctx.Err() == nil
		}
		j.result.State = "paused"
		ch := j.wake
		j.mu.Unlock()
		select {
		case <-j.ctx.Done():
			return false
		case <-ch:
		}
	}
}
func (j *Job) finish(state, reason string) {
	j.mu.Lock()
	j.result.State = state
	j.result.Reason = reason
	j.pause = false
	j.mu.Unlock()
}
func (j *Job) addOutput(v any) bool {
	b, _ := json.Marshal(v)
	n := utf8.RuneCount(b) + 1
	if j.output+n > j.opts.MaxOutputChars {
		j.result.OutputTruncated = true
		return false
	}
	j.output += n
	return true
}
func (j *Job) warning(s string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if len(j.result.Warnings) < 8 && j.addOutput(s) {
		j.result.Warnings = append(j.result.Warnings, s)
	}
}
func score(raw, query string) int {
	words := strings.Fields(strings.ToLower(query))
	n := 0
	raw = strings.ToLower(raw)
	if len(words) > 64 {
		words = words[:64]
	}
	for _, w := range words {
		if strings.Contains(raw, w) {
			n++
		}
	}
	return n
}
func (j *Job) fetch(it item) fetched {
	f := fetched{item: it}
	if j.opts.Engine == "chromium" {
		s, e := browser.Open(j.ctx, j.transport, browser.Options{Engine: "chromium", Headless: true, Executable: j.opts.BrowserExecutable, MaxRedirects: j.opts.MaxRedirects}, false, j.opts.RequestTimeout)
		if e != nil {
			f.err = e
			return f
		}
		defer s.Close()
		_, e = s.Navigate(j.ctx, "", it.url)
		if e != nil {
			f.err = e
			return f
		}
		u, b, e := s.HTML(j.ctx, "")
		if e != nil {
			f.err = e
			return f
		}
		if !j.scope.allows(u) {
			f.err = ErrScope
			return f
		}
		f.source = &extract.Fetched{URL: it.url, FinalURL: u, Body: b, ContentType: "text/html", StatusCode: 200, RetrievedAt: time.Now().UTC(), CacheStatus: "crawl-browser"}
		j.transport.mu.Lock()
		key, _ := Normalize(u)
		header := j.transport.headers[key]
		private, known := j.transport.private[key]
		f.private = !known || private || !s.Cacheable()
		j.transport.mu.Unlock()
		f.links = linksFrom(u, b, header)
	} else {
		u, r, e := j.transport.page(j.ctx, it.url, 4<<20)
		if e != nil {
			if r != nil {
				ni, _ := directives(strings.Join(r.Headers.Values("X-Robots-Tag"), ","))
				if privateResponse(r.Headers) || ni {
					f.source = &extract.Fetched{URL: it.url, FinalURL: u}
					f.private = true
				}
			}
			f.err = e
			return f
		}
		f.source = &extract.Fetched{URL: it.url, FinalURL: u, Body: r.Body, ContentType: r.Headers.Get("Content-Type"), StatusCode: r.StatusCode, RetrievedAt: time.Now().UTC(), CacheStatus: "crawl"}
		f.private = privateResponse(r.Headers)
		if strings.Contains(strings.ToLower(r.Headers.Get("Content-Type")), "html") {
			f.links = linksFrom(u, r.Body, strings.Join(r.Headers.Values("X-Robots-Tag"), ","), r.Headers.Get("Content-Type"))
		} else {
			f.links.noindex, f.links.nofollow = directives(strings.Join(r.Headers.Values("X-Robots-Tag"), ","))
		}
	}
	return f
}
func failureCode(e error) string {
	switch {
	case errors.Is(e, security.ErrBlockedPrivateNetwork):
		return "PRIVATE_NETWORK_BLOCKED"
	case errors.Is(e, context.Canceled):
		return "CANCELED"
	case errors.Is(e, context.DeadlineExceeded):
		return "TIMEOUT"
	case errors.Is(e, network.ErrRateLimited):
		return "RATE_LIMITED"
	case errors.Is(e, ErrRobotsUnavailable):
		return "ROBOTS_UNAVAILABLE"
	case errors.Is(e, ErrURL):
		return "INVALID_URL"
	case errors.As(e, new(*httpStatusError)):
		return "HTTP_ERROR"
	case errors.Is(e, ErrRobots):
		return "ROBOTS_DENIED"
	case errors.Is(e, ErrScope):
		return "OUT_OF_SCOPE"
	case errors.Is(e, ErrBudget):
		return "LIMIT"
	case errors.Is(e, ErrRedirect):
		return "REDIRECT"
	case errors.Is(e, network.ErrResponseTooLarge), errors.Is(e, network.ErrDecompressedTooLarge):
		return "RESPONSE_TOO_LARGE"
	default:
		return "FETCH_FAILED"
	}
}
func failureFor(it item, err error) Failure {
	f := Failure{URL: it.url, Depth: it.depth, Code: failureCode(err)}
	var status *httpStatusError
	if errors.As(err, &status) {
		f.StatusCode = status.status
		f.Retryable = status.retryable()
	}
	if f.Code == "TIMEOUT" || f.Code == "RATE_LIMITED" {
		f.Retryable = true
	}
	return f
}
func (j *Job) run() {
	defer close(j.done)
	defer j.cancel()
	seen := map[string]int{}
	hashes := map[[32]byte]string{}
	front := []item{}
	seq := 0
	frontierLimited := false
	enqueue := func(raw string, depth int, label string) {
		n, e := Normalize(raw)
		if e != nil || !j.scope.allows(n) || depth > j.opts.MaxDepth {
			return
		}
		old, exists := seen[n]
		if exists && old <= depth {
			return
		}
		if !exists && len(seen) >= min(50000, j.opts.MaxPages*50+500) {
			frontierLimited = true
			return
		}
		// External discovery requires a match to the supplied query.
		if j.scope.mode == "unrestricted" && domainHostname(n) != j.scope.domain && score(n+" "+label, j.opts.Query) == 0 {
			return
		}
		if j.scope.mode == "unrestricted" && domainHostname(n) != j.scope.domain {
			j.transport.authorize(n)
		}
		seen[n] = depth
		seq++
		front = append(front, item{n, depth, seq, score(n+" "+label, j.opts.Query)})
	}
	root, _ := Normalize(j.opts.URL)
	enqueue(root, 0, "")
	for _, s := range j.opts.Seeds {
		enqueue(s, 1, "")
	}
	j.mu.Lock()
	j.result.Pending = len(front)
	j.mu.Unlock()
	mapsDone := false
	processed := map[string]int{}
	indexPos := map[string]int{}
	for len(front) > 0 {
		if !j.gate() {
			break
		}
		j.mu.Lock()
		attempted := j.result.Attempted
		truncated := j.result.OutputTruncated
		j.mu.Unlock()
		if attempted >= j.opts.MaxPages {
			j.finish("completed", "page_limit")
			return
		}
		if truncated {
			j.finish("limited", "output_limit")
			return
		}
		sort.SliceStable(front, func(a, b int) bool {
			x, y := front[a], front[b]
			switch j.opts.Order {
			case "dfs":
				if x.depth != y.depth {
					return x.depth > y.depth
				}
				return x.seq > y.seq
			case "relevance":
				if x.score != y.score {
					return x.score > y.score
				}
				if x.depth != y.depth {
					return x.depth < y.depth
				}
			default:
				if x.depth != y.depth {
					return x.depth < y.depth
				}
			}
			return x.seq < y.seq
		})
		// A shallower discovery supersedes an older queued path.
		live := front[:0]
		for _, it := range front {
			if seen[it.url] == it.depth {
				live = append(live, it)
			}
		}
		front = live
		if len(front) == 0 {
			break
		}
		n := min(len(front), j.opts.Workers, j.opts.MaxPages-attempted)
		if j.opts.Order == "dfs" {
			n = 1
		}
		if attempted == 0 {
			n = 1
			for i := range front {
				if front[i].depth == 0 {
					front[0], front[i] = front[i], front[0]
					break
				}
			}
		}
		budgetHit := false
		rootDenied := false
		batch := append([]item(nil), front[:n]...)
		front = front[n:]
		j.mu.Lock()
		j.result.Attempted += n
		j.result.InFlight = n
		j.result.Pending = len(front)
		j.mu.Unlock()
		results := make([]fetched, n)
		var wg sync.WaitGroup
		for i, it := range batch {
			wg.Add(1)
			go func() { defer wg.Done(); results[i] = j.fetch(it) }()
		}
		wg.Wait()
		for _, f := range results {
			if f.source != nil && (f.links.noindex || f.private) && j.invalidate != nil {
				if err := j.invalidate(j.ctx, f.source); err != nil {
					j.warning("restricted response could not invalidate older stored content")
				}
			}
			if f.err != nil {
				budgetHit = budgetHit || errors.Is(f.err, ErrBudget)
				rootDenied = rootDenied || (f.item.depth == 0 && (errors.Is(f.err, ErrRobots) || errors.Is(f.err, ErrRobotsUnavailable)))
				fail := failureFor(f.item, f.err)
				j.mu.Lock()
				if j.addOutput(fail) {
					j.result.Failures = append(j.result.Failures, fail)
				}
				j.mu.Unlock()
				continue
			}
			u := f.source.FinalURL
			if old, ok := processed[u]; ok {
				if old <= f.item.depth {
					continue
				}
				processed[u] = f.item.depth
				if pos, exists := indexPos[u]; exists {
					j.mu.Lock()
					j.result.Index[pos].Depth = f.item.depth
					j.mu.Unlock()
				}
				if f.links.truncated {
					frontierLimited = true
				}
				if f.item.depth < j.opts.MaxDepth {
					for _, link := range f.links.links {
						enqueue(link, f.item.depth+1, f.links.labels[link])
					}
				}
				continue
			}
			processed[u] = f.item.depth
			if d, ok := seen[u]; !ok || f.item.depth < d {
				seen[u] = f.item.depth
			}
			p := Page{URL: u, SourceURL: f.item.url, Depth: f.item.depth, Canonical: f.links.canonical, RetrievedAt: f.source.RetrievedAt, NoIndex: f.links.noindex}
			h := sha256.Sum256(f.source.Body)
			if f.links.noindex {
				p.StorageStatus = "noindex"
			} else if f.private {
				p.StorageStatus = "private"
			} else if previous, ok := hashes[h]; ok && previous != u {
				p.DuplicateOf = previous
				p.StorageStatus = "duplicate"
			} else {
				meta, e := j.process(j.ctx, f.source)
				if e != nil {
					p.StorageStatus = "extract_failed"
					fail := Failure{URL: f.item.url, Depth: f.item.depth, Code: "EXTRACT_FAILED"}
					j.mu.Lock()
					if j.addOutput(fail) {
						j.result.Failures = append(j.result.Failures, fail)
					}
					j.mu.Unlock()
				} else {
					hashes[h] = u
					title := []rune(meta.Title)
					p.Title = string(title[:min(512, len(title))])
					p.Chars = meta.Chars
					p.DocumentID = meta.DocumentID
					p.Revision = meta.Revision
					p.StorageStatus = meta.StorageStatus
				}
			}
			j.mu.Lock()
			if j.addOutput(p) {
				indexPos[u] = len(j.result.Index)
				j.result.Index = append(j.result.Index, p)
			}
			j.mu.Unlock()
			if f.links.truncated {
				frontierLimited = true
			}
			if f.item.depth < j.opts.MaxDepth {
				for _, link := range f.links.links {
					enqueue(link, f.item.depth+1, f.links.labels[link])
				}
			}
		}
		j.mu.Lock()
		j.result.InFlight = 0
		j.result.Pending = len(front)
		j.mu.Unlock()
		if rootDenied {
			j.finish("completed", "root_denied")
			return
		}
		if budgetHit || j.transport.limitHit() {
			j.finish("limited", "resource_limit")
			return
		}
		j.mu.Lock()
		truncated = j.result.OutputTruncated
		j.mu.Unlock()
		if truncated {
			j.finish("limited", "output_limit")
			return
		}
		if !mapsDone && j.ctx.Err() == nil {
			mapsDone = true
			if !j.opts.DisableSitemaps && j.opts.MaxDepth > 0 {
				for _, loc := range j.sitemaps(root) {
					enqueue(loc, 1, "")
				}
			}
		}
		if j.transport.limitHit() {
			j.finish("limited", "resource_limit")
			return
		}
		j.mu.Lock()
		j.result.Pending = len(front)
		j.mu.Unlock()
	}
	if err := j.ctx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			j.finish("limited", "duration_limit")
		} else {
			j.finish("canceled", "canceled")
		}
		return
	}
	if frontierLimited {
		j.finish("limited", "frontier_limit")
		return
	}
	j.finish("completed", "frontier_empty")
}
func (j *Job) sitemaps(root string) []string {
	host := origin(root)
	j.transport.mu.Lock()
	entry := j.transport.robots[host]
	j.transport.mu.Unlock()
	if entry == nil {
		return nil
	}
	queue := append([]string(nil), entry.rules.sitemaps...)
	if len(queue) == 0 && entry.err == nil && !entry.rules.denied {
		queue = append(queue, host+"/sitemap.xml")
	}
	seen := map[string]bool{}
	var out []string
	for i := 0; i < len(queue) && i < 64 && j.ctx.Err() == nil; i++ {
		if !j.gate() {
			break
		}
		n, e := Normalize(queue[i])
		if e != nil || seen[n] || !j.scope.allows(n) {
			continue
		}
		seen[n] = true
		_, r, e := j.transport.page(j.ctx, n, 512<<10)
		if e != nil {
			if !errors.Is(e, errNotFound) {
				j.warning("sitemap unavailable or denied")
			}
			continue
		}
		locs, index, e := parseSitemap(r.Body, min(j.opts.MaxPages*20, 20000))
		if e != nil {
			j.warning("invalid sitemap")
			continue
		}
		if index {
			for _, loc := range locs {
				if len(queue) >= 64 {
					break
				}
				queue = append(queue, loc)
			}
		} else {
			for _, loc := range locs {
				if len(out) >= min(j.opts.MaxPages*20, 20000) {
					break
				}
				out = append(out, loc)
			}
		}
	}
	return out
}
func (o Options) String() string { return fmt.Sprintf("%s (%s)", o.URL, o.Order) }
