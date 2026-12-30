package transport

import (
	"net/http/httptest"
	"testing"
	"time"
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
