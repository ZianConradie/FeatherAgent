package web

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type redirectTransport struct{}

func (redirectTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusFound,
		Header:     http.Header{"Location": []string{"http://127.0.0.1/private"}},
		Body:       io.NopCloser(strings.NewReader("")),
	}, nil
}

func TestValidatePublicURLRejectsUnsafeDestinations(t *testing.T) {
	for _, raw := range []string{
		"file:///etc/passwd",
		"http://localhost/",
		"http://service.internal/",
		"http://printer.local/",
		"http://127.0.0.1/",
		"http://10.0.0.1/",
		"http://172.16.1.1/",
		"http://192.168.1.1/",
		"http://169.254.169.254/",
		"http://0.0.0.0/",
		"http://[::1]/",
		"http://[::ffff:127.0.0.1]/",
		"http://user:pass@example.com/",
		"http://example.com:8080/",
	} {
		if _, err := ValidatePublicURL(raw); err == nil {
			t.Errorf("ValidatePublicURL(%q) accepted an unsafe destination", raw)
		}
	}
	if parsed, err := ValidatePublicURL("https://8.8.8.8/path?q=1"); err != nil || parsed.Host != "8.8.8.8" {
		t.Fatalf("public literal IP rejected: %v %v", parsed, err)
	}
}

func TestSafeFetcherRejectsPrivateRedirects(t *testing.T) {
	fetcher := NewSafeFetcher()
	// The transport returns a redirect without a real network request while
	// the production redirect policy remains in effect.
	fetcher.Client.Transport = redirectTransport{}
	_, err := fetcher.Fetch(context.Background(), "https://8.8.8.8/page")
	if err == nil {
		t.Fatal("fetch followed a redirect to a private address")
	}
	if !strings.Contains(err.Error(), "private") && !strings.Contains(err.Error(), "internal") && !strings.Contains(err.Error(), "localhost") {
		t.Fatalf("unexpected redirect rejection: %v", err)
	}
}

func TestPaginateOffsetsAndByteLimit(t *testing.T) {
	text := strings.Join([]string{"one", "two", "three", "four", "five"}, "\n")
	body, next, total, truncated := Paginate(text, 2, 2, 1<<20)
	if body != "two\nthree" || next != 4 || total != 5 || !truncated {
		t.Fatalf("page = %q next=%d total=%d truncated=%v", body, next, total, truncated)
	}
	body, next, _, truncated = Paginate(text, -2, 10, 1<<20)
	if body != "four\nfive" || next != 6 || truncated {
		t.Fatalf("negative offset page = %q next=%d truncated=%v", body, next, truncated)
	}
	body, next, _, truncated = Paginate(strings.Repeat("x", 20), 1, 1, 5)
	if body != "" || next != 1 || !truncated {
		t.Fatalf("byte-limited page = %q next=%d truncated=%v", body, next, truncated)
	}
}
