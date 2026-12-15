package transport

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/sessions"
)

func TestHistoryPageLargeRecords(t *testing.T) {
	srv, n, _, id, _ := fixture(t)
	store := srv.API.(*client.GatewayAdapter).Store

	content := strings.Repeat("x", 9<<20)
	for i := 0; i < 2; i++ {
		if err := store.Append(id, sessions.Record{
			Type:    "assistant_delta",
			Content: content,
		}); err != nil {
			t.Fatal(err)
		}
	}

	page, err := n.HistoryPage(context.Background(), id, 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Records) != 1 || !page.HasMore || page.Total != 2 {
		t.Fatal("expected a byte-bounded partial page")
	}
	if page.Records[0].Content != content {
		t.Fatal("record content changed")
	}
}

func TestHistoryPageMaximumRecord(t *testing.T) {
	srv, n, _, id, _ := fixture(t)
	store := srv.API.(*client.GatewayAdapter).Store

	r := sessions.Record{
		ID:      "r-boundary",
		Type:    "assistant_delta",
		At:      time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		Content: "x",
	}

	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	r.Content = strings.Repeat("x", sessions.MaxRecordBytes-len(data))

	if err := store.Append(id, r); err != nil {
		t.Fatal(err)
	}

	page, err := n.HistoryPage(context.Background(), id, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Records) != 1 || page.Records[0].Content != r.Content {
		t.Fatal("maximum-size record was not recovered intact")
	}

	page, err = n.HistoryPageBefore(context.Background(), id, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if page.Offset != 0 || len(page.Records) != 1 || page.Records[0].Content != r.Content {
		t.Fatal("backward recovery lost record content")
	}
}

func TestHistoryPageBackwardLargeRecords(t *testing.T) {
	srv, n, _, id, _ := fixture(t)
	store := srv.API.(*client.GatewayAdapter).Store

	for _, value := range []string{"x", "y"} {
		if err := store.Append(id, sessions.Record{
			Type:    "assistant_delta",
			Content: strings.Repeat(value, 9<<20),
		}); err != nil {
			t.Fatal(err)
		}
	}

	end := 2
	for _, value := range []string{"y", "x"} {
		page, err := n.HistoryPageBefore(context.Background(), id, end, 2)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Records) != 1 || page.Offset != end-1 || page.Total != 2 {
			t.Fatal("backward pagination skipped records")
		}
		if page.Records[0].Content != strings.Repeat(value, 9<<20) {
			t.Fatal("incorrect record content")
		}
		end = page.Offset
	}
	if end != 0 {
		t.Fatal("did not reach transcript beginning")
	}
}

func TestHistoryChunkRedaction(t *testing.T) {
	srv, n, _, id, _ := fixture(t)
	store := srv.API.(*client.GatewayAdapter).Store

	if err := store.Append(id, sessions.Record{
		Type:    "assistant_delta",
		Content: "Authorization: Bearer test-secret-value",
	}); err != nil {
		t.Fatal(err)
	}

	page, err := n.readHistoryRecord(context.Background(), id, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Records) != 1 {
		t.Fatal("missing recovered record")
	}
	content := page.Records[0].Content
	if strings.Contains(content, "test-secret-value") ||
		!strings.Contains(content, "[REDACTED]") {
		t.Fatal("chunk recovery failed to redact credentials")
	}
}
