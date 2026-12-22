package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/sessions"
)

// seedClientHistory writes n raw records to the session JSONL so a large
// transcript exists without going through the gateway turn machinery.
func seedClientHistory(t *testing.T, store *sessions.Store, id string, n int) {
	t.Helper()
	// This fixture is written before attachment. Avoid Append's full recovery
	// scan and fsync for each record when the test only exercises history reads.
	f, err := os.OpenFile(filepath.Join(store.Root, id, "events.jsonl"), os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	for i := 0; i < n; i++ {
		record := sessions.Record{ID: fmt.Sprintf("r-fixture-%d", i), Type: "user_message",
			At: time.Unix(int64(i+1), 0).UTC(), Content: "message-" + itoa(i)}
		if err := enc.Encode(record); err != nil {
			t.Fatal(err)
		}
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	digits := ""
	for i > 0 {
		digits = string(rune('0'+i%10)) + digits
		i /= 10
	}
	return digits
}

// pagedCallCountingAPI counts HistoryPage calls and rejects the legacy
// unbounded History call so any regression to full materialization fails the
// test instead of silently passing.
type pagedCallCountingAPI struct {
	client.API
	historyCalls    int
	historyPageCall [][2]int
}

func (a *pagedCallCountingAPI) History(ctx context.Context, id string) ([]client.HistoryRecord, error) {
	a.historyCalls++
	return a.API.History(ctx, id)
}

func (a *pagedCallCountingAPI) HistoryPage(ctx context.Context, id string, offset, limit int) (client.HistoryPage, error) {
	a.historyPageCall = append(a.historyPageCall, [2]int{offset, limit})
	return a.API.(client.PagedHistoryAPI).HistoryPage(ctx, id, offset, limit)
}

// TestAttachClientSessionLoadsBoundedTail verifies that attaching to a session
// with a transcript far beyond the page size restores only the bounded tail
// through HistoryPage and never calls the unbounded History API.
func TestAttachClientSessionLoadsBoundedTail(t *testing.T) {
	m, api, g, id := clientModelFixture(t)
	defer func() {
		if m.attachment != nil {
			m.attachment.Close()
		}
		_ = g.Shutdown()
	}()

	rt, err := g.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	seedClientHistory(t, rt.Store, id, 1200)

	counting := &pagedCallCountingAPI{API: api}
	m.executionAPI = counting

	if err := m.attachClientSession(); err != nil {
		t.Fatal(err)
	}

	if counting.historyCalls != 0 {
		t.Fatalf("unbounded History called %d times during attach", counting.historyCalls)
	}
	if len(counting.historyPageCall) == 0 {
		t.Fatal("attach never used the paged history API")
	}
	for _, call := range counting.historyPageCall {
		if call[1] > clientHistoryPageSize {
			t.Fatalf("history page limit %d exceeds page size %d", call[1], clientHistoryPageSize)
		}
	}

	p := m.panes.Panes[ChatPaneID]
	if len(p.Blocks) == 0 {
		t.Fatal("bounded tail restored no chat blocks")
	}
	// The newest restored message must be present…
	newest := p.Blocks[len(p.Blocks)-1]
	if !strings.Contains(newest.Content, "message-1199") {
		t.Fatalf("newest record missing from tail: %+v", newest)
	}
	// …and the oldest restored record must be the page boundary, not the very
	// first record of the session.
	first := p.Blocks[0]
	if strings.Contains(first.Content, "message-0") {
		t.Fatal("attach materialized the full transcript instead of the bounded tail")
	}
	if m.clientHistoryOffset != 1200-clientHistoryPageSize {
		t.Fatalf("history offset = %d, want %d", m.clientHistoryOffset, 1200-clientHistoryPageSize)
	}
	if m.clientHistoryTotal != 1200 {
		t.Fatalf("history total = %d, want 1200", m.clientHistoryTotal)
	}
}

// TestLoadOlderClientHistoryPagesBackwardWithoutFullMaterialization verifies
// the backward paging path: scrolling to the top of the chat loads the next
// older bounded page, preserving chronological order and never fetching more
// than one page at a time.
func TestLoadOlderClientHistoryPagesBackwardWithoutFullMaterialization(t *testing.T) {
	m, api, g, id := clientModelFixture(t)
	defer func() {
		if m.attachment != nil {
			m.attachment.Close()
		}
		_ = g.Shutdown()
	}()

	rt, err := g.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	seedClientHistory(t, rt.Store, id, 1200)

	counting := &pagedCallCountingAPI{API: api}
	m.executionAPI = counting

	if err := m.attachClientSession(); err != nil {
		t.Fatal(err)
	}
	callsBefore := len(counting.historyPageCall)
	if callsBefore == 0 {
		t.Fatal("attach never used the paged history API")
	}

	cmd := m.loadOlderClientHistory()
	if cmd == nil {
		t.Fatal("no backward page command issued with older records available")
	}
	msg := cmd()
	older, ok := msg.(clientOlderHistoryMsg)
	if !ok {
		t.Fatalf("unexpected message type %T", msg)
	}
	if older.err != nil {
		t.Fatal(older.err)
	}
	if len(older.records) != clientHistoryPageSize {
		t.Fatalf("backward page returned %d records, want %d", len(older.records), clientHistoryPageSize)
	}
	if older.offset != 1200-2*clientHistoryPageSize {
		t.Fatalf("backward page offset = %d, want %d", older.offset, 1200-2*clientHistoryPageSize)
	}
	if !strings.Contains(older.records[0].Content, "message-"+itoa(1200-2*clientHistoryPageSize)) {
		t.Fatalf("backward page starts at %q, want the record at the offset", older.records[0].Content)
	}

	blocksBefore := len(m.panes.Panes[ChatPaneID].Blocks)
	m.applyClientOlderHistory(older)
	blocksAfter := len(m.panes.Panes[ChatPaneID].Blocks)
	if blocksAfter <= blocksBefore {
		t.Fatalf("older page did not prepend blocks: before=%d after=%d", blocksBefore, blocksAfter)
	}
	p := m.panes.Panes[ChatPaneID]
	if !strings.Contains(p.Blocks[0].Content, "message-"+itoa(1200-2*clientHistoryPageSize)) {
		t.Fatalf("oldest block after paging = %q", p.Blocks[0].Content)
	}
	if !strings.Contains(p.Blocks[len(p.Blocks)-1].Content, "message-1199") {
		t.Fatalf("newest block lost after paging: %q", p.Blocks[len(p.Blocks)-1].Content)
	}
	if m.clientHistoryOffset != older.offset {
		t.Fatalf("offset not advanced: %d != %d", m.clientHistoryOffset, older.offset)
	}

	// A second load while a request is already in flight must be refused.
	m.clientHistoryBusy = true
	if m.loadOlderClientHistory() != nil {
		t.Fatal("concurrent backward page requests allowed")
	}
	m.clientHistoryBusy = false
}

// TestLoadOlderClientHistoryRejectsStalePages verifies the generation and
// session guards: a page fetched for a previous attachment must never be
// applied to the current chat.
func TestLoadOlderClientHistoryRejectsStalePages(t *testing.T) {
	m, api, g, id := clientModelFixture(t)
	defer func() {
		if m.attachment != nil {
			m.attachment.Close()
		}
		_ = g.Shutdown()
	}()

	rt, err := g.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	seedClientHistory(t, rt.Store, id, 1200)

	counting := &pagedCallCountingAPI{API: api}
	m.executionAPI = counting

	if err := m.attachClientSession(); err != nil {
		t.Fatal(err)
	}

	cmd := m.loadOlderClientHistory()
	if cmd == nil {
		t.Fatal("no backward page command issued")
	}
	msg := cmd()
	older, _ := msg.(clientOlderHistoryMsg)
	blocksBefore := len(m.panes.Panes[ChatPaneID].Blocks)

	// Simulate a session switch arriving while the page was in flight.
	m.executionSession = "different-session"
	m.clientHistoryGen++
	m.applyClientOlderHistory(older)
	if len(m.panes.Panes[ChatPaneID].Blocks) != blocksBefore {
		t.Fatal("stale page applied after session switch")
	}
}

// TestScrollTopTriggersOlderHistoryLoad verifies the keyboard path: scrolling
// the chat pane to the top issues exactly one backward page request.
func TestScrollTopTriggersOlderHistoryLoad(t *testing.T) {
	m, api, g, id := clientModelFixture(t)
	defer func() {
		if m.attachment != nil {
			m.attachment.Close()
		}
		_ = g.Shutdown()
	}()

	rt, err := g.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	seedClientHistory(t, rt.Store, id, 1200)

	counting := &pagedCallCountingAPI{API: api}
	m.executionAPI = counting

	if err := m.attachClientSession(); err != nil {
		t.Fatal(err)
	}

	p := m.panes.Panes[ChatPaneID]
	cmd := m.scrollPane(p, -1)
	if cmd == nil {
		t.Fatal("scrolling to the top did not issue a backward page request")
	}
	cmd()
}
