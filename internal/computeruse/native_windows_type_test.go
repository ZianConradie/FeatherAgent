//go:build windows

package computeruse

import (
	"errors"
	"reflect"
	"testing"

	"github.com/lxn/win"
)

func TestSendUnicodeTextEmitsUnitsInOrderAndPacesBetweenThem(t *testing.T) {
	var got []uint16
	waits := 0
	err := sendUnicodeText("FeatherAgent Computer Use works!", func() error { return nil }, func(unit uint16) error {
		got = append(got, unit)
		return nil
	}, func() error {
		waits++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len("FeatherAgent Computer Use works!") {
		t.Fatalf("got %d units", len(got))
	}
	if waits != len(got)-1 {
		t.Fatalf("waits=%d, want %d", waits, len(got)-1)
	}
	for _, unit := range got {
		if unit == 0 || unit > 0x7f {
			t.Fatalf("unexpected ASCII unit %#x", unit)
		}
	}
}

func TestSendUnicodeTextHandlesUnicodeAndSurrogates(t *testing.T) {
	var units []uint16
	if err := sendUnicodeText(string([]rune{0x00e9, 0x1f600}), func() error { return nil }, func(unit uint16) error {
		units = append(units, unit)
		return nil
	}, nil); err != nil {
		t.Fatal(err)
	}
	want := []uint16{0x00e9, 0xd83d, 0xde00}
	if !reflect.DeepEqual(units, want) {
		t.Fatalf("units %x; want %x", units, want)
	}
}

func TestUnicodeKeyPairSetsCompleteUnicodeFlags(t *testing.T) {
	newline := unicodeKeyPair('\n')
	if newline[0].Ki.WVk != 0x0D || newline[0].Ki.DwFlags != 0 || newline[1].Ki.DwFlags != winKeyUp {
		t.Fatalf("invalid newline pair: %#v", newline)
	}
	pair := unicodeKeyPair(0x0041)
	if pair[0].Type != win.INPUT_KEYBOARD || pair[1].Type != win.INPUT_KEYBOARD {
		t.Fatalf("pair types: %#v", pair)
	}
	if pair[0].Ki.WVk != 0 || pair[0].Ki.WScan != 0x0041 || pair[0].Ki.DwFlags != winUnicode {
		t.Fatalf("key down: %#v", pair[0])
	}
	if pair[1].Ki.WVk != 0 || pair[1].Ki.WScan != 0x0041 || pair[1].Ki.DwFlags != winUnicode|winKeyUp {
		t.Fatalf("key up: %#v", pair[1])
	}
}

func TestSendUnicodeTextStopsAfterSendFailure(t *testing.T) {
	wantErr := errors.New("SendInput failed")
	calls := 0
	err := sendUnicodeText("xy", func() error { return nil }, func(uint16) error {
		calls++
		return wantErr
	}, func() error { t.Fatal("wait called after send failure"); return nil })
	if err != wantErr || calls != 1 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestSendUnicodeTextStopsAfterWaitCancellation(t *testing.T) {
	wantErr := errors.New("canceled")
	calls := 0
	waits := 0
	err := sendUnicodeText("xy", func() error { return nil }, func(uint16) error {
		calls++
		return nil
	}, func() error {
		waits++
		return wantErr
	})
	if err != wantErr || calls != 1 || waits != 1 {
		t.Fatalf("err=%v calls=%d waits=%d", err, calls, waits)
	}
}

func TestSendUnicodeTextChecksCancellationBeforeEachUnit(t *testing.T) {
	wantErr := errors.New("canceled")
	calls := 0
	err := sendUnicodeText("xy", func() error { return wantErr }, func(uint16) error {
		calls++
		return nil
	}, nil)
	if err != wantErr || calls != 0 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}
