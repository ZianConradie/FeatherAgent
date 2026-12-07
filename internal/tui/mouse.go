package tui

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// mouseEvent is a mouse event normalised across the two ways one can reach the
// model: a bubbletea MouseMsg, or an SGR escape sequence that the terminal
// input parser split across reads and handed over as keyboard runes.
type mouseEvent struct {
	X, Y   int // 0-based cell coordinates
	Action tea.MouseAction
	Button tea.MouseButton
	Shift  bool
	Alt    bool
	Ctrl   bool
}

// mouseFromMsg converts a bubbletea mouse event into the shared shape.
func mouseFromMsg(msg tea.MouseMsg) mouseEvent {
	return mouseEvent{
		X: msg.X, Y: msg.Y, Action: msg.Action, Button: msg.Button,
		Shift: msg.Shift, Alt: msg.Alt, Ctrl: msg.Ctrl,
	}
}

// sgrMouseRe matches an SGR mouse sequence body: <Cb;Cx;Cy followed by M
// (press) or m (release).
var sgrMouseRe = regexp.MustCompile(`^<(\d+);(\d+);(\d+)([Mm])$`)

// parseSGRMouse parses an SGR mouse sequence such as "[<65;38;34M" (the
// leading "[" is optional) into a normalised event. Coordinates are 1-based on
// the wire and 0-based here, matching bubbletea.
func parseSGRMouse(seq string) (mouseEvent, bool) {
	seq = strings.TrimPrefix(seq, "[")
	match := sgrMouseRe.FindStringSubmatch(seq)
	if match == nil {
		return mouseEvent{}, false
	}
	code, err := strconv.Atoi(match[1])
	if err != nil {
		return mouseEvent{}, false
	}
	x, err := strconv.Atoi(match[2])
	if err != nil {
		return mouseEvent{}, false
	}
	y, err := strconv.Atoi(match[3])
	if err != nil {
		return mouseEvent{}, false
	}
	ev := decodeMouseButton(code, match[4] == "m")
	ev.X, ev.Y = x-1, y-1
	return ev, true
}

// decodeMouseButton mirrors the SGR button decoding used by bubbletea so that
// reassembled sequences behave exactly like parsed ones.
func decodeMouseButton(code int, release bool) mouseEvent {
	const (
		bitShift  = 0b0000_0100
		bitAlt    = 0b0000_1000
		bitCtrl   = 0b0001_0000
		bitMotion = 0b0010_0000
		bitWheel  = 0b0100_0000
		bitAdd    = 0b1000_0000
		bitsMask  = 0b0000_0011
	)
	var ev mouseEvent
	e := code
	switch {
	case e&bitAdd != 0:
		ev.Button = tea.MouseButtonBackward + tea.MouseButton(e&bitsMask)
	case e&bitWheel != 0:
		ev.Button = tea.MouseButtonWheelUp + tea.MouseButton(e&bitsMask)
	default:
		ev.Button = tea.MouseButtonLeft + tea.MouseButton(e&bitsMask)
		if e&bitsMask == bitsMask {
			// X10/SGR report a plain release as button code 3.
			ev.Action = tea.MouseActionRelease
			ev.Button = tea.MouseButtonNone
		}
	}
	if e&bitMotion != 0 && !isWheelButton(ev.Button) {
		ev.Action = tea.MouseActionMotion
	}
	ev.Shift = e&bitShift != 0
	ev.Alt = e&bitAlt != 0
	ev.Ctrl = e&bitCtrl != 0
	// Wheel buttons have no release event; motion can be reported as a
	// release by some terminals, and that stays a release.
	if release && ev.Action != tea.MouseActionMotion && !isWheelButton(ev.Button) {
		ev.Action = tea.MouseActionRelease
	}
	return ev
}

func isWheelButton(button tea.MouseButton) bool {
	switch button {
	case tea.MouseButtonWheelUp, tea.MouseButtonWheelDown, tea.MouseButtonWheelLeft, tea.MouseButtonWheelRight:
		return true
	}
	return false
}

// fragmentKind describes what an offered key message produced.
type fragmentKind int

const (
	// fragmentNone means the message is ordinary keyboard input; flush carries
	// text that was held back and still needs inserting.
	fragmentNone fragmentKind = iota
	// fragmentHeld means the message was absorbed and more bytes are expected.
	fragmentHeld
	// fragmentMouse means a complete mouse event was reassembled.
	fragmentMouse
	// fragmentCSI means a complete modified-key sequence was reassembled.
	fragmentCSI
)

// fragment is the result of offering a key message to the reassembler.
type fragment struct {
	kind  fragmentKind
	mouse mouseEvent
	key   csiKey
	flush []rune
}

// sequenceReassembler joins escape sequences that the terminal input parser
// split across read boundaries.
//
// bubbletea only recognises a sequence that lies entirely inside the current
// read buffer. A sequence straddling a boundary falls through to the key
// parser: the ESC and "[" are reported as "alt+[" and the remaining bytes as
// plain runes, which the chat textarea would insert as literal text such as
// "[<65;38;34M". This buffer re-joins those fragments and reports them as
// mouse events or modified-key presses instead.
type sequenceReassembler struct {
	pending []rune // committed prefix: "[" or "[<" or "[" plus CSI parameters
	hold    bool   // saw a lone "alt+[", waiting to see what follows
	escHold bool   // saw a lone ESC; the next key message may continue it
}

// maxSequenceFragment bounds how much input a half-read sequence may absorb so
// a stray escape can never eat real typing.
const maxSequenceFragment = 64

func (r *sequenceReassembler) reset() {
	r.pending = nil
	r.hold = false
}

// releaseEscHold ends an ESC hold. It is called for every non-key message:
// only back-to-back key messages can be two halves of one split sequence.
func (r *sequenceReassembler) releaseEscHold() {
	r.escHold = false
}

// consume offers a key message to the reassembler.
func (r *sequenceReassembler) consume(msg tea.KeyMsg) fragment {
	if msg.Type == tea.KeyEsc {
		flush := r.abort()
		// A lone ESC may be the first half of an escape sequence that the
		// terminal input parser split across reads; remember it so the
		// continuation arriving as "[A" is not typed into the chat as text.
		r.escHold = true
		return fragment{kind: fragmentNone, flush: flush}
	}
	if msg.Paste || msg.Type != tea.KeyRunes {
		r.escHold = false
		return fragment{kind: fragmentNone, flush: r.abort()}
	}
	runes := msg.Runes

	if r.escHold {
		r.escHold = false
		if len(runes) > 0 && runes[0] == '[' {
			if len(runes) == 1 {
				// "[" continues the sequence: keep collecting.
				r.pending = append(r.pending, '[')
				return fragment{kind: fragmentHeld}
			}
			if len(runes) == 2 {
				// A split plain CSI key: ESC then "[A" in one read.
				if key, ok := plainCSIKey(runes[1]); ok {
					return fragment{kind: fragmentCSI, key: key}
				}
			}
			// Anything else falls through to the ordinary start rules,
			// which recognise "[" plus a sequence body.
		}
	}

	if r.hold {
		r.hold = false
		if len(runes) > 0 && (runes[0] == '<' || isCSIParamByte(runes[0])) {
			// The "[" belongs to a sequence; keep collecting.
			r.pending = append(r.pending, '[')
		} else {
			if len(runes) == 1 {
				// A split plain CSI key: "[A" arrived as "alt+[" then "A".
				if key, ok := plainCSIKey(runes[0]); ok {
					return fragment{kind: fragmentCSI, key: key}
				}
			}
			// A genuine alt+[ keystroke: hand the bracket back as text.
			// The current message's runes are never part of the flush —
			// the caller inserts the flush first and then processes the
			// message itself, so nothing is duplicated or lost.
			flush := append(r.flushStandalone(nil), '[')
			return fragment{kind: fragmentNone, flush: flush}
		}
	}

	var flush []rune
	if len(r.pending) > 0 {
		candidate := make([]rune, 0, len(r.pending)+len(runes))
		candidate = append(candidate, r.pending...)
		candidate = append(candidate, runes...)
		if done, ok := classifySequence(candidate); ok {
			r.reset()
			return done
		}
		if viableSequencePrefix(candidate) {
			r.pending = candidate
			return fragment{kind: fragmentHeld}
		}
		// The buffered prefix can never complete. Release it as text and
		// interpret the current message on its own.
		flush = r.pending
		r.pending = nil
		if mousePrefixed(flush) {
			// Clearly terminal output rather than anything a user typed.
			flush = nil
		}
	}

	out := r.start(runes, msg.Alt)
	out.flush = append(flush, out.flush...)
	return out
}

// start applies the beginning-of-sequence rules to a fresh message.
func (r *sequenceReassembler) start(runes []rune, alt bool) fragment {
	if alt && len(runes) == 1 && runes[0] == '[' {
		r.hold = true
		return fragment{kind: fragmentHeld}
	}
	if len(runes) >= 2 && runes[0] == '[' && (runes[1] == '<' || isCSIParamByte(runes[1])) {
		if done, ok := classifySequence(runes); ok {
			return done
		}
		if viableSequencePrefix(runes) {
			r.pending = append(r.pending, runes...)
			return fragment{kind: fragmentHeld}
		}
	}
	return fragment{kind: fragmentNone}
}

// abort drops any partially reassembled sequence, returning runes that still
// belong in the text field.
func (r *sequenceReassembler) abort() []rune {
	var flush []rune
	if r.hold {
		flush = append(flush, '[')
	}
	if len(r.pending) > 0 && !mousePrefixed(r.pending) {
		flush = append(flush, r.pending...)
	}
	r.reset()
	return flush
}

// flushStandalone returns the runes a message contributes when a held "["
// turns out not to start a sequence.
func (r *sequenceReassembler) flushStandalone(runes []rune) []rune {
	if len(r.pending) > 0 && !mousePrefixed(r.pending) {
		return append([]rune{}, r.pending...)
	}
	r.reset()
	return nil
}

// classifySequence reports whether the buffered runes form a complete mouse or
// modified-key sequence.
func classifySequence(p []rune) (fragment, bool) {
	if len(p) < 3 || p[0] != '[' {
		return fragment{}, false
	}
	if p[1] == '<' {
		if ev, ok := parseSGRMouse(string(p)); ok {
			return fragment{kind: fragmentMouse, mouse: ev}, true
		}
		return fragment{}, false
	}
	final := p[len(p)-1]
	if final < 0x40 || final > 0x7e {
		return fragment{}, false
	}
	for _, c := range p[1 : len(p)-1] {
		if !isCSIParamByte(c) {
			return fragment{}, false
		}
	}
	key, ok := parseCSIKeyParams(byte(final), string(p[1:len(p)-1]))
	if !ok {
		return fragment{}, false
	}
	return fragment{kind: fragmentCSI, key: key}, true
}

// viableSequencePrefix reports whether the buffered runes could still grow
// into a complete sequence.
func viableSequencePrefix(p []rune) bool {
	if len(p) == 0 || len(p) > maxSequenceFragment || p[0] != '[' {
		return false
	}
	for _, c := range p[1:] {
		if !isCSIParamByte(c) {
			// A final byte that did not classify is a dead end.
			return false
		}
	}
	return true
}

// isCSIParamByte reports whether a rune may appear in CSI parameter bytes
// (0x30–0x3f: digits, ";" and the private markers such as "<").
func isCSIParamByte(r rune) bool { return r >= '0' && r <= '?' }

// mousePrefixed reports whether buffered runes look like a mouse sequence.
func mousePrefixed(p []rune) bool {
	return len(p) >= 2 && p[0] == '[' && p[1] == '<'
}

// plainCSIKey maps final-byte-only sequences (CSI A, CSI H, …) that can also
// arrive split across reads.
func plainCSIKey(final rune) (csiKey, bool) {
	switch final {
	case 'A':
		return csiKey{name: "up"}, true
	case 'B':
		return csiKey{name: "down"}, true
	case 'C':
		return csiKey{name: "right"}, true
	case 'D':
		return csiKey{name: "left"}, true
	case 'H':
		return csiKey{name: "home"}, true
	case 'F':
		return csiKey{name: "end"}, true
	case 'Z':
		return csiKey{name: "tab", shift: true}, true
	}
	return csiKey{}, false
}

// unknownCSIString is the shape bubbletea gives to escape sequences it does not
// interpret: "?CSI<bytes as decimal numbers>?".
const unknownCSIString = "?CSI["

// keyFromUnknownCSI recovers the parameters of an escape sequence bubbletea
// reported but did not decode (CSI-u / modifyOtherKeys), such as the
// Ctrl+Shift+C that terminals send as "ESC[99;6u".
func keyFromUnknownCSI(msg any) (csiKey, bool) {
	stringer, ok := msg.(fmt.Stringer)
	if !ok {
		return csiKey{}, false
	}
	text := stringer.String()
	if !strings.HasPrefix(text, unknownCSIString) || !strings.HasSuffix(text, "]?") {
		return csiKey{}, false
	}
	inner := text[len(unknownCSIString) : len(text)-len("]?")]
	var raw strings.Builder
	for _, field := range strings.Fields(inner) {
		value, err := strconv.Atoi(field)
		if err != nil || value < 0 || value > 255 {
			return csiKey{}, false
		}
		raw.WriteByte(byte(value))
	}
	sequence := raw.String()
	if len(sequence) < 2 {
		return csiKey{}, false
	}
	// The last byte is the CSI final byte; the rest are the parameters.
	return parseCSIKeyParams(sequence[len(sequence)-1], sequence[:len(sequence)-1])
}

// csiKey is a key press described by a CSI-u style parameter list.
type csiKey struct {
	rune             rune
	name             string // named control key when rune is zero
	ctrl, shift, alt bool
}

// parseCSIKeyParams decodes the parameters of a CSI sequence given its final
// byte. Three encodings are accepted, because terminals differ:
//
//	'u'   — CSI-u / kitty:    "code[;modifiers]"   e.g. "99;6"
//	'~'   — modifyOtherKeys:  "27;modifiers;code"  e.g. "27;6;99"
//	'A'…'Z' — arrows, home/end and shift-tab with optional "1[;modifiers]"
//	          parameters, e.g. "1;2" for shift+left.
//
// The modifier parameter is one plus the bitmask: 1 shift, 2 alt, 4 ctrl.
func parseCSIKeyParams(final byte, params string) (csiKey, bool) {
	if params == "" && final != 'A' && final != 'B' && final != 'C' &&
		final != 'D' && final != 'H' && final != 'F' && final != 'Z' {
		return csiKey{}, false
	}
	parts := strings.Split(params, ";")
	modText := ""
	named := func(name string, forceShift bool) (csiKey, bool) {
		// A navigation sequence is "1" or "1;modifiers"; anything else
		// (such as a terminal's own cursor-position reports) is not a key.
		if params != "" && parts[0] != "1" {
			return csiKey{}, false
		}
		if len(parts) > 1 {
			modText = parts[1]
		}
		bits := modifierBits(modText)
		return csiKey{
			name:  name,
			shift: forceShift || bits&1 != 0,
			alt:   bits&2 != 0,
			ctrl:  bits&4 != 0,
		}, true
	}
	switch final {
	case 'A':
		return named("up", false)
	case 'B':
		return named("down", false)
	case 'C':
		return named("right", false)
	case 'D':
		return named("left", false)
	case 'H':
		return named("home", false)
	case 'F':
		return named("end", false)
	case 'Z':
		return named("tab", true)
	}
	var codeText string
	switch final {
	case 'u':
		codeText = parts[0]
		if len(parts) > 1 {
			modText = parts[1]
		}
	case '~':
		codeText = parts[len(parts)-1]
		if len(parts) >= 2 {
			modText = parts[len(parts)-2]
		}
	default:
		return csiKey{}, false
	}
	code, err := strconv.Atoi(codeText)
	if err != nil || code < 0 {
		return csiKey{}, false
	}
	bits := modifierBits(modText)
	key := csiKey{
		shift: bits&1 != 0,
		alt:   bits&2 != 0,
		ctrl:  bits&4 != 0,
	}
	switch {
	case code == 13 || code == 10:
		key.name = "enter"
	case code == 27:
		key.name = "esc"
	case code == 9:
		key.name = "tab"
	case code == 127 || code == 8:
		key.name = "backspace"
	case code == 5:
		key.name = "pgup"
	case code == 6:
		key.name = "pgdown"
	case code >= 1 && code <= 26:
		// A bare control code: ctrl+letter.
		key.ctrl = true
		key.rune = rune('a' + code - 1)
	case code < 32:
		return csiKey{}, false
	default:
		key.rune = rune(code)
	}
	return key, true
}

// modifierBits converts a CSI modifier parameter (one plus the bitmask) into
// the raw bitmask. An absent or malformed parameter means "no modifiers".
func modifierBits(modText string) int {
	if modText == "" {
		return 0
	}
	m, err := strconv.Atoi(modText)
	if err != nil || m < 1 {
		return 0
	}
	return m - 1
}

// binding returns the canonical key name, matching bubbletea's ordering of
// modifiers (alt, then ctrl, then shift).
func (k csiKey) binding() string {
	var b strings.Builder
	if k.alt {
		b.WriteString("alt+")
	}
	if k.ctrl {
		b.WriteString("ctrl+")
	}
	if k.shift {
		b.WriteString("shift+")
	}
	if k.name != "" {
		b.WriteString(k.name)
	} else {
		b.WriteRune(k.rune)
	}
	return b.String()
}

// modifiedArrows maps a named key to its plain, shift, ctrl and ctrl+shift
// key types.
var modifiedArrows = map[string][4]tea.KeyType{
	"up":    {tea.KeyUp, tea.KeyShiftUp, tea.KeyCtrlUp, tea.KeyCtrlShiftUp},
	"down":  {tea.KeyDown, tea.KeyShiftDown, tea.KeyCtrlDown, tea.KeyCtrlShiftDown},
	"left":  {tea.KeyLeft, tea.KeyShiftLeft, tea.KeyCtrlLeft, tea.KeyCtrlShiftLeft},
	"right": {tea.KeyRight, tea.KeyShiftRight, tea.KeyCtrlRight, tea.KeyCtrlShiftRight},
	"home":  {tea.KeyHome, tea.KeyShiftHome, tea.KeyCtrlHome, tea.KeyCtrlShiftHome},
	"end":   {tea.KeyEnd, tea.KeyShiftEnd, tea.KeyCtrlEnd, tea.KeyCtrlShiftEnd},
}

// keyMsg converts the CSI key into a bubbletea key message when it can be
// represented as one. Keys that cannot (ctrl+shift+letter, modified named
// keys) are returned as false so the caller can dispatch on the binding.
func (k csiKey) keyMsg() (tea.KeyMsg, bool) {
	if k.name != "" {
		// Only combinations bubbletea encodes natively are representable;
		// anything else falls back to binding-based dispatch.
		if k.alt && (k.ctrl) {
			return tea.KeyMsg{}, false
		}
		if types, ok := modifiedArrows[k.name]; ok {
			index := 0
			if k.ctrl {
				index += 2
			}
			if k.shift {
				index++
			}
			return tea.KeyMsg{Type: types[index], Alt: k.alt}, true
		}
		if k.ctrl || k.alt {
			return tea.KeyMsg{}, false
		}
		switch k.name {
		case "enter":
			return tea.KeyMsg{Type: tea.KeyEnter}, true
		case "esc":
			return tea.KeyMsg{Type: tea.KeyEsc}, true
		case "tab":
			return tea.KeyMsg{Type: tea.KeyTab}, true
		case "backspace":
			return tea.KeyMsg{Type: tea.KeyBackspace}, true
		case "pgup":
			return tea.KeyMsg{Type: tea.KeyPgUp}, true
		case "pgdown":
			return tea.KeyMsg{Type: tea.KeyPgDown}, true
		}
		if k.shift && !k.ctrl && !k.alt {
			switch k.name {
			case "tab":
				return tea.KeyMsg{Type: tea.KeyShiftTab}, true
			}
		}
		return tea.KeyMsg{}, false
	}
	if k.ctrl {
		if k.shift || k.alt {
			// ctrl+shift+letter is how Ctrl+Shift+C arrives; it must never
			// collapse into the plain ctrl+letter (which quits the app).
			return tea.KeyMsg{}, false
		}
		r := k.rune
		if r >= 'A' && r <= 'Z' {
			r += 'a' - 'A'
		}
		if r >= 'a' && r <= 'z' {
			return tea.KeyMsg{Type: tea.KeyType(r - 'a' + 1)}, true
		}
		return tea.KeyMsg{}, false
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{k.rune}, Alt: k.alt}, true
}
