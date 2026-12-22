package search

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/featheragent/featheragent/internal/featherbrowser/config"
)

// StackExchangeProvider searches questions on Stack Overflow through the public
// Stack Exchange API. Responses include the required provider attribution.
type StackExchangeProvider struct {
	client   HTTPDoer
	endpoint string
	site     string

	mu           sync.Mutex
	backoffUntil time.Time
	now          func() time.Time
}

// NewStackExchangeProvider creates the free, keyless Stack Overflow provider.
func NewStackExchangeProvider(client HTTPDoer) *StackExchangeProvider {
	return &StackExchangeProvider{
		client:   client,
		endpoint: "https://api.stackexchange.com/2.3/search/advanced",
		site:     "stackoverflow",
		now:      time.Now,
	}
}

// Name returns the provider identifier.
func (p *StackExchangeProvider) Name() string { return "stackexchange" }

// Categories returns the categories this provider advertises.
func (p *StackExchangeProvider) Categories() []string {
	return []string{CategoryCode, CategoryDocs, CategoryDocumentation}
}

type stackExchangeResponse struct {
	ErrorID      int    `json:"error_id"`
	ErrorName    string `json:"error_name"`
	ErrorMessage string `json:"error_message"`
	Backoff      int    `json:"backoff"`
	Items        []struct {
		Title   string `json:"title"`
		Link    string `json:"link"`
		Body    string `json:"body"`
		Excerpt string `json:"excerpt"`
	} `json:"items"`
}

// Search performs a bounded read-only Stack Exchange search. The query is
// passed verbatim as the q parameter. A provider-requested backoff prevents
// additional calls until its deadline instead of hammering the API.
func (p *StackExchangeProvider) Search(ctx context.Context, request ProviderRequest) (ProviderResponse, error) {
	if err := p.checkBackoff(); err != nil {
		return ProviderResponse{}, err
	}
	limit := clampLimit(request.MaxResults, config.MaxSearchResults)
	values := url.Values{}
	values.Set("order", "desc")
	values.Set("sort", "relevance")
	values.Set("q", request.Query)
	values.Set("site", p.site)
	values.Set("pagesize", strconv.Itoa(limit))
	values.Set("filter", "withbody")
	endpoint, err := addQuery(p.endpoint, values)
	if err != nil {
		return ProviderResponse{}, err
	}
	response, err := doProviderGet(ctx, p.client, endpoint, headerValues(UserAgent, "application/json"))
	if err != nil {
		return ProviderResponse{}, err
	}
	var payload stackExchangeResponse
	if err := decodeProviderJSON(response.Body, &payload); err != nil {
		return ProviderResponse{}, err
	}
	if payload.Backoff > 0 {
		p.setBackoff(payload.Backoff)
	}
	if payload.ErrorID != 0 || payload.ErrorName != "" {
		retryable := strings.Contains(payload.ErrorName, "throttle") || strings.Contains(payload.ErrorName, "rate")
		code := "PROVIDER_ERROR"
		if retryable {
			code = "RATE_LIMITED"
		}
		return ProviderResponse{}, NewProviderError(code, sanitizeText(payload.ErrorMessage, 500), retryable, nil)
	}
	results := make([]ProviderResult, 0, len(payload.Items))
	for _, item := range payload.Items {
		if len(results) >= limit {
			break
		}
		title := sanitizeText(cleanHTMLText(item.Title), maxProviderTitleRunes)
		link := strings.TrimSpace(item.Link)
		if title == "" || link == "" {
			continue
		}
		description := cleanHTMLText(item.Excerpt)
		if description == "" {
			description = cleanHTMLText(item.Body)
		}
		description = truncateRunes(description, 300)
		results = append(results, ProviderResult{
			Title:       title,
			URL:         link,
			Description: description,
		})
	}
	return ProviderResponse{Results: results}, nil
}

func (p *StackExchangeProvider) checkBackoff() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.backoffUntil.IsZero() {
		return nil
	}
	now := time.Now()
	if p.now != nil {
		now = p.now()
	}
	if now.Before(p.backoffUntil) {
		remaining := p.backoffUntil.Sub(now).Round(time.Second)
		if remaining < time.Second {
			remaining = time.Second
		}
		return NewProviderError("RATE_LIMITED", "provider requested backoff for "+remaining.String(), true, nil)
	}
	p.backoffUntil = time.Time{}
	return nil
}

func (p *StackExchangeProvider) setBackoff(seconds int) {
	if seconds <= 0 {
		return
	}
	if seconds > 3600 {
		seconds = 3600
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	if p.now != nil {
		now = p.now()
	}
	until := now.Add(time.Duration(seconds) * time.Second)
	if until.After(p.backoffUntil) {
		p.backoffUntil = until
	}
}
