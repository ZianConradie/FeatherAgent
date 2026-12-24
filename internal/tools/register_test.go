package tools

import (
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/skills"
)

func TestRegisterMilestone7PublishesAllWebAndBaseTools(t *testing.T) {
	root := t.TempDir()
	fs, err := NewFileSystem(root)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := skills.NewManager(root)
	if err != nil {
		t.Fatal(err)
	}
	registry, err := agent.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if err := RegisterMilestone7(registry, Milestone7Tools{FS: fs, WorkDir: root, Skills: manager}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"web_search", "web_extract", "web_fetch", "web_browse", "web_crawl",
		"web_recall", "web_capabilities", "computer_use", "memory", "skill", "todo", "ask_user",
	} {
		tool, ok := registry.Get(name)
		if !ok {
			t.Fatalf("missing registered tool %q", name)
		}
		if tool.Spec().Name != name || tool.Spec().Description == "" {
			t.Fatalf("invalid spec for %q: %+v", name, tool.Spec())
		}
	}
	if got := len(registry.Specs()); got != 12 {
		t.Fatalf("registered tool count = %d", got)
	}
}
