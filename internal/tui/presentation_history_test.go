package tui

import (
	"context"
	"reflect"
	"testing"

	"github.com/featheragent/featheragent/internal/client"
)

func TestPresentationReconnectRestoresBoundedHistory(t *testing.T) {
	m, api, g, id := clientModelFixture(t)
	defer g.Shutdown()
	defer m.CloseClient()

	rt, err := g.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	seedClientHistory(t, rt.Store, id, 1200)

	sub, err := client.SubscribePresentation(context.Background(), api, id, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	m.applyClientSnapshot(sub.Snapshot)

	if m.clientHistoryTotal < 1200 {
		t.Fatal("history total lost during reconnect")
	}
	if m.clientHistoryOffset != m.clientHistoryTotal-clientHistoryPageSize {
		t.Fatal("reconnect did not restore newest history page")
	}

	p := m.panes.Panes[ChatPaneID]
	if len(p.Blocks) < clientHistoryPageSize {
		t.Fatal("reconnect lost paginated conversation history")
	}

	before := append([]ChatBlock(nil), p.Blocks...)
	offset := m.clientHistoryOffset
	sequence := m.lastSequence

	refresh := sub.Snapshot
	refresh.Sequence = sequence + 1
	m.Update(clientRefreshMsg{snapshot: refresh})

	if !reflect.DeepEqual(before, p.Blocks) {
		t.Fatal("ordinary snapshot refresh replaced chat history")
	}
	if m.clientHistoryOffset != offset {
		t.Fatal("snapshot refresh changed pagination")
	}
	if m.lastSequence != sequence {
		t.Fatal("snapshot refresh advanced live event cursor")
	}
}
