package gateway

import (
	"strings"
	"testing"
)

func TestRedactionPrefilterPreservesBehavior(t *testing.T) {
	r := newRedactor("configured-test-secret")

	cases := []string{
		"",
		"ordinary text without credentials",
		"Authorization: Bearer abc123",
		"AUTHORIZATION: Basic abc123",
		"API_KEY=abc123",
		"api-key: abc123",
		"access_token=abc123",
		"refresh_token=abc123",
		"client_secret=abc123",
		"password=abc123",
		"passwd abc123",
		"secret: abc123",
		"Bearer abc123",
		"token=abc123",
		"configured-test-secret",
		"Unicode: café PASSWORD=abc123",
		"ſecret=abc123",
		"api_Key=abc123",
		"\xffpassword=abc123",
		strings.Repeat("x", 1<<20),
		strings.Repeat("x", 1<<20) + " password=abc123",
	}

	for i, input := range cases {
		want := input
		for _, value := range r.values {
			want = strings.ReplaceAll(want, value, "[REDACTED]")
		}
		for _, pattern := range credentialPatterns {
			want = pattern.ReplaceAllString(want, "$1[REDACTED]")
		}
		if got := redactText(input, r); got != want {
			t.Errorf("case %d: optimized redaction differs from original", i)
		}
	}
}
