package gateway

import (
	"fmt"
	"sync"
	"testing"
)

func TestPendingMessageQueueFIFO(t *testing.T) {
	q := newPendingMessageQueue()
	first := q.Enqueue("one")
	second := q.Enqueue("two")
	third := q.Enqueue("three")
	if first.Accepted >= second.Accepted || second.Accepted >= third.Accepted {
		t.Fatalf("acceptance order not increasing: %d, %d, %d", first.Accepted, second.Accepted, third.Accepted)
	}
	if peek, ok := q.Peek(); !ok || peek.ID != first.ID {
		t.Fatalf("peek = (%+v, %v), want first message", peek, ok)
	}
	for _, want := range []PendingMessage{first, second, third} {
		got, ok := q.Dequeue()
		if !ok || got.ID != want.ID || got.Text != want.Text {
			t.Fatalf("dequeue = (%+v, %v), want %+v", got, ok, want)
		}
	}
}

func TestPendingMessageQueueConcurrentEnqueue(t *testing.T) {
	const count = 300
	q := newPendingMessageQueue()
	start := make(chan struct{})
	accepted := make(chan PendingMessage, count)
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			accepted <- q.Enqueue(fmt.Sprintf("message-%03d", i))
		}(i)
	}
	close(start)
	wg.Wait()
	close(accepted)

	byOrder := make([]PendingMessage, count)
	seen := make(map[string]bool, count)
	for m := range accepted {
		if m.Accepted == 0 || m.Accepted > count {
			t.Fatalf("invalid accepted order %d", m.Accepted)
		}
		if byOrder[m.Accepted-1].ID != "" {
			t.Fatalf("duplicate accepted order %d", m.Accepted)
		}
		if seen[m.ID] {
			t.Fatalf("duplicate message ID %q", m.ID)
		}
		seen[m.ID] = true
		byOrder[m.Accepted-1] = m
	}
	fifo := q.Snapshot()
	if len(fifo) != count {
		t.Fatalf("snapshot length=%d, want %d", len(fifo), count)
	}
	for i, got := range fifo {
		if got.ID != byOrder[i].ID || got.Accepted != uint64(i+1) {
			t.Fatalf("FIFO[%d]=%+v, acceptance order says %+v", i, got, byOrder[i])
		}
	}
}

func TestPendingMessageQueueIdenticalContentsHaveDistinctIDs(t *testing.T) {
	q := newPendingMessageQueue()
	a := q.Enqueue("same text")
	b := q.Enqueue("same text")
	if a.Text != b.Text || a.ID == b.ID || a.Accepted == b.Accepted {
		t.Fatalf("identical messages should remain distinct: %+v %+v", a, b)
	}
	gotA, _ := q.Dequeue()
	gotB, _ := q.Dequeue()
	if gotA.ID != a.ID || gotB.ID != b.ID {
		t.Fatalf("FIFO identity mismatch: %+v %+v", gotA, gotB)
	}
}

func TestPendingMessageQueueSnapshotIsolation(t *testing.T) {
	q := newPendingMessageQueue()
	first := q.Enqueue("original")
	snapshot := q.Snapshot()
	snapshot[0].Text = "modified"
	snapshot[0].ID = "changed"
	got, ok := q.Peek()
	if !ok || got.ID != first.ID || got.Text != "original" {
		t.Fatalf("snapshot mutation affected queue: %+v", got)
	}
	if empty := q.Snapshot(); len(empty) != 1 {
		t.Fatalf("snapshot length changed after caller mutation: %d", len(empty))
	}
}

func TestPendingMessageQueueEmptyAndClear(t *testing.T) {
	q := newPendingMessageQueue()
	if _, ok := q.Peek(); ok {
		t.Fatal("Peek on empty queue succeeded")
	}
	if _, ok := q.Dequeue(); ok {
		t.Fatal("Dequeue on empty queue succeeded")
	}
	if got := q.Snapshot(); len(got) != 0 || got != nil {
		t.Fatalf("empty snapshot=%v, want nil", got)
	}
	q.Enqueue("discard")
	q.Clear()
	if _, ok := q.Peek(); ok {
		t.Fatal("Peek succeeded after Clear")
	}
	next := q.Enqueue("next")
	if next.Accepted != 2 {
		t.Fatalf("Clear reset accepted ordering: got %d, want 2", next.Accepted)
	}
	if _, ok := q.Dequeue(); !ok {
		t.Fatal("Dequeue after enqueue following Clear failed")
	}
	if _, ok := q.Dequeue(); ok {
		t.Fatal("second Dequeue succeeded on empty queue")
	}
}
