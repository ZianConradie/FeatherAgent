package search

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/featheragent/featheragent/internal/featherbrowser/network"
)

// UserAgent identifies the embedded FeatherBrowser runtime to public provider
// APIs that require a descriptive client identity (for example Wikimedia).
// FeatherAgent integration: upstream identifies as FeatherBrowser only; the
// embedded runtime names FeatherAgent and retains upstream attribution.
const UserAgent = "FeatherAgent/0.9.0 (embedded FeatherBrowser/0.1.0; https://github.com/ZianConradie/FeatherBrowser)"

// HTTPDoer is the shared bounded HTTP client used by real provider adapters.
type HTTPDoer interface {
	Do(ctx context.Context, request network.Request) (*network.Response, error)
}

func addQuery(endpoint string, values url.Values) (string, error) {
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return "", NewProviderError("INVALID_ENDPOINT", "provider endpoint is invalid", false, err)
	}
	query := parsed.Query()
	for key, list := range values {
		query[key] = append([]string(nil), list...)
	}
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

func doProviderGet(ctx context.Context, client HTTPDoer, endpoint string, headers http.Header) (*network.Response, error) {
	return doProviderRequest(ctx, client, http.MethodGet, endpoint, headers, nil, true)
}

func doProviderRequest(ctx context.Context, client HTTPDoer, method, endpoint string, headers http.Header, body []byte, readOnly bool) (*network.Response, error) {
	if client == nil {
		return nil, NewProviderError("PROVIDER_UNAVAILABLE", "no shared network client configured", false, nil)
	}
	request := network.Request{
		Method:   method,
		URL:      endpoint,
		Headers:  headers,
		Body:     body,
		ReadOnly: readOnly,
	}
	response, err := client.Do(ctx, request)
	if err != nil {
		if errors.Is(err, network.ErrRateLimited) {
			return nil, NewProviderError("RATE_LIMITED", sanitizeText(err.Error(), 500), true, err)
		}
		code := "PROVIDER_UNAVAILABLE"
		if isContextCanceled(err) {
			code = "CANCELED"
		} else if isContextDeadline(err) {
			code = "TIMEOUT"
		}
		return nil, NewProviderError(code, err.Error(), isRetryableNetworkError(err), err)
	}
	if response.StatusCode == http.StatusTooManyRequests ||
		(response.StatusCode == http.StatusForbidden &&
			(response.Headers.Get("X-RateLimit-Remaining") == "0" || response.Headers.Get("Retry-After") != "")) {
		return nil, NewProviderError("RATE_LIMITED", fmt.Sprintf("provider returned HTTP %d", response.StatusCode), true, nil)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		retryable := response.StatusCode >= 500
		return nil, NewProviderError("HTTP_ERROR", fmt.Sprintf("provider returned HTTP %d", response.StatusCode), retryable, nil)
	}
	return response, nil
}

func isContextCanceled(err error) bool {
	return errors.Is(err, context.Canceled)
}

func isContextDeadline(err error) bool {
	return errors.Is(err, context.DeadlineExceeded)
}

func isRetryableNetworkError(err error) bool {
	if isContextCanceled(err) || isContextDeadline(err) {
		return true
	}
	if err == nil {
		return false
	}
	var netErr interface{ Timeout() bool }
	return errors.As(err, &netErr) && netErr.Timeout()
}

func decodeProviderJSON(body []byte, destination any) error {
	if err := json.Unmarshal(body, destination); err != nil {
		return NewProviderError("INVALID_PROVIDER_RESPONSE", "provider returned malformed JSON", false, err)
	}
	return nil
}

var htmlTagPattern = regexp.MustCompile(`<[^>]*>`)

const (
	maxProviderHTMLBytes   = 64 * 1024
	maxProviderTitleRunes  = 300
	maxProviderDescription = 500
)

func cleanHTMLText(value string) string {
	if value == "" {
		return ""
	}
	value = truncateUTF8Bytes(value, maxProviderHTMLBytes)
	stripped := htmlTagPattern.ReplaceAllString(value, " ")
	unescaped := html.UnescapeString(stripped)
	return sanitizeText(unescaped, 0)
}

// sanitizeText removes control characters, collapses whitespace and optionally
// truncates to a bounded number of Unicode code points. It does not paraphrase
// or otherwise rewrite factual wording.
func sanitizeText(value string, maxRunes int) string {
	if value == "" {
		return ""
	}
	value = truncateUTF8Bytes(value, maxProviderHTMLBytes)
	cleaned := strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' {
			return ' '
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return ' '
		}
		return r
	}, value)
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	if maxRunes > 0 {
		cleaned = truncateRunes(cleaned, maxRunes)
	}
	return cleaned
}

func truncateUTF8Bytes(value string, maxBytes int) string {
	if maxBytes <= 0 || len(value) <= maxBytes {
		return value
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut]
}

func truncateRunes(value string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(value)
	if len(runes) <= maxRunes {
		return value
	}
	if maxRunes == 1 {
		return "…"
	}
	return string(runes[:maxRunes-1]) + "…"
}

func headerValues(userAgent, accept string) http.Header {
	headers := make(http.Header)
	if userAgent != "" {
		headers.Set("User-Agent", userAgent)
	}
	if accept != "" {
		headers.Set("Accept", accept)
	}
	return headers
}
