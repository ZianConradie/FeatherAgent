package search

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/featheragent/featheragent/internal/featherbrowser/config"
	"github.com/featheragent/featheragent/internal/featherbrowser/security"
	"github.com/featheragent/featheragent/internal/featherbrowser/storage"
)

// AllProvidersError reports that every attempted provider failed.
type AllProvidersError struct {
	Statuses  []ProviderStatus
	Retryable bool
}

// Error implements the error interface.
func (e *AllProvidersError) Error() string {
	if e == nil {
		return ""
	}
	parts := make([]string, 0, len(e.Statuses))
	for _, status := range e.Statuses {
		if status.Code == "" {
			parts = append(parts, status.Provider+": failed")
			continue
		}
		parts = append(parts, status.Provider+": "+status.Code)
	}
	return fmt.Sprintf("%v: %s", ErrAllProvidersFailed, strings.Join(parts, "; "))
}

// Unwrap exposes the sentinel for errors.Is.
func (e *AllProvidersError) Unwrap() error { return ErrAllProvidersFailed }

// EngineOptions configures a search Engine.
type EngineOptions struct {
	Config    config.Config
	Providers []Provider
	Store     *storage.Store
	// Now overrides the clock for deterministic tests. The default is time.Now.
	Now func() time.Time
}

// Engine coordinates provider selection, concurrent execution, aggregation,
// caching and statistics for search requests.
type Engine struct {
	cfg           config.Config
	providers     []Provider
	byName        map[string]Provider
	providerOrder []string
	cache         *searchCache
	store         *storage.Store
	stats         *statsTracker
	now           func() time.Time
	clockMu       sync.Mutex
	sem           chan struct{}
}

// NewEngine validates options and constructs a search engine.
func NewEngine(opts EngineOptions) (*Engine, error) {
	cfg := opts.Config
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	byName := make(map[string]Provider, len(opts.Providers))
	for _, provider := range opts.Providers {
		if provider == nil {
			return nil, fmt.Errorf("%w: nil provider", ErrInvalidSearch)
		}
		name := provider.Name()
		if strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("%w: provider name must not be empty", ErrInvalidSearch)
		}
		if _, exists := byName[name]; exists {
			return nil, fmt.Errorf("%w: duplicate provider name %q", ErrInvalidSearch, name)
		}
		byName[name] = provider
	}
	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	sort.Strings(names)
	providers := make([]Provider, 0, len(names))
	for _, name := range names {
		providers = append(providers, byName[name])
	}
	concurrency := cfg.Network.MaxConcurrent
	if concurrency < 1 {
		concurrency = 1
	}
	return &Engine{
		cfg:           cfg,
		providers:     providers,
		byName:        byName,
		providerOrder: names,
		cache:         newSearchCache(cfg.Cache.Dir),
		store:         opts.Store,
		stats:         newStatsTracker(names),
		now:           now,
		sem:           make(chan struct{}, concurrency),
	}, nil
}

// ProviderNames returns the sorted names of configured providers.
func (e *Engine) ProviderNames() []string {
	return append([]string(nil), e.providerOrder...)
}

// ProviderStats returns a deterministic snapshot of local provider statistics.
func (e *Engine) ProviderStats() []ProviderStats {
	return e.stats.all(e.providerOrder)
}

func (e *Engine) currentTime() time.Time {
	e.clockMu.Lock()
	defer e.clockMu.Unlock()
	return e.now()
}

type effectiveRequest struct {
	Query        string
	Mode         string
	Providers    []string
	Category     string
	Depth        string
	MaxResults   int
	ForceRefresh bool
}

func (e *Engine) resolveRequest(request Request) (effectiveRequest, error) {
	if strings.TrimSpace(request.Query) == "" {
		return effectiveRequest{}, fmt.Errorf("%w: query must not be empty", ErrInvalidSearch)
	}
	if !utf8.ValidString(request.Query) {
		return effectiveRequest{}, fmt.Errorf("%w: query must be valid UTF-8", ErrInvalidSearch)
	}
	if utf8.RuneCountInString(request.Query) > MaxQueryRunes {
		return effectiveRequest{}, fmt.Errorf("%w: query exceeds maximum length of %d characters", ErrInvalidSearch, MaxQueryRunes)
	}
	mode := request.Mode
	if mode == "" {
		mode = e.cfg.Search.Mode
	}
	if mode == "" {
		mode = ModeAuto
	}
	if !config.IsValidSearchMode(mode) {
		return effectiveRequest{}, fmt.Errorf("%w: unsupported mode %q", ErrInvalidSearch, mode)
	}
	category := request.Category
	if category == "" {
		category = e.cfg.Search.Category
	}
	if category == "" {
		category = CategoryGeneral
	}
	if !config.IsValidSearchCategory(category) {
		return effectiveRequest{}, fmt.Errorf("%w: unsupported category %q", ErrInvalidSearch, category)
	}
	depth := request.Depth
	if depth == "" {
		depth = e.cfg.Search.Depth
	}
	switch depth {
	case config.DepthQuick, config.DepthStandard, config.DepthDeep:
	default:
		return effectiveRequest{}, fmt.Errorf("%w: unsupported depth %q", ErrInvalidSearch, depth)
	}
	maxResults := request.MaxResults
	if maxResults == 0 {
		maxResults = e.cfg.Search.MaxResults
	}
	if maxResults < 1 || maxResults > config.MaxSearchResults {
		return effectiveRequest{}, fmt.Errorf("%w: max_results must be between 1 and %d", ErrInvalidSearch, config.MaxSearchResults)
	}
	providers := normalizeProviderList(request.Providers)
	if mode == ModeSelected {
		if len(providers) == 0 {
			return effectiveRequest{}, fmt.Errorf("%w: selected mode requires at least one provider", ErrInvalidSearch)
		}
		for _, name := range providers {
			if _, ok := e.byName[name]; !ok {
				return effectiveRequest{}, fmt.Errorf("%w: unknown provider %q", ErrInvalidSearch, name)
			}
		}
	} else if len(providers) > 0 {
		return effectiveRequest{}, fmt.Errorf("%w: providers may only be specified in selected mode", ErrInvalidSearch)
	}
	return effectiveRequest{
		Query:        request.Query,
		Mode:         mode,
		Providers:    providers,
		Category:     category,
		Depth:        depth,
		MaxResults:   maxResults,
		ForceRefresh: request.ForceRefresh,
	}, nil
}

func normalizeProviderList(input []string) []string {
	if len(input) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(input))
	result := make([]string, 0, len(input))
	for _, name := range input {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		result = append(result, name)
	}
	return result
}

func cacheKey(request effectiveRequest) string {
	var builder strings.Builder
	builder.WriteString("v1|")
	writeKeyField(&builder, request.Query)
	writeKeyField(&builder, request.Mode)
	writeKeyField(&builder, request.Category)
	writeKeyField(&builder, request.Depth)
	writeKeyField(&builder, strconv.Itoa(request.MaxResults))
	writeKeyField(&builder, strconv.Itoa(len(request.Providers)))
	for _, provider := range request.Providers {
		writeKeyField(&builder, provider)
	}
	return builder.String()
}

func writeKeyField(builder *strings.Builder, value string) {
	builder.WriteString(strconv.Itoa(len(value)))
	builder.WriteByte(':')
	builder.WriteString(value)
	builder.WriteByte('|')
}

// Search executes one bounded metasearch request. The supplied query is passed
// verbatim to providers and is never rewritten or expanded.
func (e *Engine) Search(ctx context.Context, request Request) (Response, error) {
	if ctx == nil {
		return Response{}, fmt.Errorf("%w: nil context", ErrInvalidSearch)
	}
	if err := ctx.Err(); err != nil {
		return Response{}, err
	}
	eff, err := e.resolveRequest(request)
	if err != nil {
		return Response{}, err
	}
	key := cacheKey(eff)
	startTime := e.currentTime()
	cacheStatus := CacheStatusMiss
	if !e.cfg.Cache.Enabled {
		cacheStatus = CacheStatusDisabled
	} else if eff.ForceRefresh {
		cacheStatus = CacheStatusBypass
	} else if cached, stale, ok := e.cached(ctx, key, startTime); ok {
		cached.CacheStatus = CacheStatusHit
		cached.Stale = stale
		return cached, nil
	}
	if e.cfg.Security.Offline {
		return Response{}, security.ErrOffline
	}

	var generation int64
	var canStore bool
	if e.store != nil && e.cfg.Cache.Enabled {
		var genErr error
		generation, genErr = e.store.Generation(ctx)
		canStore = genErr == nil
	}
	results, statuses, partial, err := e.runProviders(ctx, eff)
	if err != nil {
		return Response{}, err
	}
	if err := ctx.Err(); err != nil {
		return Response{}, err
	}
	retrievedAt := e.currentTime().UTC()
	response := Response{
		Query:       eff.Query,
		Mode:        eff.Mode,
		Category:    eff.Category,
		Depth:       eff.Depth,
		MaxResults:  eff.MaxResults,
		Results:     results,
		Partial:     partial,
		RetrievedAt: retrievedAt,
		CacheStatus: cacheStatus,
		Providers:   statuses,
	}
	if e.cfg.Cache.Enabled && !partial {
		if e.store != nil {
			data, err := json.Marshal(response)
			if err == nil && canStore {
				_ = e.store.PutIfCurrent(ctx, storage.Record{Kind: "search", Key: sharedKey(key), Data: data, Updated: retrievedAt, Expires: retrievedAt.Add(e.cfg.Cache.TTL.Duration())}, generation)
			}
		} else {
			e.cache.put(key, response, retrievedAt, e.cfg.Cache.TTL.Duration())
		}
	}
	if err := ctx.Err(); err != nil {
		return Response{}, err
	}
	return response, nil
}

type providerOutcome struct {
	index    int
	response ProviderResponse
	err      error
	latency  time.Duration
}

func (e *Engine) runProviders(ctx context.Context, eff effectiveRequest) ([]Result, []ProviderStatus, bool, error) {
	var candidates []Provider
	var skippedStatuses []ProviderStatus
	switch eff.Mode {
	case ModeSelected:
		for _, name := range eff.Providers {
			provider := e.byName[name]
			if !providerSupports(provider, eff.Category) {
				skippedStatuses = append(skippedStatuses, ProviderStatus{
					Provider: name,
					Status:   ProviderStatusError,
					Code:     "UNSUPPORTED_CATEGORY",
					Error:    fmt.Sprintf("provider does not support category %q", eff.Category),
				})
				continue
			}
			candidates = append(candidates, provider)
		}
	case ModeAll:
		for _, provider := range e.providers {
			if providerSupports(provider, eff.Category) {
				candidates = append(candidates, provider)
			}
		}
		sortProvidersByName(candidates)
	case ModeAuto:
		for _, provider := range e.providers {
			if providerSupports(provider, eff.Category) {
				candidates = append(candidates, provider)
			}
		}
		e.sortAdaptive(candidates)
	default:
		return nil, nil, false, fmt.Errorf("%w: unsupported mode %q", ErrInvalidSearch, eff.Mode)
	}
	if len(candidates) == 0 {
		return nil, nil, false, fmt.Errorf("%w for category %q", ErrNoProvider, eff.Category)
	}

	inputs := make([]aggregatedInput, 0, len(candidates))
	statuses := make([]ProviderStatus, 0, len(candidates)+len(skippedStatuses))
	totalFailed := len(skippedStatuses)
	totalOK := 0
	aggregate := func() []Result {
		return aggregateResults(inputs, eff.MaxResults)
	}

	batches := [][]Provider{}
	switch eff.Mode {
	case ModeSelected, ModeAll:
		batches = append(batches, candidates)
	case ModeAuto:
		preset := presetForDepth(eff.Depth)
		maxProviders := len(candidates)
		if preset.maxProviders > 0 && preset.maxProviders < maxProviders {
			maxProviders = preset.maxProviders
		}
		initial := preset.initialProviders
		if initial > maxProviders {
			initial = maxProviders
		}
		if initial < 1 {
			initial = 1
		}
		healthyCount := 0
		for _, provider := range candidates {
			if e.stats.snapshot(provider.Name()).Healthy {
				healthyCount++
			}
		}
		if healthyCount > 0 && initial > healthyCount {
			initial = healthyCount
		}
		batches = append(batches, candidates[:initial])
		executed := initial
		expansion := []Provider{}
		for executed < maxProviders {
			expansion = append(expansion, candidates[executed])
			executed++
		}
		// Expansion is applied only while unique results are insufficient.
		for _, provider := range expansion {
			batches = append(batches, []Provider{provider})
		}
	}

	for batchIndex, batch := range batches {
		if err := ctx.Err(); err != nil {
			return nil, nil, false, err
		}
		outcomes, err := e.executeBatch(ctx, batch, eff)
		if err != nil {
			return nil, nil, false, err
		}
		if err := ctx.Err(); err != nil {
			return nil, nil, false, err
		}
		for _, outcome := range outcomes {
			providerName := batch[outcome.index].Name()
			if outcome.err != nil {
				code, retryable, message := classifyProviderFailure(outcome.err)
				e.stats.record(providerName, false, 0, outcome.latency)
				statuses = append(statuses, ProviderStatus{
					Provider:   providerName,
					Status:     ProviderStatusError,
					DurationMS: outcome.latency.Milliseconds(),
					Retryable:  retryable,
					Code:       code,
					Error:      message,
				})
				totalFailed++
				continue
			}
			rawResults := outcome.response.Results
			if len(rawResults) > eff.MaxResults {
				rawResults = rawResults[:eff.MaxResults]
			}
			e.stats.record(providerName, true, len(rawResults), outcome.latency)
			statuses = append(statuses, ProviderStatus{
				Provider:   providerName,
				Status:     ProviderStatusOK,
				Results:    len(rawResults),
				DurationMS: outcome.latency.Milliseconds(),
			})
			inputs = append(inputs, aggregatedInput{provider: providerName, results: rawResults})
			totalOK++
		}
		if eff.Mode == ModeAuto && batchIndex+1 < len(batches) {
			if len(aggregate()) >= eff.MaxResults {
				break
			}
		}
	}

	statuses = append(statuses, skippedStatuses...)
	sortProviderStatuses(statuses)
	if totalOK == 0 {
		retryable := false
		for _, status := range statuses {
			if status.Retryable {
				retryable = true
				break
			}
		}
		return nil, nil, false, &AllProvidersError{Statuses: statuses, Retryable: retryable}
	}
	results := aggregate()
	partial := totalFailed > 0
	return results, statuses, partial, nil
}

func (e *Engine) executeBatch(ctx context.Context, batch []Provider, eff effectiveRequest) ([]providerOutcome, error) {
	outcomes := make([]providerOutcome, len(batch))
	received := 0
	channel := make(chan providerOutcome, len(batch))
	for index, provider := range batch {
		index := index
		provider := provider
		go func() {
			select {
			case e.sem <- struct{}{}:
				defer func() { <-e.sem }()
			case <-ctx.Done():
				channel <- providerOutcome{index: index, err: ctx.Err()}
				return
			}
			start := e.currentTime()
			request := ProviderRequest{
				Query:      eff.Query,
				Category:   eff.Category,
				Depth:      eff.Depth,
				MaxResults: eff.MaxResults,
			}
			response, err := provider.Search(ctx, request)
			latency := e.currentTime().Sub(start)
			if latency < 0 {
				latency = 0
			}
			channel <- providerOutcome{index: index, response: response, err: err, latency: latency}
		}()
	}
	for received < len(batch) {
		select {
		case outcome := <-channel:
			outcomes[outcome.index] = outcome
			received++
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return outcomes, nil
}

func providerSupports(provider Provider, category string) bool {
	for _, supported := range provider.Categories() {
		if supported == category {
			return true
		}
	}
	return false
}

func sortProvidersByName(providers []Provider) {
	sort.Slice(providers, func(i, j int) bool { return providers[i].Name() < providers[j].Name() })
}

func (e *Engine) sortAdaptive(providers []Provider) {
	sort.Slice(providers, func(i, j int) bool {
		left := e.stats.snapshot(providers[i].Name())
		right := e.stats.snapshot(providers[j].Name())
		if left.Healthy != right.Healthy {
			return left.Healthy
		}
		if left.Score != right.Score {
			return left.Score > right.Score
		}
		return providers[i].Name() < providers[j].Name()
	})
}

func sortProviderStatuses(statuses []ProviderStatus) {
	sort.Slice(statuses, func(i, j int) bool {
		return statuses[i].Provider < statuses[j].Provider
	})
}

type depthPreset struct {
	initialProviders int
	maxProviders     int
}

func presetForDepth(depth string) depthPreset {
	switch depth {
	case config.DepthQuick:
		return depthPreset{initialProviders: 1, maxProviders: 2}
	case config.DepthDeep:
		return depthPreset{initialProviders: 3, maxProviders: 0}
	default:
		return depthPreset{initialProviders: 2, maxProviders: 3}
	}
}

type codedProviderError interface {
	error
	ErrorCode() string
	ErrorRetryable() bool
}

func classifyProviderFailure(err error) (code string, retryable bool, message string) {
	if err == nil {
		return "PROVIDER_UNAVAILABLE", true, "provider failed"
	}
	var providerErr *ProviderError
	if errors.As(err, &providerErr) {
		message = providerErr.Message
		if message == "" {
			message = providerErr.Error()
		}
		return providerErr.Code, providerErr.Retryable, truncateText(message, 500)
	}
	var coded codedProviderError
	if errors.As(err, &coded) {
		code = coded.ErrorCode()
		if code == "" {
			code = "PROVIDER_UNAVAILABLE"
		}
		return code, coded.ErrorRetryable(), truncateText(coded.Error(), 500)
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "TIMEOUT", true, "provider request timed out"
	case errors.Is(err, context.Canceled):
		return "CANCELED", true, "provider request canceled"
	default:
		return "PROVIDER_UNAVAILABLE", true, truncateText(err.Error(), 500)
	}
}

func truncateText(value string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(value)
	if len(runes) <= maxRunes {
		return value
	}
	return string(runes[:maxRunes])
}

func sharedKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}
func (e *Engine) cached(ctx context.Context, key string, now time.Time) (Response, bool, bool) {
	if e.store == nil {
		r, ok := e.cache.get(key, now)
		return r, false, ok
	}
	r, err := e.store.Get(ctx, "search", sharedKey(key), "", e.cfg.Security.Offline)
	if err != nil {
		return Response{}, false, false
	}
	var response Response
	if json.Unmarshal(r.Data, &response) != nil || !validCachedResponse(response) {
		return Response{}, false, false
	}
	return sanitizeCachedResponse(response), e.cfg.Security.Offline || (!r.Expires.IsZero() && !now.Before(r.Expires)), true
}
