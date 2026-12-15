package sessions

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestRecordSizeBoundary(t *testing.T) {
	s := NewStore(t.TempDir())
	m, err := s.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	r := Record{
		ID:      "r-boundary",
		Type:    "user_message",
		At:      time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		Content: "x",
	}

	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}

	r.Content = strings.Repeat("x", MaxRecordBytes-len(data))

	if err := s.Append(m.ID, r); err != nil {
		t.Fatalf("exact-limit record rejected: %v", err)
	}

	r.Content += "x"
	if err := s.Append(m.ID, r); err == nil {
		t.Fatal("oversized record accepted")
	}

	page, err := s.LoadPage(m.ID, 0, 10)
	if err != nil {
		t.Fatal(err)
	}

	if page.Total != 1 || len(page.Records) != 1 {
		t.Fatal("transcript corrupted after rejected append")
	}

	if page.Records[0].Content != r.Content[:len(r.Content)-1] {
		t.Fatal("stored content differs from original")
	}
}
