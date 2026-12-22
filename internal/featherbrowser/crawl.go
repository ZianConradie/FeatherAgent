package featherbrowser

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"github.com/featheragent/featheragent/internal/featherbrowser/crawl"
	"github.com/featheragent/featheragent/internal/featherbrowser/extract"
	"github.com/featheragent/featheragent/internal/featherbrowser/security"
)

// CrawlRequest controls a bounded crawl. A nil MaxDepth uses the default of
// two; a pointer to zero visits only the root. Duration values use Go's
// human-readable Duration representation in JSON.
type CrawlRequest struct {
	URL               string    `json:"url"`
	Scope             string    `json:"scope,omitempty"`
	Query             string    `json:"query,omitempty"`
	Order             string    `json:"order,omitempty"`
	Engine            string    `json:"engine,omitempty"`
	BrowserExecutable string    `json:"browser_executable,omitempty"`
	MaxPages          int       `json:"max_pages,omitempty"`
	MaxDepth          *int      `json:"max_depth,omitempty"`
	Workers           int       `json:"workers,omitempty"`
	MaxRequests       int       `json:"max_requests,omitempty"`
	MaxBytes          int64     `json:"max_bytes,omitempty"`
	MaxOutputChars    int       `json:"max_output_chars,omitempty"`
	MaxDuration       Duration  `json:"max_duration,omitempty"`
	RequestTimeout    Duration  `json:"request_timeout,omitempty"`
	Delay             *Duration `json:"delay,omitempty"`
	Retries           int       `json:"retries,omitempty"`
	DisableSitemaps   bool      `json:"disable_sitemaps,omitempty"`
	Private           bool      `json:"private,omitempty"`
	// Search explicitly requests provider results as additional in-scope seeds.
	// The search query is sent unchanged.
	Search *SearchRequest `json:"search,omitempty"`
}

type CrawlPage = crawl.Page
type CrawlFailure = crawl.Failure
type CrawlResponse = crawl.Result

// CrawlJob controls a background crawl. Its lifetime is bound to the context
// passed to StartCrawl. Pause drains already dispatched work.
type CrawlJob struct{ job *crawl.Job }

func (j *CrawlJob) Pause() bool             { return j.job.Pause() }
func (j *CrawlJob) Resume() bool            { return j.job.Resume() }
func (j *CrawlJob) Cancel()                 { j.job.Cancel() }
func (j *CrawlJob) Done() <-chan struct{}   { return j.job.Done() }
func (j *CrawlJob) Snapshot() CrawlResponse { return j.job.Snapshot() }
func (j *CrawlJob) Wait(ctx context.Context) (CrawlResponse, error) {
	if err := validateContext(ctx); err != nil {
		return j.Snapshot(), err
	}
	r, e := j.job.Wait(ctx)
	if e != nil {
		return r, wrapExtractError(e)
	}
	return r, nil
}

func (c *Client) crawlOptions(r CrawlRequest) crawl.Options {
	o := crawl.Options{URL: r.URL, Scope: r.Scope, Query: r.Query, Order: r.Order, Engine: r.Engine, BrowserExecutable: r.BrowserExecutable,
		MaxPages: r.MaxPages, MaxDepth: 2, Workers: r.Workers, MaxRequests: r.MaxRequests, MaxBytes: r.MaxBytes, MaxOutputChars: r.MaxOutputChars,
		MaxDuration: r.MaxDuration.Duration(), RequestTimeout: r.RequestTimeout.Duration(), Delay: 250 * time.Millisecond, Retries: r.Retries,
		MaxRedirects: c.cfg.Network.MaxRedirects, DisableSitemaps: r.DisableSitemaps}
	if r.MaxDepth != nil {
		o.MaxDepth = *r.MaxDepth
	}
	if r.Delay != nil {
		o.Delay = r.Delay.Duration()
	}
	if o.Order == "" {
		o.Order = "bfs"
	}
	if o.Engine == "" || o.Engine == "auto" {
		o.Engine = "http"
	}
	if o.MaxPages == 0 {
		o.MaxPages = 50
	}
	if o.Workers == 0 {
		o.Workers = 4
	}
	if o.MaxRequests == 0 && o.MaxPages > 0 && o.MaxPages <= 10000 {
		o.MaxRequests = min(100000, o.MaxPages*40+100)
	}
	if o.MaxBytes == 0 {
		o.MaxBytes = 64 << 20
	}
	if o.MaxOutputChars == 0 {
		o.MaxOutputChars = 65536
	}
	if o.MaxDuration == 0 {
		o.MaxDuration = 5 * time.Minute
	}
	if o.RequestTimeout == 0 {
		o.RequestTimeout = c.cfg.Network.Timeout.Duration()
	}
	return o
}

// StartCrawl starts a bounded background job. Search is opt-in and never
// rewrites its query. Crawls fail closed offline because robots policy cannot
// be freshly verified.
func (c *Client) StartCrawl(ctx context.Context, r CrawlRequest) (*CrawlJob, error) {
	if err := validateContext(ctx); err != nil {
		return nil, err
	}
	if c == nil || c.network == nil {
		return nil, NewError("INVALID_ARGUMENT", "client is unavailable", false, nil)
	}
	if c.cfg.Security.Offline {
		return nil, wrapExtractError(security.ErrOffline)
	}
	if r.Private && r.Search != nil {
		return nil, NewError("INVALID_ARGUMENT", "private crawls cannot use persistent search", false, nil)
	}
	o := c.crawlOptions(r)
	if o.MaxBytes > 1<<30 || crawl.Validate(o) != nil {
		return nil, NewError("INVALID_ARGUMENT", "invalid crawl options", false, crawl.ErrOptions)
	}
	c.browserMu.Lock()
	closed := c.closed
	full := len(c.crawls) >= 4
	c.browserMu.Unlock()
	if closed || full {
		return nil, NewError("CRAWL_LIMIT", "client closed or crawl job limit reached", false, nil)
	}
	if r.Search != nil {
		response, err := c.Search(ctx, *r.Search)
		if err != nil {
			return nil, err
		}
		for _, result := range response.Results {
			if len(o.Seeds) >= 500 {
				break
			}
			o.Seeds = append(o.Seeds, result.URL)
		}
	}
	var generation int64
	if c.store != nil {
		var err error
		generation, err = c.store.Generation(ctx)
		if err != nil {
			return nil, storageError(err)
		}
	}
	process := func(ctx context.Context, f *extract.Fetched) (crawl.Page, error) {
		p := extract.NewPipeline(fixedFetcher{f}, extract.FormatPlain, 1<<20)
		meta, err := p.Extract(ctx, extract.Request{URL: f.URL, Mode: extract.ModeFull, Format: extract.FormatPlain, MaxChars: 1 << 20})
		if err != nil {
			return crawl.Page{}, err
		}
		status := "private"
		if !r.Private {
			status = c.indexDocument(ctx, &fetchState{fetched: f, indexable: true, generation: generation})
		}
		if err := ctx.Err(); err != nil {
			return crawl.Page{}, err
		}
		page := crawl.Page{Title: strings.TrimSpace(meta.Title), Chars: meta.CharacterSize, StorageStatus: status}
		if status == "indexed" {
			page.DocumentID = meta.DocumentID
			page.Revision = meta.Revision
		}
		return page, nil
	}
	c.browserMu.Lock()
	defer c.browserMu.Unlock()
	if c.closed || len(c.crawls) >= 4 {
		return nil, NewError("CRAWL_LIMIT", "client closed or crawl job limit reached", false, nil)
	}
	var invalidate func(context.Context, *extract.Fetched) error
	if !r.Private && c.store != nil {
		invalidate = func(ctx context.Context, f *extract.Fetched) error {
			var keys, ids []string
			for _, u := range []string{f.URL, f.FinalURL} {
				ids = append(ids, extract.DocumentID(u))
				encoded, _ := json.Marshal([]string{u, ""})
				sum := sha256.Sum256(encoded)
				keys = append(keys, hex.EncodeToString(sum[:]))
			}
			current, err := c.store.ForgetRestricted(ctx, keys, ids, generation)
			if err != nil {
				return err
			}
			if current {
				generation++
			}
			return nil
		}
	}
	inner, err := crawl.Start(ctx, c.network, o, process, invalidate)
	if err != nil {
		return nil, NewError("INVALID_ARGUMENT", "invalid crawl options", false, err)
	}
	j := &CrawlJob{inner}
	if c.crawls == nil {
		c.crawls = map[*CrawlJob]struct{}{}
	}
	c.crawls[j] = struct{}{}
	go func() { <-j.Done(); c.browserMu.Lock(); delete(c.crawls, j); c.browserMu.Unlock() }()
	return j, nil
}

// Crawl runs a job to completion and returns partial results on cancellation.
func (c *Client) Crawl(ctx context.Context, r CrawlRequest) (CrawlResponse, error) {
	j, err := c.StartCrawl(ctx, r)
	if err != nil {
		return CrawlResponse{}, err
	}
	result, err := j.Wait(ctx)
	if err != nil {
		j.Cancel()
		return result, err
	}
	if result.State == "canceled" {
		return result, wrapExtractError(context.Canceled)
	}
	if result.State == "limited" && result.Reason == "duration_limit" {
		return result, wrapExtractError(context.DeadlineExceeded)
	}
	return result, nil
}
