package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// stubClipboard replaces the clipboard accessors with an in-memory one and
// restores them when the test ends.
func stubClipboard(t *testing.T) *string {
	t.Helper()
	savedWrite, savedRead := clipboardWrite, clipboardRead
	t.Cleanup(func() {
		clipboardWrite, clipboardRead = savedWrite, savedRead
	})
	var stored string
	clipboardWrite = func(text string) error {
		stored = text
		return nil
	}
	clipboardRead = func() (string, error) { return stored, nil }
	return &stored
}

// execCmd runs a command to completion. Only single commands are expected;
// a batch would hide which behaviour fired.
func execCmd(cmd tea.Cmd) tea.Msg {
	if cmd == nil {
		return nil
	}
	return cmd()
}

// isQuitMsg reports whether the command asks the program to exit.
func isQuitMsg(msg tea.Msg) bool {
	_, ok := msg.(tea.QuitMsg)
	return ok
}

// selectionModel builds a main client with a focused pane holding a
// selection, the state Ctrl+Shift+C or a pointer drag leaves behind.
func selectionModel(t *testing.T) (*Model, *string) {
	t.Helper()
	clipboard := stubClipboard(t)
	model := New(nil)
	model.panes.Resize(80, 24)
	id, queued := model.panes.Add(Pane{ID: "tool-pane", Tool: "read_file", Kind: "terminal", Content: "alpha\nbeta\n"})
	if queued {
		t.Fatal("tool pane unexpectedly queued")
	}
	model.focus = id
	model.panes.Panes[id].Sel = &selection{Anchor: cellPos{Row: 0, Col: 0}, Focus: cellPos{Row: 0, Col: 5}}
	return model, clipboard
}

// TestCtrlCCopiesPaneSelectionInsteadOfQuitting covers terminals that report
// Ctrl+Shift+C as plain Ctrl+C: with text selected the key must copy instead
// of exiting FeatherAgent.
func TestCtrlCCopiesPaneSelectionInsteadOfQuitting(t *testing.T) {
	model, clipboard := selectionModel(t)
	msg := execCmd(model.handleKeyMsg(tea.KeyMsg{Type: tea.KeyCtrlC}))
	if isQuitMsg(msg) {
		t.Fatal("Ctrl+C quit the app while a pane selection was active")
	}
	if _, ok := msg.(clipboardResultMsg); !ok {
		t.Fatalf("Ctrl+C produced %T, want a clipboard result", msg)
	}
	if *clipboard != "alpha" {
		t.Fatalf("copied %q, want %q", *clipboard, "alpha")
	}
}

// TestCtrlCCopiesInputSelectionInsteadOfQuitting: the chat input's selection
// counts as text selected too.
func TestCtrlCCopiesInputSelectionInsteadOfQuitting(t *testing.T) {
	clipboard := stubClipboard(t)
	model := New(nil)
	model.panes.Resize(80, 24)
	model.input.SetValue("hello world")
	model.inputSel = &selection{Anchor: cellPos{Row: 0, Col: 0}, Focus: cellPos{Row: 0, Col: 5}}
	msg := execCmd(model.handleKeyMsg(tea.KeyMsg{Type: tea.KeyCtrlC}))
	if isQuitMsg(msg) {
		t.Fatal("Ctrl+C quit the app while an input selection was active")
	}
	if *clipboard != "hello" {
		t.Fatalf("copied %q, want %q", *clipboard, "hello")
	}
}

// TestCtrlCWithoutSelectionStillQuits keeps the long-standing exit binding.
func TestCtrlCWithoutSelectionStillQuits(t *testing.T) {
	clipboard := stubClipboard(t)
	model := New(nil)
	model.panes.Resize(80, 24)
	model.status = "working"
	if !isQuitMsg(execCmd(model.handleKeyMsg(tea.KeyMsg{Type: tea.KeyCtrlC}))) {
		t.Fatal("Ctrl+C with no selection did not quit")
	}
	if *clipboard != "" {
		t.Fatalf("copied %q with nothing selected", *clipboard)
	}
}

// TestAltCAndCtrlShiftCCopySelection preserves the explicit copy bindings:
// Alt+C as a plain key and Ctrl+Shift+C decoded from a CSI escape sequence.
func TestAltCAndCtrlShiftCCopySelection(t *testing.T) {
	model, clipboard := selectionModel(t)
	if isQuitMsg(execCmd(model.handleKeyMsg(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c"), Alt: true}))) {
		t.Fatal("alt+c quit the app instead of copying")
	}
	if *clipboard != "alpha" {
		t.Fatalf("alt+c copied %q, want %q", *clipboard, "alpha")
	}
	model, clipboard = selectionModel(t)
	if isQuitMsg(execCmd(model.handleCSIKey(csiKey{rune: 'c', ctrl: true, shift: true}))) {
		t.Fatal("ctrl+shift+c quit the app instead of copying")
	}
	if *clipboard != "alpha" {
		t.Fatalf("ctrl+shift+c copied %q, want %q", *clipboard, "alpha")
	}
}

// TestCtrlCOnNestedClientUsesChildSelection applies the same semantics to a
// focused subagent client: the child's selection is what gets copied.
func TestCtrlCOnNestedClientUsesChildSelection(t *testing.T) {
	clipboard := stubClipboard(t)
	model, _, worker := nestedTestModel(t)
	child := model.nested[worker.ID]
	if child == nil {
		t.Fatal("missing nested client")
	}
	child.input.SetValue("nested text")
	child.inputSel = &selection{Anchor: cellPos{Row: 0, Col: 0}, Focus: cellPos{Row: 0, Col: 6}}
	model.focus = model.nestedPane[worker.ID]
	_, cmd := model.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if isQuitMsg(execCmd(cmd)) {
		t.Fatal("Ctrl+C quit the app while the nested client had a selection")
	}
	if *clipboard != "nested" {
		t.Fatalf("copied %q, want %q", *clipboard, "nested")
	}
}

// TestCtrlCOnNestedClientWithoutSelectionStillQuits: without a selection the
// parent keeps owning Ctrl+C as the exit key.
func TestCtrlCOnNestedClientWithoutSelectionStillQuits(t *testing.T) {
	model, _, worker := nestedTestModel(t)
	model.focus = model.nestedPane[worker.ID]
	_, cmd := model.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if !isQuitMsg(execCmd(cmd)) {
		t.Fatal("Ctrl+C with no nested selection did not quit")
	}
}

// TestCopySelectionWithoutSelectionReportsIt pins the copy fallback: no
// selection means no clipboard write and an actionable status.
func TestCopySelectionWithoutSelectionReportsIt(t *testing.T) {
	clipboard := stubClipboard(t)
	model := New(nil)
	model.panes.Resize(80, 24)
	if msg := execCmd(model.copySelection()); msg != nil {
		t.Fatalf("copy with no selection produced %T", msg)
	}
	if *clipboard != "" {
		t.Fatalf("copied %q with nothing selected", *clipboard)
	}
	if !strings.Contains(model.status, "nothing selected") {
		t.Fatalf("status = %q, want a nothing-selected note", model.status)
	}
}
