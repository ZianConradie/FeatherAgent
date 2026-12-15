package desktop

import (
	"context"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/transport"
	"github.com/featheragent/featheragent/internal/usage"
)

// seedLargeHistory writes n records directly into a session transcript so the
// desktop backend can be exercised against a bounded-page search path without
// materializing the full history in memory.
func seedLargeHistory(t *testing.T, store *sessions.Store, id string, n int, markerEvery int, marker string) string {
	t.Helper()
	f, err := os.Create(filepath.Join(store.Root, id, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	target := ""
	for i := 0; i < n; i++ {
		content := fmt.Sprintf("message-%d", i)
		if markerEvery > 0 && i%markerEvery == 0 {
			content = fmt.Sprintf("%s at %d", marker, i)
		}
		if i == n/2 {
			target = fmt.Sprintf("r-%d", i)
			content = fmt.Sprintf("needle record %d", i)
		}
		fmt.Fprintf(f, `{"id":"r-%d","type":"user_message","content":%q}`+"\n", i, content)
	}
	return target
}

func TestSearchAllScopesReturnsMatchesWithoutFullHistory(t *testing.T) {
	b := NewBackendWithAPI(nil)
	root, work := t.TempDir(), t.TempDir()
	b.store = sessions.NewStore(root)
	metadata, err := b.store.Create(work)
	if err != nil {
		t.Fatal(err)
	}
	seedLargeHistory(t, b.store, metadata.ID, 1200, 0, "")
	other, err := b.store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target := seedLargeHistory(t, b.store, other.ID, 300, 0, "needle record")
	if _, err = b.SearchAllScopes("", 10); err == nil {
		t.Fatal("empty query must be rejected")
	}
	matches, err := b.SearchAllScopes("needle record", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) == 0 {
		t.Fatal("expected matches")
	}
	for _, m := range matches {
		if m.RecordID == "" || m.Snippet == "" {
			t.Fatalf("unexpected match %+v", m)
		}
	}
	if matches[0].RecordID != target {
		t.Fatalf("first match %q, want %q", matches[0].RecordID, target)
	}
}

func TestHistoryAroundRecordReturnsBoundedCenteredPage(t *testing.T) {
	b := NewBackendWithAPI(nil)
	root, work := t.TempDir(), t.TempDir()
	b.store = sessions.NewStore(root)
	metadata, err := b.store.Create(work)
	if err != nil {
		t.Fatal(err)
	}
	target := seedLargeHistory(t, b.store, metadata.ID, 20000, 0, "")
	page, err := b.HistoryAroundRecord(metadata.ID, target, 8)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Records) != 17 {
		t.Fatalf("window records = %d, want 17 (2*8+1)", len(page.Records))
	}
	if page.Total != 20000 {
		t.Fatalf("total = %d", page.Total)
	}
	centerFound := false
	for i, r := range page.Records {
		if r.ID == target {
			if i != 8 {
				t.Fatalf("match centered at %d, want 8", i)
			}
			centerFound = true
		}
	}
	if !centerFound {
		t.Fatalf("record %s missing from page %+v", target, page)
	}
	if page.Offset != 10000-8 {
		t.Fatalf("offset = %d", page.Offset)
	}
	if page.Records[0].Content != "message-9992" {
		t.Fatalf("first record = %q", page.Records[0].Content)
	}
}

func TestHistoryAroundRecordErrorsOnMissingArgumentsAndRecord(t *testing.T) {
	b := NewBackendWithAPI(nil)
	b.store = sessions.NewStore(t.TempDir())
	metadata, err := b.store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.HistoryAroundRecord("", "r-1", 8); err == nil {
		t.Fatal("missing session id must error")
	}
	if _, err = b.HistoryAroundRecord(metadata.ID, "", 8); err == nil {
		t.Fatal("missing record id must error")
	}
	if _, err = b.HistoryAroundRecord(metadata.ID, "missing-record", 8); err == nil {
		t.Fatal("missing record must error")
	}
	empty := NewBackendWithAPI(nil)
	if _, err = empty.HistoryAroundRecord(metadata.ID, "r-1", 8); err == nil {
		t.Fatal("missing store must error")
	}
}

func TestSearchTranscriptCurrentScopeUsesActiveSession(t *testing.T) {
	b := NewBackendWithAPI(nil)
	root := t.TempDir()
	b.store = sessions.NewStore(root)
	metadata, err := b.store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	seedLargeHistory(t, b.store, metadata.ID, 50, 7, "needle")
	if err = b.store.Append(metadata.ID, sessions.Record{Type: "assistant_delta", Content: "needle answer"}); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	b.active = metadata.ID
	b.mu.Unlock()
	matches, err := b.SearchTranscript(context.Background(), client.SearchOptions{Query: "needle", Scope: "current", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) == 0 {
		t.Fatal("expected matches in current session")
	}
	for _, m := range matches {
		if m.SessionID != metadata.ID {
			t.Fatalf("match leaked outside session: %+v", m)
		}
	}
}

// TestOpenSessionReturnsNewestTailAndOlderPagesReachable verifies the desktop
// OpenSession state carries only the newest bounded transcript window, that
// the window offset lets the GUI page backwards to older records, and that
// repeated backward paging reaches the very first record without ever
// materializing the full transcript in one response.
func TestOpenSessionReturnsNewestTailAndOlderPagesReachable(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "config"))
	store := sessions.NewStore(filepath.Join(root, "sessions"))
	gw, err := gateway.New(gateway.Options{Store: store, UsageStore: usage.NewStore(filepath.Join(root, "usage"))})
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Shutdown()

	metadata, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	seedLargeHistory(t, store, metadata.ID, 1200, 0, "")

	srv, err := transport.NewServer(client.NewGatewayAdapter(gw, store), strings.Repeat("x", 64))
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewUnstartedServer(srv.Handler())
	hs.Listener = ln
	hs.Start()
	defer hs.Close()

	b := NewBackendWithAPI(transport.NewNetworkClient(hs.URL, strings.Repeat("x", 64)))
	defer b.Close()

	state, err := b.OpenSession(metadata.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.History) != 500 {
		t.Fatalf("OpenSession restored %d records, want the bounded 500-record tail", len(state.History))
	}
	if state.HistoryPage.Offset != 700 {
		t.Fatalf("tail window offset = %d, want 700", state.HistoryPage.Offset)
	}
	if state.HistoryPage.Total != 1200 {
		t.Fatalf("tail window total = %d, want 1200", state.HistoryPage.Total)
	}
	if !strings.Contains(state.History[0].Content, "message-700") {
		t.Fatalf("tail window starts at %q, want message-700", state.History[0].Content)
	}
	if !strings.Contains(state.History[len(state.History)-1].Content, "message-1199") {
		t.Fatalf("tail window ends at %q, want message-1199", state.History[len(state.History)-1].Content)
	}

	// Backward paging from the tail must reach the oldest records.
	older, err := b.HistoryPage(200, 500)
	if err != nil {
		t.Fatal(err)
	}
	if len(older.Records) != 500 || older.Offset != 200 {
		t.Fatalf("backward page = %+v", older)
	}
	if !strings.Contains(older.Records[0].Content, "message-200") {
		t.Fatalf("backward page starts at %q, want message-200", older.Records[0].Content)
	}
	oldest, err := b.HistoryPage(0, 500)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(oldest.Records[0].Content, "message-0") {
		t.Fatalf("oldest page starts at %q", oldest.Records[0].Content)
	}
}
