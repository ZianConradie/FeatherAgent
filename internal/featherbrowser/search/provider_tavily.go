package search

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/featheragent/featheragent/internal/featherbrowser/config"
)

// TavilyProvider searches the general web through Tavily's official keyless
// API mode. It requires no account or API key and sends the documented
// X-Tavily-Access-Mode: keyless header.
type TavilyProvider struct {
	client   HTTPDoer
	endpoint string
}

// NewTavilyProvider creates the free, keyless Tavily web search provider.
func NewTavilyProvider(client HTTPDoer) *TavilyProvider {
	return &TavilyProvider{
		client:   client,
		endpoint: "https://api.tavily.com/search",
	}
}

// Name returns the provider identifier.
func (p *TavilyProvider) Name() string { return "tavily" }

// Categories returns the categories this provider advertises.
func (p *TavilyProvider) Categories() []string {
	return []string{CategoryGeneral, CategoryNews}
}

type tavilyRequest struct {
	Query             string `json:"query"`
	SearchDepth       string `json:"search_depth"`
	MaxResults        int    `json:"max_results"`
	Topic             string `json:"topic"`
	IncludeAnswer     bool   `json:"include_answer"`
	IncludeRawContent bool   `json:"include_raw_content"`
	IncludeImages     bool   `json:"include_images"`
}

type tavilyResponse struct {
	Results []struct {
		Title   string `json:"title"`
		URL     string `json:"url"`
		Content string `json:"content"`
		Snippet string `json:"snippet"`
	} `json:"results"`
	Detail json.RawMessage `json:"detail"`
}

// Search performs a bounded read-only Tavily search. The query is sent
// verbatim as the query field; category selects general or news topic.
func (p *TavilyProvider) Search(ctx context.Context, request ProviderRequest) (ProviderResponse, error) {
	limit := clampLimit(request.MaxResults, config.MaxSearchResults)
	topic := "general"
	if request.Category == CategoryNews {
		topic = "news"
	}
	body, err := json.Marshal(tavilyRequest{
		Query:       request.Query,
		SearchDepth: "basic",
		MaxResults:  limit,
		Topic:       topic,
	})
	if err != nil {
		return ProviderResponse{}, NewProviderError("INVALID_REQUEST", "unable to encode provider request", false, err)
	}
	headers := headerValues(UserAgent, "application/json")
	headers.Set("Content-Type", "application/json")
	headers.Set("X-Tavily-Access-Mode", "keyless")
	response, err := doProviderRequest(ctx, p.client, http.MethodPost, p.endpoint, headers, body, true)
	if err != nil {
		return ProviderResponse{}, err
	}
	var payload tavilyResponse
	if err := decodeProviderJSON(response.Body, &payload); err != nil {
		return ProviderResponse{}, err
	}
	if detail := extractTavilyDetail(payload.Detail); detail != "" && len(payload.Results) == 0 {
		lower := strings.ToLower(detail)
		if strings.Contains(lower, "limit") || strings.Contains(lower, "rate") || strings.Contains(lower, "excessive") {
			return ProviderResponse{}, NewProviderError("RATE_LIMITED", sanitizeText(detail, 500), true, nil)
		}
		return ProviderResponse{}, NewProviderError("PROVIDER_ERROR", sanitizeText(detail, 500), false, nil)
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
		description := sanitizeText(item.Content, maxProviderDescription)
		if description == "" {
			description = sanitizeText(item.Snippet, maxProviderDescription)
		}
		results = append(results, ProviderResult{
			Title:       title,
			URL:         link,
			Description: description,
		})
	}
	return ProviderResponse{Results: results}, nil
}

func extractTavilyDetail(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var object struct {
		Error string `json:"error"`
		Msg   string `json:"msg"`
	}
	if json.Unmarshal(raw, &object) == nil {
		if object.Error != "" {
			return object.Error
		}
		return object.Msg
	}
	var list []struct {
		Msg string `json:"msg"`
	}
	if json.Unmarshal(raw, &list) == nil && len(list) > 0 {
		return list[0].Msg
	}
	return ""
}
