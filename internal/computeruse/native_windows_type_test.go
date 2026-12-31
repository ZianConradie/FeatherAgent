//go:build windows

package computeruse

import (
	"errors"
	"reflect"
	"testing"
)

func TestSendUnicodeTextEmitsCompletePairs(t *testing.T) {
	var got [][3]uint16
	err := sendUnicodeText("FeatherAgent Computer Use works!", func() error { return nil }, func(vk, scan uint16, flags uint32) error {
		got = append(got, [3]uint16{vk, scan, uint16(flags)})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2*len("FeatherAgent Computer Use works!") {
		t.Fatalf("got %d events", len(got))
	}
	for i := 0; i < len(got); i += 2 {
		if got[i][0] != 0 || got[i][2] != uint16(winUnicode) || got[i+1][1] != got[i][1] || got[i+1][2] != uint16(winUnicode|winKeyUp) {
			t.Fatalf("invalid pair at %d: %v %v", i, got[i], got[i+1])
		}
	}
}

func TestSendUnicodeTextHandlesUnicodeAndSurrogates(t *testing.T) {
	var scans []uint16
	if err := sendUnicodeText(string([]rune{0x00e9, 0x1f600}), func() error { return nil }, func(_, scan uint16, _ uint32) error { scans = append(scans, scan); return nil }); err != nil {
		t.Fatal(err)
	}
	want := []uint16{0x00e9, 0x00e9, 0xd83d, 0xd83d, 0xde00, 0xde00}
	if !reflect.DeepEqual(scans, want) {
		t.Fatalf("scans %x; want %x", scans, want)
	}
}

func TestSendUnicodeTextStopsAfterSendFailure(t *testing.T) {
	wantErr := errors.New("SendInput failed")
	calls := 0
	err := sendUnicodeText("x", func() error { return nil }, func(_, _ uint16, _ uint32) error { calls++; return wantErr })
	if err != wantErr || calls != 1 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}
