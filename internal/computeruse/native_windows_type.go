//go:build windows

package computeruse

import (
	"context"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/lxn/win"
)

// windowsUnicodeKeyInterval paces injected Unicode text. Windows 11 Notepad's
// RichEdit D2D text service drops, duplicates, or repeats characters when
// KEYEVENTF_UNICODE key pairs arrive back-to-back; 50 ms between complete
// UTF-16 code-unit key pairs keeps the target text stack caught up.
const windowsUnicodeKeyInterval = 50 * time.Millisecond

func unicodeKeyPair(unit uint16) [2]win.KEYBD_INPUT {
	if unit == '\n' {
		return [2]win.KEYBD_INPUT{
			{Type: win.INPUT_KEYBOARD, Ki: win.KEYBDINPUT{WVk: 0x0D}},
			{Type: win.INPUT_KEYBOARD, Ki: win.KEYBDINPUT{WVk: 0x0D, DwFlags: winKeyUp}},
		}
	}
	return [2]win.KEYBD_INPUT{
		{Type: win.INPUT_KEYBOARD, Ki: win.KEYBDINPUT{WScan: unit, DwFlags: winUnicode}},
		{Type: win.INPUT_KEYBOARD, Ki: win.KEYBDINPUT{WScan: unit, DwFlags: winUnicode | winKeyUp}},
	}
}

// sendUnicodeText emits each UTF-16 code unit as one complete Unicode key
// press. Surrogate pairs are sent as separate code units, and pacing is applied
// between units so the target application can process each character.
func sendUnicodeText(text string, canceled func() error, send func(unit uint16) error, wait func() error) error {
	// Windows edit controls interpret both CR and LF as line breaks when
	// injected as Unicode. Send one Return key press per logical newline.
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	units := utf16.Encode([]rune(text))
	for i, unit := range units {
		if err := canceled(); err != nil {
			return err
		}
		if err := send(unit); err != nil {
			return err
		}
		if wait != nil && i+1 < len(units) {
			if err := wait(); err != nil {
				return err
			}
		}
	}
	return nil
}

func waitUnicodeKeyInterval(ctx context.Context) error {
	timer := time.NewTimer(windowsUnicodeKeyInterval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
