package tui

import (
	"context"
	"encoding/json"
	"runtime"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/sessions"
)

// TestRetainedMemoryAfterBoundedAttach documents the steady-state in-use heap
// after attaching to a 50,000-record session with the bounded tail path. The
// retained heap must not scale with the transcript: only the 500-record page
// plus the model-context snapshot stay live.
func TestRetainedMemoryAfterBoundedAttach(t *testing.T) {
	g, store, id := benchGatewayWithStore(t)
	defer g.Shutdown()
	seedBenchHistory(t, store, id, 50000)

	api := client.NewGatewayAdapter(g, store)
	m, err := NewClientModel(api, id)
	if err != nil {
		t.Fatal(err)
	}
	defer m.CloseClient()
	runtime.GC()
	var s runtime.MemStats
	runtime.ReadMemStats(&s)
	t.Logf("retained heap after bounded attach to 50k-record session: HeapAlloc=%d bytes Sys=%d bytes", s.HeapAlloc, s.Sys)
	if s.HeapAlloc > 64<<20 {
		t.Fatalf("retained heap %d bytes exceeds 64MiB; attach scaled with transcript size", s.HeapAlloc)
	}
}

// TestRetainedMemoryLegacyFullHistoryForComparison documents, for contrast,
// the retained heap of the removed unbounded attach path: full History()
// materialization plus the 50,000 ChatBlocks the old chat pane retained.
func TestRetainedMemoryLegacyFullHistoryForComparison(t *testing.T) {
	g, store, id := benchGatewayWithStore(t)
	defer g.Shutdown()
	seedBenchHistory(t, store, id, 50000)

	api := client.NewGatewayAdapter(g, store)
	m := New(nil)
	// Model the pre-fix attach: snapshot messages plus every history record
	// turned into a retained chat block.
	sub, err := api.Subscribe(context.Background(), id, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	var messages []agent.Message
	for _, msg := range sub.Snapshot.Messages {
		x := agent.Message{Role: msg.Role, Content: msg.Content, ToolCallID: msg.ToolCallID}
		for _, call := range msg.ToolCalls {
			x.ToolCalls = append(x.ToolCalls, agent.ToolCall{
				ID: call.ID, Name: call.Name,
				Arguments: json.RawMessage(call.Arguments),
			})
		}
		messages = append(messages, x)
	}
	m.setSnapshot(messages)
	m.restoreClientChat(messages)
	history, err := api.History(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	p := m.panes.Panes[ChatPaneID]
	p.Blocks = nil
	p.Content = ""
	records := make([]sessions.Record, 0, len(history))
	for _, r := range history {
		records = append(records, sessions.Record{
			Type: r.Type, Content: r.Content,
		})
	}
	restoreChatRecords(p, records)
	m.restoreClientHistory(history)
	runtime.GC()
	var s runtime.MemStats
	runtime.ReadMemStats(&s)
	// Keep everything live past the GC so the measurement reflects retention.
	if len(m.panes.Panes[ChatPaneID].Blocks) != 50000 {
		t.Fatalf("legacy pane retained %d blocks, want 50000", len(m.panes.Panes[ChatPaneID].Blocks))
	}
	t.Logf("retained heap with legacy full history and blocks: HeapAlloc=%d bytes", s.HeapAlloc)
}
