package network

import (
	"net/http"
	"strconv"
	"testing"
	"time"
)

func TestDomainLimiterBackoffResetAndBoundedEviction(t *testing.T) {
	limiter := newDomainLimiter()
	now := time.Unix(100, 0)
	limiter.observe("example.test", 429, 0, now)
	if got := limiter.delay("example.test", now); got != domainPenaltyBase {
		t.Fatalf("first cooldown = %s", got)
	}
	limiter.observe("example.test", 429, 0, now.Add(100*time.Millisecond))
	if got := limiter.delay("example.test", now.Add(100*time.Millisecond)); got != time.Second {
		t.Fatalf("second cooldown remaining = %s", got)
	}
	limiter.observe("example.test", 200, 0, now.Add(2*time.Second))
	if got := limiter.delay("example.test", now.Add(2*time.Second)); got != 0 {
		t.Fatalf("success left cooldown = %s", got)
	}
	if _, ok := limiter.states["example.test"]; ok {
		t.Fatal("expired successful state was retained")
	}

	for i := 0; i < maxDomainStates+1; i++ {
		limiter.observe("host-"+strconv.Itoa(i), 429, 0, now.Add(time.Duration(i)*time.Millisecond))
	}
	if got := len(limiter.states); got != maxDomainStates {
		t.Fatalf("domain state count = %d, want <= %d", got, maxDomainStates)
	}
}

func TestParseRetryAfterAndRetryDelayBounds(t *testing.T) {
	now := time.Date(2026, time.December, 30, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		value string
		want  time.Duration
		valid bool
	}{
		{"0", 0, true},
		{"2", 2 * time.Second, true},
		{"999", maxRetryAfterWait + time.Second, true},
		{now.Add(3 * time.Second).Format(http.TimeFormat), 3 * time.Second, true},
		{now.Add(-time.Second).Format(http.TimeFormat), 0, true},
		{"invalid", 0, false},
	} {
		got, valid := parseRetryAfter(tc.value, now)
		if got != tc.want || valid != tc.valid {
			t.Errorf("parseRetryAfter(%q) = %s, %v, want %s, %v", tc.value, got, valid, tc.want, tc.valid)
		}
	}
	if retryDelay(0) != retryBaseDelay || retryDelay(1) != 400*time.Millisecond || retryDelay(20) != retryMaxDelay {
		t.Fatal("retry delay did not remain bounded")
	}
}
