// Package network is FeatherBrowser's shared networking foundation. All
// capability modules are expected to route HTTP requests through this client.
package network

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/featheragent/featheragent/internal/featherbrowser/config"
	"github.com/featheragent/featheragent/internal/featherbrowser/security"
)

const (
	maxNetworkAttempts = 3
	retryBaseDelay     = 200 * time.Millisecond
	retryMaxDelay      = 2 * time.Second
	maxRetryAfterWait  = 5 * time.Second
)

// Sentinel errors for network operations.
var (
	ErrInvalidRequest       = errors.New("invalid network request")
	ErrResponseTooLarge     = errors.New("response exceeds configured maximum bytes")
	ErrDecompressedTooLarge = errors.New("decompressed response exceeds configured maximum bytes")
	ErrUnsupportedEncoding  = errors.New("unsupported content encoding")
	ErrDecodeResponse       = errors.New("unable to decode response")
	ErrTooManyRedirects     = errors.New("maximum redirects exceeded")
	ErrInvalidRedirect      = errors.New("invalid redirect target")
	ErrRateLimited          = errors.New("domain is in a rate-limit cooldown")
	ErrTransport            = errors.New("network request failed")
)

// Request describes one bounded HTTP request.
type Request struct {
	Method  string
	URL     string
	Headers http.Header
	Body    []byte
	// ReadOnly marks a non-state-changing request (for example a search POST)
	// as eligible for bounded automatic retries. GET/HEAD/OPTIONS/TRACE are
	// already treated as safe; state-changing methods are never retried.
	ReadOnly bool
	// NoRedirect exposes a redirect response to callers that must validate each
	// subsequent hop themselves, such as the browser request broker.
	NoRedirect bool
	// NoRetry prevents automatic retries even for safe methods.
	NoRetry bool
	// MaxBytes optionally tightens both raw and decompressed response limits.
	MaxBytes int64
}

// Response is a bounded HTTP response. Non-2xx status codes are returned as
// responses rather than transport errors so callers can report partial
// results and status details explicitly.
type Response struct {
	StatusCode int
	Headers    http.Header
	Body       []byte
	URL        string
	Duration   time.Duration
	// DownloadedBytes counts the larger of raw and decoded body sizes.
	DownloadedBytes int64
}

// Client is a bounded, security-aware HTTP client.
type Client struct {
	httpClient *http.Client
	policy     security.Policy
	limits     config.NetworkConfig
	semaphore  chan struct{}
	domains    *domainLimiter
}

// New builds a networking client from a validated configuration.
func New(cfg config.Config) (*Client, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	policy := security.Policy{
		Offline:             cfg.Security.Offline,
		AllowPrivateNetwork: cfg.Security.AllowPrivateNetwork,
		TLSCAFile:           cfg.Security.TLSCAFile,
	}
	tlsConfig, err := policy.TLSConfig()
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{
		// Proxy handling is intentionally not enabled in Milestone 1. When
		// added, proxy connections must use the same policy validation.
		Proxy:                 nil,
		DialContext:           policy.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          cfg.Network.MaxConcurrent * 2,
		MaxIdleConnsPerHost:   cfg.Network.MaxConcurrent,
		MaxConnsPerHost:       cfg.Network.MaxConcurrent,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   cfg.Network.Timeout.Duration(),
		ResponseHeaderTimeout: cfg.Network.Timeout.Duration(),
		ExpectContinueTimeout: time.Second,
		TLSClientConfig:       tlsConfig,
		// Compression is decoded manually so decompression expansion is
		// bounded independently from downloaded response bytes.
		DisableCompression: true,
	}
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > cfg.Network.MaxRedirects {
				return ErrTooManyRedirects
			}
			if _, err := security.ValidateURL(req.URL.String()); err != nil {
				return fmt.Errorf("%w: %v", ErrInvalidRedirect, err)
			}
			if len(via) > 0 && (req.URL.Scheme != via[0].URL.Scheme || req.URL.Host != via[0].URL.Host) {
				req.Header.Del("Authorization")
				req.Header.Del("Cookie")
			}
			return nil
		},
	}
	return &Client{
		httpClient: client,
		policy:     policy,
		limits:     cfg.Network,
		semaphore:  make(chan struct{}, cfg.Network.MaxConcurrent),
		domains:    newDomainLimiter(),
	}, nil
}

// Close releases idle connections held by the client.
func (c *Client) Close() error {
	if c.httpClient != nil {
		c.httpClient.CloseIdleConnections()
	}
	return nil
}

// Get performs a GET request with the shared client.
func (c *Client) Get(ctx context.Context, rawURL string) (*Response, error) {
	return c.Do(ctx, Request{Method: http.MethodGet, URL: rawURL})
}

// Do performs a bounded HTTP request. It honors context cancellation, a
// per-request timeout, offline mode, private-network blocking, redirect limits,
// concurrency limits, response byte limits, decompression expansion limits and
// bounded retries for safe read-only requests, including Retry-After.
func (c *Client) Do(ctx context.Context, request Request) (*Response, error) {
	if ctx == nil {
		return nil, fmt.Errorf("%w: nil context", ErrInvalidRequest)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := c.policy.CheckOffline(); err != nil {
		return nil, err
	}
	parsed, err := security.ValidateURL(request.URL)
	if err != nil {
		return nil, err
	}
	method := request.Method
	if method == "" {
		method = http.MethodGet
	}
	if request.Body != nil && len(request.Body) == 0 {
		request.Body = nil
	}

	reqCtx := ctx
	var cancel context.CancelFunc
	if timeout := c.limits.Timeout.Duration(); timeout > 0 {
		reqCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	host := parsed.Hostname()
	if wait := c.domains.delay(host, time.Now()); wait > 0 {
		if wait > maxRetryAfterWait {
			return nil, fmt.Errorf("%w: host %s cooldown %s", ErrRateLimited, host, wait.Round(time.Millisecond))
		}
		if err := waitForRetry(reqCtx, wait); err != nil {
			return nil, normalizeTransportError(err)
		}
	}

	attempts := 1
	if !request.NoRetry && retrySafe(method, request.ReadOnly) {
		attempts = maxNetworkAttempts
	}
	start := time.Now()
	for attempt := 0; attempt < attempts; attempt++ {
		if err := reqCtx.Err(); err != nil {
			return nil, normalizeTransportError(err)
		}
		response, err := c.doOnce(reqCtx, method, parsed.String(), request)
		if err != nil {
			if attempt+1 < attempts && reqCtx.Err() == nil && transientNetworkError(err) {
				if waitErr := waitForRetry(reqCtx, retryDelay(attempt)); waitErr != nil {
					return nil, normalizeTransportError(waitErr)
				}
				continue
			}
			return nil, err
		}
		if !retryableStatus(response.StatusCode) || attempt+1 >= attempts {
			retryAfter, _ := parseRetryAfter(response.Headers.Get("Retry-After"), time.Now())
			c.domains.observe(host, response.StatusCode, retryAfter, time.Now())
			response.Duration = time.Since(start)
			return response, nil
		}
		retryAfter, hasRetryAfter := parseRetryAfter(response.Headers.Get("Retry-After"), time.Now())
		if hasRetryAfter && retryAfter > maxRetryAfterWait {
			c.domains.observe(host, response.StatusCode, retryAfter, time.Now())
			response.Duration = time.Since(start)
			return response, nil
		}
		wait := retryDelay(attempt)
		if hasRetryAfter {
			wait = retryAfter
		}
		if wait > maxRetryAfterWait {
			wait = maxRetryAfterWait
		}
		if err := waitForRetry(reqCtx, wait); err != nil {
			return nil, normalizeTransportError(err)
		}
	}
	return nil, fmt.Errorf("%w: retry loop exhausted", ErrInvalidRequest)
}

func (c *Client) doOnce(ctx context.Context, method, target string, request Request) (*Response, error) {
	httpReq, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(request.Body))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidRequest, err)
	}
	for key, values := range request.Headers {
		for _, value := range values {
			httpReq.Header.Add(key, value)
		}
	}
	if _, ok := httpReq.Header["Accept-Encoding"]; !ok {
		httpReq.Header.Set("Accept-Encoding", "gzip")
	}

	select {
	case c.semaphore <- struct{}{}:
		defer func() { <-c.semaphore }()
	case <-ctx.Done():
		return nil, normalizeTransportError(ctx.Err())
	}

	start := time.Now()
	client := c.httpClient
	if request.NoRedirect {
		copy := *client
		copy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		client = &copy
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, normalizeTransportError(err)
	}
	defer resp.Body.Close()

	rawLimit, decodedLimit := c.limits.MaxResponseBytes, c.limits.MaxDecompressedBytes
	if request.MaxBytes > 0 {
		rawLimit = min(rawLimit, request.MaxBytes)
		decodedLimit = min(decodedLimit, request.MaxBytes)
	}
	if resp.ContentLength > rawLimit {
		return nil, fmt.Errorf("%w: content length exceeds limit", ErrResponseTooLarge)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limitPlusOne(rawLimit)))
	if err != nil {
		return nil, normalizeTransportError(err)
	}
	if int64(len(raw)) > rawLimit {
		return nil, fmt.Errorf("%w: maximum %d bytes", ErrResponseTooLarge, rawLimit)
	}

	body, err := decodeBody(raw, resp.Header.Get("Content-Encoding"), decodedLimit)
	if err != nil {
		return nil, err
	}

	return &Response{
		StatusCode:      resp.StatusCode,
		Headers:         resp.Header.Clone(),
		Body:            body,
		URL:             resp.Request.URL.String(),
		Duration:        time.Since(start),
		DownloadedBytes: int64(max(len(raw), len(body))),
	}, nil
}

func retrySafe(method string, readOnly bool) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace:
		return true
	case http.MethodPost:
		return readOnly
	default:
		return false
	}
}

func retryableStatus(status int) bool {
	switch status {
	case http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests,
		http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func retryDelay(attempt int) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	delay := retryBaseDelay << attempt
	if delay > retryMaxDelay || delay <= 0 {
		return retryMaxDelay
	}
	return delay
}

func parseRetryAfter(value string, now time.Time) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	if seconds, err := strconv.ParseUint(value, 10, 64); err == nil {
		if seconds > uint64(maxRetryAfterWait/time.Second) {
			return maxRetryAfterWait + time.Second, true
		}
		return time.Duration(seconds) * time.Second, true
	} else if errors.Is(err, strconv.ErrRange) {
		return maxRetryAfterWait + time.Second, true
	}
	if when, err := http.ParseTime(value); err == nil {
		delay := when.Sub(now)
		if delay < 0 {
			return 0, true
		}
		return delay, true
	}
	return 0, false
}

func waitForRetry(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			return nil
		}
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func transientNetworkError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, security.ErrOffline) || errors.Is(err, security.ErrBlockedPrivateNetwork) ||
		errors.Is(err, ErrInvalidRequest) || errors.Is(err, ErrResponseTooLarge) ||
		errors.Is(err, ErrDecompressedTooLarge) || errors.Is(err, ErrUnsupportedEncoding) ||
		errors.Is(err, ErrDecodeResponse) || errors.Is(err, ErrTooManyRedirects) ||
		errors.Is(err, ErrInvalidRedirect) || errors.Is(err, ErrRateLimited) {
		return false
	}
	var netErr net.Error
	return errors.As(err, &netErr) && (netErr.Timeout() || netErr.Temporary())
}

func normalizeTransportError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("request timed out: %w", context.DeadlineExceeded)
	}
	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("request canceled: %w", context.Canceled)
	}
	// net/http includes the full URL in url.Error. Its query may contain
	// credentials, so do not include it in ordinary error messages.
	var uerr *url.Error
	if errors.As(err, &uerr) {
		return redactedTransportError{cause: err}
	}
	return err
}

type redactedTransportError struct{ cause error }

func (e redactedTransportError) Error() string {
	for _, known := range []error{security.ErrBlockedPrivateNetwork, security.ErrOffline, security.ErrInvalidAddress, ErrTooManyRedirects, ErrInvalidRedirect} {
		if errors.Is(e.cause, known) {
			return known.Error()
		}
	}
	return ErrTransport.Error()
}

func (e redactedTransportError) Unwrap() error        { return e.cause }
func (e redactedTransportError) Is(target error) bool { return target == ErrTransport }

func limitPlusOne(maxBytes int64) int64 {
	if maxBytes == math.MaxInt64 {
		return maxBytes
	}
	return maxBytes + 1
}

func decodeBody(raw []byte, encoding string, maxDecompressed int64) ([]byte, error) {
	if len(raw) == 0 {
		return raw, nil
	}
	encoding = strings.ToLower(strings.TrimSpace(encoding))
	switch encoding {
	case "", "identity":
		return raw, nil
	case "gzip":
		reader, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrDecodeResponse, err)
		}
		defer reader.Close()
		decoded, err := io.ReadAll(io.LimitReader(reader, limitPlusOne(maxDecompressed)))
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrDecodeResponse, err)
		}
		if int64(len(decoded)) > maxDecompressed {
			return nil, fmt.Errorf("%w: maximum %d bytes", ErrDecompressedTooLarge, maxDecompressed)
		}
		return decoded, nil
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedEncoding, encoding)
	}
}
