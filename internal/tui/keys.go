package tui

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Terminal sequences that switch key reporting to "enhanced" mode: modified
// combinations such as Ctrl+Shift+C or Shift+Enter arrive as escape sequences
// instead of collapsing into the plain control byte (which would quit the
// app).
const (
	enableModifyOtherKeys  = "\x1b[>4;2m"
	enableKittyKeyboard    = "\x1b[>1u"
	disableKittyKeyboard   = "\x1b[<u"
	disableModifyOtherKeys = "\x1b[>4m"
)

// vteEnhancedKeysCutoff is the VTE version (minor×100) at and above which the
// enhanced key modes are not enabled. VTE has no released support for them:
// asking would only make the terminal echo the sequences back as stray text.
const vteEnhancedKeysCutoff = 5400

// enableEnhancedKeys switches the terminal into enhanced key reporting for the
// lifetime of the program and returns the function that restores the previous
// state. On terminals that cannot report modified keys it does nothing.
func enableEnhancedKeys() func() {
	if !enhancedKeysSupported() {
		return func() {}
	}
	fmt.Fprint(os.Stdout, enableModifyOtherKeys+enableKittyKeyboard)
	return func() {
		fmt.Fprint(os.Stdout, disableKittyKeyboard+disableModifyOtherKeys)
	}
}

// enhancedKeysSupported reports whether it is worth asking the terminal for
// enhanced key reporting.
func enhancedKeysSupported() bool {
	term := os.Getenv("TERM")
	if term == "" || term == "dumb" {
		return false
	}
	if version, ok := vteVersion(os.Getenv("VTE_VERSION")); ok && version >= vteEnhancedKeysCutoff {
		return false
	}
	return true
}

// vteVersion parses VTE_VERSION into the minor×100 form used for the cutoff
// comparison: "0.54" and "5400" both mean 5400, "0.76.2" means 7600.
func vteVersion(raw string) (int, bool) {
	if raw == "" {
		return 0, false
	}
	if !strings.Contains(raw, ".") {
		version, err := strconv.Atoi(raw)
		if err != nil {
			return 0, false
		}
		return version, true
	}
	parts := strings.Split(raw, ".")
	if len(parts) < 2 {
		return 0, false
	}
	minor, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, false
	}
	return minor * 100, true
}
