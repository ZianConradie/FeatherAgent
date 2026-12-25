//go:build darwin && cgo

package computeruse

import "testing"

func TestMacKeyMappings(t *testing.T) {
	for name, want := range map[string]uint16{"SUPER": 55, "META": 55, "CMD": 55, "CTRL": 59, "ALT": 58, "right-control": 62, "A": 0, "7": 26, "MINUS": 27, "BRACKETLEFT": 33, "F12": 111, "Arrow_Left": 123} {
		got, ok := macKey(name)
		if !ok || got != want {
			t.Errorf("macKey(%q)=(%d,%v), want %d", name, got, ok, want)
		}
	}
}
