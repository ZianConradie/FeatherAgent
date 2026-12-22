package search

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	"github.com/featheragent/featheragent/internal/featherbrowser/config"
)

// GitHubProvider searches GitHub repositories through the public REST API. Code
// search requires authentication and is intentionally not used.
type GitHubProvider struct {
	client   HTTPDoer
	endpoint string
}

// NewGitHubProvider creates the free, keyless GitHub repository provider.
func NewGitHubProvider(client HTTPDoer) *GitHubProvider {
	return &GitHubProvider{
		client:   client,
		endpoint: "https://api.github.com/search/repositories",
	}
}

// Name returns the provider identifier.
func (p *GitHubProvider) Name() string { return "github" }

// Categories returns the categories this provider advertises.
func (p *GitHubProvider) Categories() []string {
	return []string{CategoryCode, CategoryRepositories}
}

type gitHubResponse struct {
	TotalCount int    `json:"total_count"`
	Message    string `json:"message"`
	Items      []struct {
		FullName    string  `json:"full_name"`
		HTMLURL     string  `json:"html_url"`
		Description *string `json:"description"`
	} `json:"items"`
}

// Search performs a bounded read-only repository search. The query is passed
// verbatim as the GitHub search q parameter.
func (p *GitHubProvider) Search(ctx context.Context, request ProviderRequest) (ProviderResponse, error) {
	limit := clampLimit(request.MaxResults, config.MaxSearchResults)
	values := url.Values{}
	values.Set("q", request.Query)
	values.Set("per_page", strconv.Itoa(limit))
	endpoint, err := addQuery(p.endpoint, values)
	if err != nil {
		return ProviderResponse{}, err
	}
	headers := headerValues(UserAgent, "application/vnd.github+json")
	headers.Set("X-GitHub-Api-Version", "2022-11-28")
	response, err := doProviderGet(ctx, p.client, endpoint, headers)
	if err != nil {
		return ProviderResponse{}, err
	}
	var payload gitHubResponse
	if err := decodeProviderJSON(response.Body, &payload); err != nil {
		return ProviderResponse{}, err
	}
	if payload.Message != "" && len(payload.Items) == 0 {
		return ProviderResponse{}, NewProviderError("PROVIDER_ERROR", sanitizeText(payload.Message, 500), false, nil)
	}
	results := make([]ProviderResult, 0, len(payload.Items))
	for _, item := range payload.Items {
		if len(results) >= limit {
			break
		}
		title := sanitizeText(item.FullName, maxProviderTitleRunes)
		link := strings.TrimSpace(item.HTMLURL)
		if title == "" || link == "" {
			continue
		}
		description := ""
		if item.Description != nil {
			description = sanitizeText(*item.Description, maxProviderDescription)
		}
		results = append(results, ProviderResult{
			Title:       title,
			URL:         link,
			Description: description,
		})
	}
	return ProviderResponse{Results: results}, nil
}
