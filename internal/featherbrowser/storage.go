package featherbrowser

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/featheragent/featheragent/internal/featherbrowser/extract"
	"github.com/featheragent/featheragent/internal/featherbrowser/network"
	"github.com/featheragent/featheragent/internal/featherbrowser/security"
	"github.com/featheragent/featheragent/internal/featherbrowser/storage"
)

type fetchState struct {
	private       bool
	authorization string
	fetched       *extract.Fetched
	indexable     bool
	generation    int64
}
type fetchStateKey struct{}
type storedHTTP struct {
	FinalURL    string `json:"url"`
	ContentType string `json:"content_type"`
	ETag        string `json:"etag,omitempty"`
	Modified    string `json:"modified,omitempty"`
	Body        []byte `json:"body"`
}
type cachedFetcher struct {
	network         *network.Client
	public, private *storage.Store
	ttl             time.Duration
	offline         bool
	maxBytes        int64
}

func (f *cachedFetcher) Fetch(ctx context.Context, rawURL string) (*extract.Fetched, error) {
	if _, err := security.ValidateURL(rawURL); err != nil {
		return nil, err
	}
	state, _ := ctx.Value(fetchStateKey{}).(*fetchState)
	if state == nil {
		state = &fetchState{}
	}
	store := f.public
	if state.private {
		store = f.private
	}
	keyBytes, _ := json.Marshal([]string{rawURL, state.authorization})
	sum := sha256.Sum256(keyBytes)
	key := hex.EncodeToString(sum[:])
	var cached storedHTTP
	var rec storage.Record
	var found bool
	if store != nil {
		var err error
		state.generation, err = store.Generation(ctx)
		if err != nil {
			return nil, err
		}
		rec, err = store.Get(ctx, "http", key, "", true)
		if err == nil && json.Unmarshal(rec.Data, &cached) == nil && cached.FinalURL != "" {
			if _, err := security.ValidateURL(cached.FinalURL); err == nil {
				if int64(len(cached.Body)) > f.maxBytes {
					if f.offline {
						return nil, network.ErrDecompressedTooLarge
					}
				} else {
					found = true
				}
			}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	result := func(h storedHTTP, at time.Time, status string, stale bool) *extract.Fetched {
		v := &extract.Fetched{URL: rawURL, FinalURL: h.FinalURL, ContentType: h.ContentType, Body: h.Body, StatusCode: 200, RetrievedAt: at, CacheStatus: status, Stale: stale}
		state.fetched = v
		return v
	}
	if f.offline {
		if !found {
			return nil, security.ErrOffline
		}
		return result(cached, rec.Updated, "offline", true), nil
	}
	headers := make(http.Header)
	if state.authorization != "" {
		headers.Set("Authorization", state.authorization)
	}
	if found {
		if cached.ETag != "" {
			headers.Set("If-None-Match", cached.ETag)
		}
		if cached.Modified != "" {
			headers.Set("If-Modified-Since", cached.Modified)
		}
		if cached.ETag == "" && cached.Modified == "" && time.Now().Before(rec.Expires) {
			state.indexable = !state.private
			return result(cached, rec.Updated, "hit", false), nil
		}
	}
	start := time.Now()
	response, err := f.network.Do(ctx, network.Request{Method: http.MethodGet, URL: rawURL, Headers: headers})
	if err != nil {
		return nil, err
	}
	if response.StatusCode == http.StatusNotModified && found && (headers.Get("If-None-Match") != "" || headers.Get("If-Modified-Since") != "") {
		if response.URL != cached.FinalURL {
			return nil, fmt.Errorf("%w: validation target changed", extract.ErrHTTPStatus)
		}
		if _, allowed := cacheLifetime(response.Headers, f.ttl, state.private); !allowed {
			if err := forgetResponse(ctx, store, key, state.private, cached.FinalURL); err != nil {
				return nil, err
			}
			return result(cached, rec.Updated, "validated", false), nil
		}
		if v := response.Headers.Get("ETag"); v != "" {
			cached.ETag = v
		}
		if v := response.Headers.Get("Last-Modified"); v != "" {
			cached.Modified = v
		}
		now := time.Now().UTC()
		data, _ := json.Marshal(cached)
		if store != nil {
			err = store.PutIfCurrent(ctx, storage.Record{Kind: "http", Key: key, Data: data, Updated: now, Expires: now.Add(f.ttl)}, state.generation)
			state.indexable = err == nil && !state.private
		}
		v := result(cached, now, "validated", false)
		v.Duration = time.Since(start)
		return v, nil
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		if _, allowed := cacheLifetime(response.Headers, f.ttl, state.private); !allowed && store != nil {
			urls := []string{response.URL}
			if found && cached.FinalURL != response.URL {
				urls = append(urls, cached.FinalURL)
			}
			if err := forgetResponse(ctx, store, key, state.private, urls...); err != nil {
				return nil, err
			}
		}
		return nil, &extract.HTTPStatusError{StatusCode: response.StatusCode, Retryable: response.StatusCode == 429 || response.StatusCode >= 500}
	}
	h := storedHTTP{FinalURL: response.URL, ContentType: response.Headers.Get("Content-Type"), ETag: response.Headers.Get("ETag"), Modified: response.Headers.Get("Last-Modified"), Body: response.Body}
	now := time.Now().UTC()
	ttl, allowed := cacheLifetime(response.Headers, f.ttl, state.private)
	if store != nil && !allowed {
		urls := []string{h.FinalURL}
		if found && cached.FinalURL != h.FinalURL {
			urls = append(urls, cached.FinalURL)
		}
		if err := forgetResponse(ctx, store, key, state.private, urls...); err != nil {
			return nil, err
		}
	}
	if store != nil && allowed && int64(len(h.Body)) <= f.maxBytes {
		data, err := json.Marshal(h)
		if err == nil {
			err = store.PutIfCurrent(ctx, storage.Record{Kind: "http", Key: key, Data: data, Updated: now, Expires: now.Add(ttl)}, state.generation)
			state.indexable = err == nil && !state.private
		}
	}
	status := "miss"
	if store == nil {
		status = "disabled"
	}
	v := result(h, now, status, false)
	v.Duration = time.Since(start)
	return v, nil
}

// Remove the HTTP entry and associated shared revisions together, even when
// the HTTP entry was already evicted or explicitly expired.
func forgetResponse(ctx context.Context, store *storage.Store, key string, private bool, urls ...string) error {
	if store == nil {
		return nil
	}
	var ids []string
	if !private {
		for _, u := range urls {
			ids = append(ids, extract.DocumentID(u))
		}
	}
	return store.ForgetHTTP(ctx, key, ids)
}

func cacheLifetime(h http.Header, ttl time.Duration, private bool) (time.Duration, bool) {
	for _, v := range strings.Split(strings.Join(h.Values("Vary"), ","), ",") {
		if v = strings.TrimSpace(v); v != "" && !strings.EqualFold(v, "Accept-Encoding") {
			return 0, false
		}
	}
	for _, part := range strings.Split(strings.Join(h.Values("Cache-Control"), ","), ",") {
		k, v, _ := strings.Cut(strings.TrimSpace(part), "=")
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "no-store":
			return 0, false
		case "private":
			if !private {
				return 0, false
			}
		case "no-cache":
			ttl = 0
		case "max-age":
			n, err := strconv.ParseInt(strings.Trim(v, "\""), 10, 64)
			if err == nil && n >= 0 && n <= int64(ttl/time.Second) {
				ttl = time.Duration(n) * time.Second
			}
		}
	}
	if age, err := strconv.ParseInt(h.Get("Age"), 10, 64); err == nil && age > 0 {
		if age >= int64(ttl/time.Second) {
			ttl = 0
		} else {
			ttl -= time.Duration(age) * time.Second
		}
	}
	return ttl, true
}

func openStores(cfg Config) (*storage.Store, *storage.Store, error) {
	if !cfg.Cache.Enabled || cfg.Cache.Mode == "stateless" {
		return nil, nil, nil
	}
	opts := storage.Options{Dir: cfg.Cache.Dir, MaxBytes: cfg.Cache.MaxBytes, MaxEntries: cfg.Cache.MaxEntries, Revisions: cfg.Cache.Revisions}
	if opts.MaxBytes == 0 {
		opts.MaxBytes = 256 << 20
	}
	if opts.MaxEntries == 0 {
		opts.MaxEntries = 4096
	}
	if opts.Revisions == 0 {
		opts.Revisions = 5
	}
	if cfg.Cache.Mode == "private" {
		opts.Dir = ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pub, err := storage.Open(ctx, opts)
	if err != nil {
		return nil, nil, err
	}
	opts.Dir = ""
	priv, err := storage.Open(ctx, opts)
	if err != nil {
		pub.Close()
		return nil, nil, err
	}
	return pub, priv, nil
}

// StoredDocument contains the full locally indexed plain text and its provenance.
type StoredDocument struct {
	DocumentID  string    `json:"document_id"`
	Revision    string    `json:"revision"`
	URL         string    `json:"url"`
	Title       string    `json:"title"`
	Text        string    `json:"text"`
	RetrievedAt time.Time `json:"retrieved_at"`
}

func (c *Client) indexDocument(ctx context.Context, state *fetchState) string {
	if state.private {
		return "private"
	}
	if c.store == nil {
		return "disabled"
	}
	if !state.indexable || state.fetched == nil {
		return "not_cacheable"
	}
	if ctx.Err() != nil {
		return "canceled"
	}
	// Avoid parsing a revision already indexed.
	id := extract.DocumentID(state.fetched.FinalURL)
	sum := sha256.Sum256(state.fetched.Body)
	revision := "rev_" + hex.EncodeToString(sum[:8])
	if _, err := c.store.Get(ctx, "document", id, revision, true); err == nil {
		if state.fetched.CacheStatus != "offline" {
			if err = c.store.MarkCurrent(ctx, id, revision, state.fetched.RetrievedAt, state.generation); err != nil {
				return "not_indexed"
			}
		}
		return "indexed"
	}
	// Use the same extraction pipeline without an output query or page filter.
	p := extract.NewPipeline(fixedFetcher{state.fetched}, extract.FormatPlain, 1<<20)
	r, err := p.Extract(ctx, extract.Request{URL: state.fetched.URL, Mode: extract.ModeFull, Format: extract.FormatPlain, MaxChars: 1 << 20})
	if err != nil || r.Omitted {
		return "not_indexed"
	}
	d := StoredDocument{DocumentID: r.DocumentID, Revision: r.Revision, URL: r.FinalURL, Title: r.Title, Text: r.Content, RetrievedAt: r.RetrievedAt}
	data, err := json.Marshal(d)
	if err != nil {
		return "not_indexed"
	}
	if err = c.store.PutIfCurrent(ctx, storage.Record{Kind: "document", Key: d.DocumentID, Revision: d.Revision, Data: data, Text: d.Text, Updated: d.RetrievedAt}, state.generation); err != nil {
		return "not_indexed"
	}
	return "indexed"
}

type fixedFetcher struct{ f *extract.Fetched }

func (f fixedFetcher) Fetch(ctx context.Context, _ string) (*extract.Fetched, error) {
	return f.f, ctx.Err()
}

func storageError(err error) *Error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return wrapExtractError(err)
	}
	if errors.Is(err, storage.ErrNotFound) {
		return NewError("STORAGE_NOT_FOUND", err.Error(), false, err)
	}
	if errors.Is(err, storage.ErrLimit) {
		return NewError("STORAGE_LIMIT", err.Error(), false, err)
	}
	return NewError("STORAGE_ERROR", err.Error(), false, err)
}

// CacheStats reports logical stored bytes and entry count.
type CacheStats = storage.Stats

func (c *Client) CacheStats(ctx context.Context) (CacheStats, error) {
	if err := validateContext(ctx); err != nil {
		return storage.Stats{}, err
	}
	if c == nil || c.store == nil {
		return storage.Stats{}, storageError(storage.ErrNotFound)
	}
	v, err := c.store.Stats(ctx)
	if err != nil {
		return v, storageError(err)
	}
	return v, nil
}

// ClearCache removes all shared records, or just expired records.
func (c *Client) ClearCache(ctx context.Context, expiredOnly bool) error {
	if err := validateContext(ctx); err != nil {
		return err
	}
	if c == nil || c.store == nil {
		return storageError(storage.ErrNotFound)
	}
	if c.privateStore != nil {
		if err := c.privateStore.Clear(ctx, expiredOnly); err != nil {
			return storageError(err)
		}
	}
	if err := c.store.Clear(ctx, expiredOnly); err != nil {
		return storageError(err)
	}
	return nil
}

// Recall retrieves a stored document by ID and optional exact revision.
func (c *Client) Recall(ctx context.Context, id, revision string) (StoredDocument, error) {
	if err := validateContext(ctx); err != nil {
		return StoredDocument{}, err
	}
	if c == nil || c.store == nil {
		return StoredDocument{}, storageError(storage.ErrNotFound)
	}
	r, err := c.store.Get(ctx, "document", id, revision, true)
	if err != nil {
		return StoredDocument{}, storageError(err)
	}
	var d StoredDocument
	if err = json.Unmarshal(r.Data, &d); err != nil || d.DocumentID != id || d.Revision != r.Revision || d.Text != r.Text {
		return StoredDocument{}, storageError(storage.ErrCorrupt)
	}
	return d, nil
}
func (c *Client) Revisions(ctx context.Context, id string) ([]string, error) {
	if err := validateContext(ctx); err != nil {
		return nil, err
	}
	if c == nil || c.store == nil {
		return nil, storageError(storage.ErrNotFound)
	}
	v, err := c.store.Revisions(ctx, id)
	if err != nil {
		return nil, storageError(err)
	}
	return v, nil
}

// LocalMatch identifies a locally indexed revision and an excerpt.
type LocalMatch struct {
	DocumentID string `json:"document_id"`
	Revision   string `json:"revision"`
	URL        string `json:"url"`
	Title      string `json:"title"`
	Excerpt    string `json:"excerpt"`
}

// LocalSearch searches indexed document revisions without network access.
func (c *Client) LocalSearch(ctx context.Context, query string, limit int) ([]LocalMatch, error) {
	if err := validateContext(ctx); err != nil {
		return nil, err
	}
	if c == nil || c.store == nil {
		return nil, storageError(storage.ErrNotFound)
	}
	if len(query) > 4096 || !utf8.ValidString(query) || strings.ContainsRune(query, 0) || len(strings.Fields(query)) == 0 || len(strings.Fields(query)) > 64 || limit < 1 || limit > 100 {
		return nil, NewError("INVALID_ARGUMENT", "invalid local search query or limit", false, nil)
	}
	matches, err := c.store.Search(ctx, query, limit)
	if err != nil {
		return nil, storageError(err)
	}
	out := make([]LocalMatch, 0, len(matches))
	for _, m := range matches {
		d, err := c.Recall(ctx, m.Key, m.Revision)
		if err != nil {
			return out, err
		}
		excerpt := []rune(m.Text)
		if len(excerpt) > 1000 {
			excerpt = excerpt[:1000]
		}
		out = append(out, LocalMatch{DocumentID: d.DocumentID, Revision: d.Revision, URL: d.URL, Title: d.Title, Excerpt: string(excerpt)})
	}
	return out, nil
}

// DocumentDiff contains the changed line ranges between two known revisions.
type DocumentDiff struct {
	DocumentID string   `json:"document_id"`
	From       string   `json:"from"`
	To         string   `json:"to"`
	StartLine  int      `json:"start_line"`
	Removed    []string `json:"removed"`
	Added      []string `json:"added"`
}

// DiffDocuments compares exact stored revisions, preserving original lines.
func (c *Client) DiffDocuments(ctx context.Context, id, from, to string) (DocumentDiff, error) {
	if err := validateContext(ctx); err != nil {
		return DocumentDiff{}, err
	}
	if from == "" || to == "" {
		return DocumentDiff{}, NewError("INVALID_ARGUMENT", "both revisions are required", false, nil)
	}
	a, err := c.Recall(ctx, id, from)
	if err != nil {
		return DocumentDiff{}, err
	}
	b, err := c.Recall(ctx, id, to)
	if err != nil {
		return DocumentDiff{}, err
	}
	x, y := strings.Split(a.Text, "\n"), strings.Split(b.Text, "\n")
	start := 0
	for start < len(x) && start < len(y) && x[start] == y[start] {
		start++
	}
	end := 0
	for end < len(x)-start && end < len(y)-start && x[len(x)-1-end] == y[len(y)-1-end] {
		end++
	}
	return DocumentDiff{DocumentID: id, From: from, To: to, StartLine: start + 1, Removed: x[start : len(x)-end], Added: y[start : len(y)-end]}, nil
}
