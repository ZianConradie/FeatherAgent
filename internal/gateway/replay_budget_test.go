package gateway

import (
	"strings"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
)

func TestReplayByteBudget(t *testing.T) {
	var ring eventRing
	for i := uint64(1); i <= 5; i++ {
		ring.add(Event{
			Sequence: i,
			Event: agent.Event{
				Type: agent.EventTextDelta,
				Text: strings.Repeat("x", 4<<20),
			},
		}, 1024)
	}

	events := ring.all()
	if ring.bytes > replayByteBudget {
		t.Fatal("replay exceeded byte budget")
	}
	if len(events) != 3 {
		t.Fatalf("expected 3 retained events, got %d", len(events))
	}
	for i, event := range events {
		if event.Sequence != uint64(i+3) {
			t.Fatal("replay ordering corrupted")
		}
	}
	if !ring.missed(1, 5) || ring.missed(2, 5) {
		t.Fatal("incorrect recovery boundary")
	}
}

func TestReplayOversizedEventRequiresRecovery(t *testing.T) {
	var ring eventRing
	ring.add(Event{Sequence: 1}, 1024)
	ring.add(Event{
		Sequence: 2,
		Event: agent.Event{
			Text: strings.Repeat("x", replayByteBudget),
		},
	}, 1024)

	if len(ring.all()) != 0 || ring.bytes != 0 {
		t.Fatal("oversized event retained")
	}
	if !ring.missed(1, 2) {
		t.Fatal("missing recovery requirement")
	}

	ring.add(Event{Sequence: 3}, 1024)
	if !ring.missed(1, 3) || ring.missed(2, 3) {
		t.Fatal("incorrect recovery after oversized event")
	}
}

func TestReplayCountBudget(t *testing.T) {
	var ring eventRing
	for i := uint64(1); i <= 10; i++ {
		ring.add(Event{Sequence: i}, 3)
	}

	events := ring.all()
	if len(events) != 3 ||
		events[0].Sequence != 8 ||
		events[2].Sequence != 10 {
		t.Fatal("event count limit or ordering violated")
	}
}
