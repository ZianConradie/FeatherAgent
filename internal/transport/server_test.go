package transport

import (
	"net/http/httptest"
	"testing"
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
