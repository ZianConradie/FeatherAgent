//go:build windows

package computeruse

import "testing"

func TestWindowsInputFocusPolicy(t *testing.T) {
	notepad := WindowFocus{Window: 100, PID: 12345, Process: "Notepad.exe"}
	gui := WindowFocus{Window: 200, PID: 54321, Process: "FeatherAgent.exe"}
	if err := validateInputFocus(notepad, 100, 12345); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		focus  WindowFocus
		target uintptr
		pid    uint32
	}{
		{notepad, 0, 0}, {notepad, 200, 12345}, {notepad, 100, 999},
		{gui, 200, 54321}, {WindowFocus{}, 100, 12345},
	} {
		if err := validateInputFocus(tc.focus, tc.target, tc.pid); err == nil {
			t.Fatalf("accepted %+v", tc)
		}
	}
}
