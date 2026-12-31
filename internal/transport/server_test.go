package transport

import (
	"context"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
)

func TestOriginValidation(t *testing.T) {
	_, n, _, _, _ := fixture(t)
	s, e := NewServer(n, "01234567890123456789012345678901")
	if e != nil {
		t.Fatal(e)
	}
	r := httptest.NewRequest("GET", "http://127.0.0.1/v1/events", nil)
	r.Header.Set("Origin", "https://attacker.invalid")
	if s.upgrader.CheckOrigin(r) {
		t.Fatal("cross origin allowed")
	}
	r.Header.Set("Origin", "http://127.0.0.1")
	if !s.upgrader.CheckOrigin(r) {
		t.Fatal("same origin rejected")
	}
}

func TestServerCompletedOperationRetentionReattachAndExpiry(t *testing.T) {
	srv, n, _, id, _ := fixture(t)
	type completed struct {
		id        string
		op        *operation
		retention time.Duration
	}
	completedOps := make(chan completed, 1)
	srv.expireOperation = func(id string, o *operation, retention time.Duration) <-chan struct{} {
		completedOps <- completed{id: id, op: o, retention: retention}
		return make(chan struct{})
	}
	if _, err := n.Start(context.Background(), id, "retained reply"); err != nil {
		t.Fatal(err)
	}
	opid := strconv.FormatUint(n.seq.Load(), 10)
	t.Cleanup(func() { operations.Delete(opid) })

	var c completed
	select {
	case c = <-completedOps:
	case <-time.After(3 * time.Second):
		t.Fatal("operation did not complete and register expiry")
	}
	if c.id != opid {
		t.Fatalf("completed operation id = %q, want %q", c.id, opid)
	}
	if c.retention != completedOperationRetention {
		t.Fatalf("completed operation retention = %v, want %v", c.retention, completedOperationRetention)
	}
	if stored, ok := operations.Load(opid); !ok || stored != c.op {
		t.Fatal("completed operation was not retained")
	}
	c.op.mu.Lock()
	retainedEvents := len(c.op.events)
	retainedResult := c.op.result
	c.op.mu.Unlock()
	if retainedEvents == 0 {
		t.Fatal("completed operation retained no events")
	}
	if retainedResult.Text != "network reply" {
		t.Fatalf("completed operation result = %+v", retainedResult)
	}

	// Reattach within the retention window and recover the completed result.
	conn, _, err := n.dialOperation(opid, 0)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	seenResult := false
	for {
		var f response
		if err := conn.ReadJSON(&f); err != nil {
			conn.Close()
			t.Fatalf("reattached operation watch failed: %v", err)
		}
		if f.ID == "operation_result" {
			seenResult = true
			break
		}
	}
	_ = conn.Close()
	if !seenResult {
		t.Fatal("reattached watch did not recover the completed result")
	}

	// Deterministically expire the retained operation and verify its payload is released.
	expired := expireOperationAfter(opid, c.op, 0)
	select {
	case <-expired:
	case <-time.After(time.Second):
		t.Fatal("completed operation expiry did not run")
	}
	if _, ok := operations.Load(opid); ok {
		t.Fatal("expired completed operation was still retained")
	}
	c.op.mu.Lock()
	events, result, cancel := c.op.events, c.op.result, c.op.cancel
	c.op.mu.Unlock()
	if events != nil || result != (agent.Result{}) || cancel != nil {
		t.Fatalf("expired operation retained payload: events=%d result=%+v", len(events), result)
	}

	gone, _, err := n.dialOperation(opid, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer gone.Close()
	_ = gone.SetReadDeadline(time.Now().Add(3 * time.Second))
	var frame response
	if err := gone.ReadJSON(&frame); err != nil || frame.ID != "error" || frame.Error == nil || frame.Error.Code != "not_found" {
		t.Fatalf("watch after expiry = %+v, %v", frame, err)
	}
}

func TestCompletedOperationExpiryReleasesOnlyMatchingEntry(t *testing.T) {
	oldID := t.Name() + "-expired"
	old := &operation{}
	operations.Store(oldID, old)
	t.Cleanup(func() { operations.Delete(oldID) })
	expired := expireOperationAfter(oldID, old, 10*time.Millisecond)
	select {
	case <-expired:
	case <-time.After(time.Second):
		t.Fatal("operation expiry did not run")
	}
	if _, ok := operations.Load(oldID); ok {
		t.Fatal("expired completed operation was retained")
	}

	reusedID := t.Name() + "-reused"
	stale := &operation{}
	replacement := &operation{}
	operations.Store(reusedID, stale)
	t.Cleanup(func() { operations.Delete(reusedID) })
	expired = expireOperationAfter(reusedID, stale, 10*time.Millisecond)
	operations.Store(reusedID, replacement)
	select {
	case <-expired:
	case <-time.After(time.Second):
		t.Fatal("stale operation expiry did not run")
	}
	got, ok := operations.Load(reusedID)
	if !ok || got != replacement {
		t.Fatal("stale operation expiry removed the replacement entry")
	}
}
