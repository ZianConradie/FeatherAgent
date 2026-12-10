package tui

import (
	"strings"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
)

func TestCopySlashCommandCopiesLatestAssistantMessage(t *testing.T) {
	clipboard := stubClipboard(t)
	m := &Model{snapshot: []agent.Message{
		{Role: "assistant", Content: "older answer"},
		{Role: "user", Content: "question"},
		{Role: "assistant", Content: "  latest answer  "},
	}}
	cmd := m.handleInput("/copy")
	if cmd == nil {
		t.Fatal("/copy did not schedule clipboard write")
	}
	msg := cmd()
	result, ok := msg.(clipboardResultMsg)
	if !ok || result.err != nil {
		t.Fatalf("clipboard result = %#v", msg)
	}
	if *clipboard != "  latest answer  " {
		t.Fatalf("copied %q", *clipboard)
	}
}

func TestCopySlashCommandEmptyHistoryAndCompletion(t *testing.T) {
	m := &Model{}
	m.handleInput("/copy")
	if !strings.Contains(m.status, "no assistant message") {
		t.Fatalf("status %q", m.status)
	}
	found := false
	for _, completion := range commandMatches("/cop") {
		if completion == "/copy" {
			found = true
		}
	}
	if !found {
		t.Fatal("/copy missing from completion")
	}
}
