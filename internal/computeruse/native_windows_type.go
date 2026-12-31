//go:build windows

package computeruse

import "unicode/utf16"

// sendUnicodeText emits each UTF-16 code unit as a complete Unicode key press.
// A rune range is essential: iterating UTF-8 bytes produces multiple key events
// for every non-ASCII character and can split surrogate pairs.
func sendUnicodeText(text string, canceled func() error, send func(vk, scan uint16, flags uint32) error) error {
	for _, r := range text {
		for _, unit := range utf16.Encode([]rune{r}) {
			if err := canceled(); err != nil {
				return err
			}
			if err := send(0, unit, winUnicode); err != nil {
				return err
			}
			if err := send(0, unit, winUnicode|winKeyUp); err != nil {
				// Best effort release: do not leave an injected key down.
				_ = send(0, unit, winUnicode|winKeyUp)
				return err
			}
		}
	}
	return nil
}
