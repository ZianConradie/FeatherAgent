package search

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"

	"github.com/featheragent/featheragent/internal/featherbrowser/config"
)

// FreeSerpProvider searches the general web through FreeSerp's keyless Global
// web API. It requires no account or API key and identifies the client using
// the documented X-Agent/User-Agent headers.
type FreeSerpProvider struct {
	client   HTTPDoer
	endpoint string
}

// NewFreeSerpProvider creates the free, keyless FreeSerp general web provider.
func NewFreeSerpProvider(client HTTPDoer) *FreeSerpProvider {
	return &FreeSerpProvider{
		client:   client,
		endpoint: "https://freeserp.ai/api.php",
	}
}

// Name returns the provider identifier.
func (p *FreeSerpProvider) Name() string { return "freeserp" }

// Categories returns the categories this provider advertises.
func (p *FreeSerpProvider) Categories() []string {
	return []string{CategoryGeneral}
}

type freeSerpResponse struct {
	OK             *bool           `json:"ok"`
	EngineFallback bool            `json:"engine_fallback"`
	Error          json.RawMessage `json:"error"`
	Message        string          `json:"message"`
	Results        []struct {
		URL       string `json:"url"`
		Title     string `json:"title"`
		Snippet   string `json:"snippet"`
		AISummary string `json:"ai_summary"`
	} `json:"results"`
}

// Search performs a bounded read-only FreeSerp Global web search. The query is
// sent verbatim as the q parameter. Site-profile fallback responses are
// reported as provider failures rather than misrepresented as web results.
func (p *FreeSerpProvider) Search(ctx context.Context, request ProviderRequest) (ProviderResponse, error) {
	limit := clampLimit(request.MaxResults, config.MaxSearchResults)
	values := url.Values{}
	values.Set("index", "web")
	values.Set("q", request.Query)
	values.Set("size", strconv.Itoa(limit))
	endpoint, err := addQuery(p.endpoint, values)
	if err != nil {
		return ProviderResponse{}, err
	}
	headers := headerValues(UserAgent, "application/json")
	headers.Set("X-Agent", UserAgent)
	response, err := doProviderGet(ctx, p.client, endpoint, headers)
	if err != nil {
		return ProviderResponse{}, err
	}
	var payload freeSerpResponse
	if err := decodeProviderJSON(response.Body, &payload); err != nil {
		return ProviderResponse{}, err
	}
	if payload.OK != nil && !*payload.OK {
		message := payload.Message
		if message == "" {
			message = extractFreeSerpError(payload.Error)
		}
		if message == "" {
			message = "provider reported an unsuccessful response"
		}
		return ProviderResponse{}, NewProviderError("PROVIDER_ERROR", sanitizeText(message, 500), false, nil)
	}
	if payload.EngineFallback {
		return ProviderResponse{}, NewProviderError("PROVIDER_UNAVAILABLE", "web index unavailable; provider returned site-profile fallback", true, nil)
	}
	results := make([]ProviderResult, 0, len(payload.Results))
	for _, item := range payload.Results {
		if len(results) >= limit {
			break
		}
		title := sanitizeText(item.Title, maxProviderTitleRunes)
		link := strings.TrimSpace(item.URL)
		if title == "" || link == "" {
			continue
		}
		description := sanitizeText(cleanHTMLText(item.Snippet), maxProviderDescription)
		if description == "" {
			description = sanitizeText(cleanHTMLText(item.AISummary), maxProviderDescription)
		}
		results = append(results, ProviderResult{
			Title:       title,
			URL:         link,
			Description: description,
		})
	}
	return ProviderResponse{Results: results}, nil
}

func extractFreeSerpError(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var object struct {
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	if json.Unmarshal(raw, &object) == nil {
		if object.Message != "" {
			return object.Message
		}
		return object.Error
	}
	return ""
}
