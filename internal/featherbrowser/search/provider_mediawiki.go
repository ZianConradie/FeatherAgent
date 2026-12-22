package search

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	"github.com/featheragent/featheragent/internal/featherbrowser/config"
)

// MediaWikiProvider searches a MediaWiki wiki through its public Action API.
// It is used for English Wikipedia and Wikinews with provider-specific
// capability declarations.
type MediaWikiProvider struct {
	name        string
	client      HTTPDoer
	apiURL      string
	articleBase *url.URL
	categories  []string
}

// NewWikipediaProvider creates the free, keyless Wikipedia provider.
func NewWikipediaProvider(client HTTPDoer) *MediaWikiProvider {
	return newMediaWikiProvider(
		"wikipedia",
		client,
		"https://en.wikipedia.org/w/api.php",
		"https://en.wikipedia.org/wiki/",
		[]string{CategoryGeneral, CategoryDocs, CategoryDocumentation, CategoryAcademic},
	)
}

// NewWikinewsProvider creates the free, keyless Wikinews provider.
func NewWikinewsProvider(client HTTPDoer) *MediaWikiProvider {
	return newMediaWikiProvider(
		"wikinews",
		client,
		"https://en.wikinews.org/w/api.php",
		"https://en.wikinews.org/wiki/",
		[]string{CategoryNews},
	)
}

func newMediaWikiProvider(name string, client HTTPDoer, apiURL, articleBase string, categories []string) *MediaWikiProvider {
	parsedBase, _ := url.Parse(articleBase)
	return &MediaWikiProvider{
		name:        name,
		client:      client,
		apiURL:      apiURL,
		articleBase: parsedBase,
		categories:  append([]string(nil), categories...),
	}
}

// Name returns the provider identifier.
func (p *MediaWikiProvider) Name() string { return p.name }

// Categories returns the categories this provider advertises.
func (p *MediaWikiProvider) Categories() []string {
	return append([]string(nil), p.categories...)
}

type mediaWikiResponse struct {
	Error *struct {
		Code string `json:"code"`
		Info string `json:"info"`
	} `json:"error"`
	Query struct {
		Search []struct {
			Title   string `json:"title"`
			Snippet string `json:"snippet"`
		} `json:"search"`
	} `json:"query"`
}

// Search performs a bounded read-only MediaWiki search. The query is passed
// verbatim as srsearch.
func (p *MediaWikiProvider) Search(ctx context.Context, request ProviderRequest) (ProviderResponse, error) {
	limit := clampLimit(request.MaxResults, config.MaxSearchResults)
	values := url.Values{}
	values.Set("action", "query")
	values.Set("list", "search")
	values.Set("srsearch", request.Query)
	values.Set("srlimit", strconv.Itoa(limit))
	values.Set("srprop", "snippet|timestamp")
	values.Set("format", "json")
	values.Set("formatversion", "2")
	endpoint, err := addQuery(p.apiURL, values)
	if err != nil {
		return ProviderResponse{}, err
	}
	response, err := doProviderGet(ctx, p.client, endpoint, headerValues(UserAgent, "application/json"))
	if err != nil {
		return ProviderResponse{}, err
	}
	var payload mediaWikiResponse
	if err := decodeProviderJSON(response.Body, &payload); err != nil {
		return ProviderResponse{}, err
	}
	if payload.Error != nil {
		return ProviderResponse{}, NewProviderError("PROVIDER_ERROR", sanitizeText(payload.Error.Info, 500), false, nil)
	}
	results := make([]ProviderResult, 0, len(payload.Query.Search))
	for _, item := range payload.Query.Search {
		if len(results) >= limit {
			break
		}
		title := sanitizeText(item.Title, maxProviderTitleRunes)
		if title == "" {
			continue
		}
		articleURL := p.articleURL(title)
		if articleURL == "" {
			continue
		}
		results = append(results, ProviderResult{
			Title:       title,
			URL:         articleURL,
			Description: sanitizeText(cleanHTMLText(item.Snippet), maxProviderDescription),
		})
	}
	return ProviderResponse{Results: results}, nil
}

func (p *MediaWikiProvider) articleURL(title string) string {
	if p.articleBase == nil {
		return ""
	}
	u := *p.articleBase
	normalizedTitle := strings.TrimPrefix(strings.ReplaceAll(title, " ", "_"), "/")
	u.Path = strings.TrimSuffix(u.Path, "/") + "/" + normalizedTitle
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

func clampLimit(limit, maximum int) int {
	if limit <= 0 {
		return 10
	}
	if maximum <= 0 || limit > maximum {
		limit = maximum
	}
	if limit <= 0 {
		limit = 10
	}
	return limit
}
