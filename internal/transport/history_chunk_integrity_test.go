package transport

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHistoryChunkChecksumMismatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		write(w, 200, response{
			Version: Version,
			Result: historyChunk{
				Data:         []byte("corrupted"),
				Size:         len("corrupted"),
				TotalRecords: 1,
				Digest:       fmt.Sprintf("%x", sha256.Sum256([]byte("original"))),
			},
		})
	}))
	defer srv.Close()

	n := NewNetworkClient(srv.URL, strings.Repeat("x", 32))
	_, err := n.readHistoryRecord(context.Background(), "test", 0)
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("expected checksum mismatch, got %v", err)
	}
}

func TestHistoryChunkCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancel()
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)

	n := NewNetworkClient(srv.URL, strings.Repeat("x", 32))
	_, err := n.readHistoryRecord(ctx, "test", 0)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}
