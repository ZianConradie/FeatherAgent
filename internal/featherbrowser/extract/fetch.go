package extract

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/featheragent/featheragent/internal/featherbrowser/network"
)

// Fetched is one bounded source response.
type Fetched struct {
	URL         string
	FinalURL    string
	ContentType string
	Body        []byte
	StatusCode  int
	Duration    time.Duration
	RetrievedAt time.Time
	CacheStatus string
	Stale       bool
}

// Fetcher retrieves the raw source for extraction.
type Fetcher interface {
	Fetch(ctx context.Context, rawURL string) (*Fetched, error)
}

// NetworkFetcher uses the shared bounded networking foundation.
type NetworkFetcher struct {
	Client *network.Client
}

// Fetch performs a bounded GET request and enforces 2xx status handling.
func (f NetworkFetcher) Fetch(ctx context.Context, rawURL string) (*Fetched, error) {
	if f.Client == nil {
		return nil, fmt.Errorf("%w: network client is not configured", ErrInvalidRequest)
	}
	start := time.Now()
	response, err := f.Client.Get(ctx, rawURL)
	if err != nil {
		return nil, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		retryable := response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= 500
		return nil, &HTTPStatusError{StatusCode: response.StatusCode, Retryable: retryable}
	}
	duration := response.Duration
	if duration <= 0 {
		duration = time.Since(start)
	}
	return &Fetched{
		URL:         rawURL,
		FinalURL:    response.URL,
		ContentType: response.Headers.Get("Content-Type"),
		Body:        response.Body,
		StatusCode:  response.StatusCode,
		Duration:    duration,
	}, nil
}

func isContextError(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}
