package network

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/featherbrowser/config"
	"github.com/featheragent/featheragent/internal/featherbrowser/security"
)

func networkConfig() config.Config {
	cfg := config.Default()
	cfg.Network.Timeout = config.Duration(2 * time.Second)
	return cfg
}

func TestDefaultNetworkPolicyBlocksLoopbackBeforeRequest(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	client, err := New(networkConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	_, err = client.Get(context.Background(), server.URL)
	if !errors.Is(err, security.ErrBlockedPrivateNetwork) {
		t.Fatalf("loopback request error = %v", err)
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("blocked request reached server %d times", got)
	}
}

func TestOfflinePolicyRejectsBeforeRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	defer server.Close()
	cfg := networkConfig()
	cfg.Security.Offline = true
	client, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	_, err = client.Get(context.Background(), server.URL)
	if !errors.Is(err, security.ErrOffline) {
		t.Fatalf("offline request error = %v", err)
	}
}

func TestExplicitPrivateNetworkOptInAllowsLoopback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	cfg := networkConfig()
	cfg.Security.AllowPrivateNetwork = true
	client, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	response, err := client.Get(context.Background(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("response status = %d", response.StatusCode)
	}
}

func TestDecompressedResponseLimit(t *testing.T) {
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := writer.Write(bytes.Repeat([]byte("x"), 4096)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write(compressed.Bytes())
	}))
	defer server.Close()
	cfg := networkConfig()
	cfg.Security.AllowPrivateNetwork = true
	cfg.Network.MaxResponseBytes = 1024
	cfg.Network.MaxDecompressedBytes = 64
	client, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	_, err = client.Do(context.Background(), Request{URL: server.URL, NoRetry: true})
	if !errors.Is(err, ErrDecompressedTooLarge) {
		t.Fatalf("decompressed response error = %v", err)
	}
}

func TestRedirectAndUnsafeRetryBounds(t *testing.T) {
	t.Run("redirect limit", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/last" {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next := "/middle"
			if r.URL.Path == "/middle" {
				next = "/last"
			}
			http.Redirect(w, r, next, http.StatusFound)
		}))
		defer server.Close()
		cfg := networkConfig()
		cfg.Security.AllowPrivateNetwork = true
		cfg.Network.MaxRedirects = 1
		client, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()
		_, err = client.Get(context.Background(), server.URL+"/start")
		if !errors.Is(err, ErrTooManyRedirects) {
			t.Fatalf("redirect error = %v", err)
		}
	})

	t.Run("post is not retried without read-only declaration", func(t *testing.T) {
		var requests atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			requests.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer server.Close()
		cfg := networkConfig()
		cfg.Security.AllowPrivateNetwork = true
		client, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()
		response, err := client.Do(context.Background(), Request{Method: http.MethodPost, URL: server.URL, Body: []byte("synthetic"), NoRetry: false})
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != http.StatusServiceUnavailable || requests.Load() != 1 {
			t.Fatalf("POST status=%d request count=%d", response.StatusCode, requests.Load())
		}
	})
}

func TestSafeGETRetriesTransientStatusAndRedactsTransportErrors(t *testing.T) {
	t.Run("safe GET retry", func(t *testing.T) {
		var requests atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if requests.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}))
		defer server.Close()
		cfg := networkConfig()
		cfg.Security.AllowPrivateNetwork = true
		client, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()
		response, err := client.Get(context.Background(), server.URL)
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != http.StatusNoContent || requests.Load() != 2 {
			t.Fatalf("GET status=%d request count=%d", response.StatusCode, requests.Load())
		}
	})

	t.Run("transport URL is redacted", func(t *testing.T) {
		cause := &url.Error{Op: "Get", URL: "https://example.invalid/path?api_key=secret-value", Err: fmt.Errorf("dial failed")}
		got := normalizeTransportError(cause)
		if !errors.Is(got, ErrTransport) || strings.Contains(got.Error(), "secret-value") || strings.Contains(got.Error(), "example.invalid") {
			t.Fatalf("transport error was not redacted: %v", got)
		}
	})
}

func TestDecodeBodyRejectsMalformedAndUnsupportedEncodings(t *testing.T) {
	if _, err := decodeBody([]byte("not gzip"), "gzip", 1024); !errors.Is(err, ErrDecodeResponse) {
		t.Fatalf("malformed gzip error = %v", err)
	}
	if _, err := decodeBody([]byte("body"), "br", 1024); !errors.Is(err, ErrUnsupportedEncoding) {
		t.Fatalf("unsupported encoding error = %v", err)
	}
}

func TestResponseByteLimitAndCancellation(t *testing.T) {
	t.Run("raw response limit", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(bytes.Repeat([]byte("z"), 256))
		}))
		defer server.Close()
		cfg := networkConfig()
		cfg.Security.AllowPrivateNetwork = true
		cfg.Network.MaxResponseBytes = 32
		client, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()
		_, err = client.Get(context.Background(), server.URL)
		if !errors.Is(err, ErrResponseTooLarge) {
			t.Fatalf("raw response error = %v", err)
		}
	})

	t.Run("already cancelled context", func(t *testing.T) {
		cfg := networkConfig()
		client, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err = client.Get(ctx, "https://example.com")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled request error = %v", err)
		}
	})
}
