package skills

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func skillMarkdown(name, description, body string) []byte {
	return []byte("---\nname: " + name + "\ndescription: " + description + "\n---\n\n" + body + "\n")
}

func newTestManager(t *testing.T) (*Manager, string) {
	t.Helper()
	project := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", t.TempDir())
	manager, err := NewManager(project)
	if err != nil {
		t.Fatal(err)
	}
	return manager, project
}

func TestSkillsDiscoverReadIndexAndReference(t *testing.T) {
	manager, _ := newTestManager(t)
	content := skillMarkdown("code-review", "Review Go changes", "Hidden full instructions")
	if _, err := manager.Mutate("create", "code-review", "project", SkillFile, content); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Mutate("create", "code-review", "project", "references/checklist.md", []byte("- check tests\n")); err != nil {
		t.Fatal(err)
	}
	items, err := manager.List()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range items {
		if item.Name == "code-review" {
			found = item.Scope == "project" && item.Description == "Review Go changes"
		}
	}
	if !found {
		t.Fatalf("project skill missing from %+v", items)
	}
	skill, loaded, err := manager.Read("code-review", SkillFile)
	if err != nil || skill.Name != "code-review" || !strings.Contains(loaded, "Hidden full instructions") {
		t.Fatalf("read skill = %+v %q %v", skill, loaded, err)
	}
	if _, reference, err := manager.Read("code-review", "references/checklist.md"); err != nil || !strings.Contains(reference, "check tests") {
		t.Fatalf("read reference = %q %v", reference, err)
	}
	index := manager.Index()
	if !strings.Contains(index, "code-review") || !strings.Contains(index, "Review Go changes") || strings.Contains(index, "Hidden full instructions") {
		t.Fatalf("prompt index = %q", index)
	}
}

func TestSkillsValidateMutationsAndBundledReadOnly(t *testing.T) {
	manager, project := newTestManager(t)
	if _, err := manager.Mutate("create", "Bad Name", "project", SkillFile, skillMarkdown("Bad Name", "bad", "x")); err == nil {
		t.Fatal("invalid skill name accepted")
	}
	if _, err := manager.Mutate("create", "no-meta", "project", SkillFile, []byte("# no frontmatter")); err == nil {
		t.Fatal("skill without frontmatter accepted")
	}
	if _, err := manager.Mutate("create", "mismatch", "project", SkillFile, skillMarkdown("other", "desc", "x")); err == nil {
		t.Fatal("frontmatter name mismatch accepted")
	}
	if _, err := manager.Mutate("create", "good", "project", SkillFile, skillMarkdown("good", "desc", "body")); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Mutate("create", "good", "project", SkillFile, skillMarkdown("good", "desc", "body")); err == nil {
		t.Fatal("duplicate skill creation accepted")
	}
	updated := skillMarkdown("good", "new desc", "new body")
	if _, err := manager.Mutate("update", "good", "project", SkillFile, updated); err != nil {
		t.Fatal(err)
	}
	if _, content, err := manager.Read("good", SkillFile); err != nil || !strings.Contains(content, "new body") {
		t.Fatalf("updated content = %q %v", content, err)
	}
	if _, err := manager.Mutate("delete", "good", "project", SkillFile, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := manager.Get("good"); ok {
		t.Fatal("deleted skill remains discoverable")
	}
	if _, err := os.Stat(filepath.Join(project, ".featheragent", "skills", "good")); !os.IsNotExist(err) {
		t.Fatalf("skill directory was not removed: %v", err)
	}

	builtin, content, err := manager.Read("featheragent", SkillFile)
	if err != nil || !builtin.Builtin || !strings.Contains(content, "FeatherAgent") {
		t.Fatalf("bundled skill = %+v %q %v", builtin, content, err)
	}
	if _, err := manager.Mutate("delete", "featheragent", "project", SkillFile, nil); err == nil {
		t.Fatal("bundled skill was mutable")
	}
}

func TestSkillsRejectTraversalAndSymlinks(t *testing.T) {
	manager, project := newTestManager(t)
	if _, err := manager.Mutate("create", "safe", "project", "../../outside.md", []byte("x")); err == nil {
		t.Fatal("path traversal was accepted")
	}
	if _, err := manager.Mutate("create", "safe", "project", "/tmp/outside.md", []byte("x")); err == nil {
		t.Fatal("absolute reference path was accepted")
	}
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(project, ".featheragent", "skills"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(project, ".featheragent", "skills", "linked")); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Mutate("create", "linked", "project", SkillFile, skillMarkdown("linked", "desc", "x")); err == nil {
		t.Fatal("symbolic-link skill directory was accepted")
	}

	if err := os.MkdirAll(filepath.Join(project, ".featheragent", "skills", "real"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".featheragent", "skills", "real", SkillFile), skillMarkdown("real", "desc", "body"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.md"), filepath.Join(project, ".featheragent", "skills", "real", "ref.md")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := manager.Read("real", "ref.md"); err == nil {
		t.Fatal("symbolic-link reference was read")
	}
}
