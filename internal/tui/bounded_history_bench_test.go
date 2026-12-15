package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/usage"
)

// seedBenchHistory writes n raw records directly into the session JSONL so a
// realistic transcript exists without executing turns.
func seedBenchHistory(tb testing.TB, store *sessions.Store, id string, n int) {
	tb.Helper()
	f, err := os.Create(filepath.Join(store.Root, id, "events.jsonl"))
	if err != nil {
		tb.Fatal(err)
	}
	defer f.Close()
	for i := 0; i < n; i++ {
		fmt.Fprintf(f, `{"id":"r-%d","type":"user_message","content":"message-%d"}`+"\n", i, i)
	}
}

func benchGatewayWithStore(tb testing.TB) (*gateway.Gateway, *sessions.Store, string) {
	tb.Helper()
	root := tb.TempDir()
	store := sessions.NewStore(filepath.Join(root, "sessions"))
	g, err := gateway.New(gateway.Options{Store: store, UsageStore: usage.NewStore(filepath.Join(root, "usage.jsonl"))})
	if err != nil {
		tb.Fatal(err)
	}
	rt, err := g.Create(context.Background(), root)
	if err != nil {
		_ = g.Shutdown()
		tb.Fatal(err)
	}
	return g, store, rt.Session.ID
}

// BenchmarkAttachClientSession50k measures attaching a TUI client to a session
// with a 50,000-record transcript. The bounded tail must make this O(page size)
// in records, not O(transcript).
func BenchmarkAttachClientSession50k(b *testing.B) {
	g, store, id := benchGatewayWithStore(b)
	defer g.Shutdown()
	seedBenchHistory(b, store, id, 50000)

	api := client.NewGatewayAdapter(g, store)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m, err := NewClientModel(api, id)
		if err != nil {
			b.Fatal(err)
		}
		if len(m.panes.Panes[ChatPaneID].Blocks) == 0 {
			b.Fatal("no chat blocks restored")
		}
		m.CloseClient()
	}
}

// BenchmarkLoadOlderClientHistory50k measures one backward page over a
// 50,000-record transcript, including prepending to the chat pane.
func BenchmarkLoadOlderClientHistory50k(b *testing.B) {
	g, store, id := benchGatewayWithStore(b)
	defer g.Shutdown()
	seedBenchHistory(b, store, id, 50000)

	api := client.NewGatewayAdapter(g, store)
	m, err := NewClientModel(api, id)
	if err != nil {
		b.Fatal(err)
	}
	defer m.CloseClient()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m.clientHistoryGen++
		cmd := m.loadOlderClientHistory()
		if cmd == nil {
			b.Fatal("no backward page issued")
		}
		msg := cmd()
		if older, ok := msg.(clientOlderHistoryMsg); ok && older.err == nil {
			m.applyClientOlderHistory(older)
		}
	}
}

// BenchmarkChatAttachLegacyFullHistory50k documents the cost of the removed
// unbounded History() path for comparison: it materializes all 50,000 records
// (decoded redacted records) in one call.
func BenchmarkChatAttachLegacyFullHistory50k(b *testing.B) {
	g, store, id := benchGatewayWithStore(b)
	defer g.Shutdown()
	seedBenchHistory(b, store, id, 50000)

	api := client.NewGatewayAdapter(g, store)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := api.History(context.Background(), id)
		if err != nil {
			b.Fatal(err)
		}
	}
}
