package search

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/featheragent/featheragent/internal/featherbrowser/config"
)

const (
	maxDiskCacheEntries    = 1024
	maxDiskCacheBytes      = 16 << 20 // 16 MiB
	maxDiskCacheRecordSize = 1 << 20  // 1 MiB
	maxDiskCacheFileAge    = 24 * time.Hour
)

type diskCacheRecord struct {
	Key       string    `json:"key"`
	ExpiresAt time.Time `json:"expires_at"`
	Response  Response  `json:"response"`
}

type diskCache struct {
	dir string
	mu  sync.Mutex
}

func newDiskCache(dir string) *diskCache {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	return &diskCache{dir: dir}
}

func (c *diskCache) path(key string) string {
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(c.dir, hex.EncodeToString(sum[:])+".json")
}

func (c *diskCache) get(key string, now time.Time) (Response, time.Time, bool) {
	if c == nil {
		return Response{}, time.Time{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	path := c.path(key)
	file, err := os.Open(path)
	if err != nil {
		return Response{}, time.Time{}, false
	}
	data, readErr := io.ReadAll(io.LimitReader(file, maxDiskCacheRecordSize+1))
	closeErr := file.Close()
	if readErr != nil || closeErr != nil || len(data) > maxDiskCacheRecordSize {
		_ = os.Remove(path)
		return Response{}, time.Time{}, false
	}
	record, ok := decodeDiskCacheRecord(data, key)
	if !ok || !now.Before(record.ExpiresAt) {
		_ = os.Remove(path)
		return Response{}, time.Time{}, false
	}
	return sanitizeCachedResponse(record.Response), record.ExpiresAt, true
}

func decodeDiskCacheRecord(data []byte, key string) (diskCacheRecord, bool) {
	var record diskCacheRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return diskCacheRecord{}, false
	}
	if record.Key != key || record.ExpiresAt.IsZero() || !validCachedResponse(record.Response) {
		return diskCacheRecord{}, false
	}
	return record, true
}

func (c *diskCache) put(key string, response Response, now time.Time, ttl time.Duration) {
	if c == nil || ttl <= 0 || response.Partial {
		return
	}
	record := diskCacheRecord{
		Key:       key,
		ExpiresAt: now.Add(ttl).UTC(),
		Response:  cloneResponse(response),
	}
	if !validCachedResponse(record.Response) {
		return
	}
	data, err := json.Marshal(record)
	if err != nil || len(data) > maxDiskCacheRecordSize {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(c.dir, ".tmp-*")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return
	}
	if err := tmp.Close(); err != nil {
		return
	}
	if err := os.Rename(tmpName, c.path(key)); err != nil {
		return
	}
	cleanup = false
	c.pruneLocked(now)
}

func (c *diskCache) pruneLocked(now time.Time) {
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return
	}
	type cachedFile struct {
		path string
		size int64
		mod  time.Time
	}
	files := make([]cachedFile, 0, len(entries))
	var totalBytes int64
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if strings.HasPrefix(name, ".tmp-") {
			if now.Sub(info.ModTime()) > maxDiskCacheFileAge {
				_ = os.Remove(filepath.Join(c.dir, name))
			}
			continue
		}
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		size := info.Size()
		totalBytes += size
		files = append(files, cachedFile{
			path: filepath.Join(c.dir, name),
			size: size,
			mod:  info.ModTime(),
		})
	}
	if len(files) <= maxDiskCacheEntries && totalBytes <= maxDiskCacheBytes {
		return
	}
	sort.Slice(files, func(i, j int) bool {
		if !files[i].mod.Equal(files[j].mod) {
			return files[i].mod.Before(files[j].mod)
		}
		return files[i].path < files[j].path
	})
	remaining := len(files)
	for _, file := range files {
		if remaining <= maxDiskCacheEntries && totalBytes <= maxDiskCacheBytes {
			break
		}
		if err := os.Remove(file.path); err == nil {
			totalBytes -= file.size
			remaining--
		}
	}
}

func validCachedResponse(response Response) bool {
	if response.Partial || response.Query == "" || !utf8.ValidString(response.Query) ||
		utf8.RuneCountInString(response.Query) > MaxQueryRunes ||
		response.RetrievedAt.IsZero() ||
		response.MaxResults < 1 || response.MaxResults > config.MaxSearchResults {
		return false
	}
	switch response.Mode {
	case ModeAuto, ModeSelected, ModeAll:
	default:
		return false
	}
	if !config.IsValidSearchCategory(response.Category) {
		return false
	}
	switch response.Depth {
	case config.DepthQuick, config.DepthStandard, config.DepthDeep:
	default:
		return false
	}
	if len(response.Results) > response.MaxResults || len(response.Providers) > 100 {
		return false
	}
	for index, result := range response.Results {
		if result.Rank != index+1 || len(result.Providers) > 100 {
			return false
		}
		if _, _, ok := CanonicalizeURL(result.URL); !ok {
			return false
		}
	}
	return true
}

func sanitizeCachedResponse(response Response) Response {
	cloned := cloneResponse(response)
	for index := range cloned.Results {
		result := &cloned.Results[index]
		normalized, _, ok := CanonicalizeURL(result.URL)
		if ok {
			result.URL = normalized
		}
		result.Title = sanitizeText(result.Title, maxProviderTitleRunes)
		result.Description = sanitizeText(result.Description, maxProviderDescription)
		result.Provider = sanitizeText(result.Provider, 100)
		for providerIndex, provider := range result.Providers {
			result.Providers[providerIndex] = sanitizeText(provider, 100)
		}
	}
	for index := range cloned.Providers {
		status := &cloned.Providers[index]
		status.Provider = sanitizeText(status.Provider, 100)
		status.Code = sanitizeText(status.Code, 100)
		status.Error = sanitizeText(status.Error, maxProviderDescription)
	}
	return cloned
}

// searchCache combines the bounded in-memory cache with an optional bounded
// search-only disk cache. Disk failures are best-effort and never turn a
// successful provider search into a failure.
type searchCache struct {
	memory *responseCache
	disk   *diskCache
}

func newSearchCache(dir string) *searchCache {
	return &searchCache{
		memory: newResponseCache(),
		disk:   newDiskCache(dir),
	}
}

func (c *searchCache) get(key string, now time.Time) (Response, bool) {
	if response, ok := c.memory.get(key, now); ok {
		return response, true
	}
	if c.disk == nil {
		return Response{}, false
	}
	response, expiresAt, ok := c.disk.get(key, now)
	if !ok {
		return Response{}, false
	}
	if remaining := expiresAt.Sub(now); remaining > 0 {
		c.memory.put(key, response, now, remaining)
	}
	return response, true
}

func (c *searchCache) put(key string, response Response, now time.Time, ttl time.Duration) {
	if ttl <= 0 || response.Partial {
		return
	}
	c.memory.put(key, response, now, ttl)
	if c.disk != nil {
		c.disk.put(key, response, now, ttl)
	}
}
