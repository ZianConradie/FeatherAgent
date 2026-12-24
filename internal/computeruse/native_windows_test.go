//go:build windows

package computeruse

import "testing"

func TestWindowsKeyMappings(t *testing.T) {
	for name, want := range map[string]uint16{"SUPER": 0x5b, "META": 0x5b, "CTRL": 0x11, "ALT": 0x12, "right-control": 0xa3, "A": 0x41, "7": 0x37, "MINUS": 0xbd, "BRACKETLEFT": 0xdb, "F12": 0x7b, "Arrow_Left": 0x25, "INSERT": 0x2d} {
		got, ok := winKey(name)
		if !ok || got != want {
			t.Errorf("winKey(%q)=(%#x,%v), want %#x", name, got, ok, want)
		}
	}
}
