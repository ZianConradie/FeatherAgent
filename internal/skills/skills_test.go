package skills

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func createDirectoryLink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err == nil {
		return
	} else if runtime.GOOS != "windows" {
		t.Fatal(err)
	}
	// Creating symlinks on Windows requires SeCreateSymbolicLinkPrivilege or
	// Developer Mode. Directory junctions are equivalent reparse points for
	// traversal checks and are available to standard users.
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("create directory link: %v: %s", err, strings.TrimSpace(string(out)))
	}
}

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

func TestMalformedSkillCanBeRepairedAndRediscovered(t *testing.T) {
	manager, project := newTestManager(t)
	dir := filepath.Join(project, ".featheragent", "skills", "recoverable")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, SkillFile)
	if err := os.WriteFile(path, []byte("---\nname: recoverable\ndescription: [invalid\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := manager.Get("recoverable"); ok {
		t.Fatal("malformed skill was exposed as usable")
	}
	if _, err := manager.Mutate("update", "recoverable", ScopeProject, SkillFile, skillMarkdown("recoverable", "Recovered project skill", "Recovered instructions")); err != nil {
		t.Fatalf("repair malformed skill: %v", err)
	}
	skill, ok := manager.Get("recoverable")
	if !ok || skill.Description != "Recovered project skill" {
		t.Fatalf("repaired skill discovery = %+v, found=%v", skill, ok)
	}
	_, content, err := manager.Read("recoverable", SkillFile)
	if err != nil || !strings.Contains(content, "Recovered instructions") {
		t.Fatalf("repaired skill read = %q, %v", content, err)
	}
}

func TestSkillsRejectRootAndAncestorLinks(t *testing.T) {
	for _, tc := range []struct {
		name  string
		scope string
		setup func(t *testing.T, manager *Manager, project, outside string)
	}{
		{
			name:  "project skills root link",
			scope: ScopeProject,
			setup: func(t *testing.T, manager *Manager, _ string, outside string) {
				if err := os.MkdirAll(filepath.Dir(manager.ProjectRoot), 0o700); err != nil {
					t.Fatal(err)
				}
				createDirectoryLink(t, filepath.Join(outside, "skills"), manager.ProjectRoot)
			},
		},
		{
			name:  "project ancestor link",
			scope: ScopeProject,
			setup: func(t *testing.T, _ *Manager, project, outside string) {
				createDirectoryLink(t, outside, filepath.Join(project, ".featheragent"))
			},
		},
		{
			name:  "global skills root link",
			scope: ScopeGlobal,
			setup: func(t *testing.T, manager *Manager, _ string, outside string) {
				if err := os.MkdirAll(filepath.Dir(manager.GlobalRoot), 0o700); err != nil {
					t.Fatal(err)
				}
				createDirectoryLink(t, filepath.Join(outside, "skills"), manager.GlobalRoot)
			},
		},
		{
			name:  "global ancestor link",
			scope: ScopeGlobal,
			setup: func(t *testing.T, manager *Manager, _ string, outside string) {
				createDirectoryLink(t, outside, filepath.Dir(manager.GlobalRoot))
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager, project := newTestManager(t)
			outside := t.TempDir()
			linkedSkills := filepath.Join(outside, "skills", "leaked")
			if err := os.MkdirAll(linkedSkills, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(linkedSkills, SkillFile), skillMarkdown("leaked", "outside", "secret"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(linkedSkills, "secret.md"), []byte("secret"), 0o600); err != nil {
				t.Fatal(err)
			}
			tc.setup(t, manager, project, outside)
			if _, err := manager.List(); err == nil {
				t.Fatal("discovered skills through a linked skills root")
			}
			if _, _, err := manager.Read("leaked", SkillFile); err == nil {
				t.Fatal("read a skill through a linked skills root")
			}
			if _, err := manager.Mutate("create", "escaped", tc.scope, SkillFile, skillMarkdown("escaped", "outside", "x")); err == nil {
				t.Fatal("created a skill through a linked skills root")
			}
			if _, err := os.Stat(filepath.Join(outside, "skills", "escaped", SkillFile)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("outside skill file was written through linked root: %v", err)
			}
		})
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
	if err := os.WriteFile(filepath.Join(outside, SkillFile), skillMarkdown("linked", "desc", "outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.md"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(project, ".featheragent", "skills"), 0o700); err != nil {
		t.Fatal(err)
	}
	createDirectoryLink(t, outside, filepath.Join(project, ".featheragent", "skills", "linked"))
	if items, err := manager.List(); err != nil {
		t.Fatal(err)
	} else {
		for _, item := range items {
			if item.Name == "linked" {
				t.Fatal("symbolic-link skill directory was discovered")
			}
		}
	}
	if _, err := manager.Mutate("create", "linked", "project", SkillFile, skillMarkdown("linked", "desc", "x")); err == nil {
		t.Fatal("symbolic-link skill directory was accepted")
	}
	if _, err := manager.Mutate("update", "linked", "project", SkillFile, skillMarkdown("linked", "desc", "overwritten")); err == nil {
		t.Fatal("symbolic-link skill directory was updated")
	}
	if data, err := os.ReadFile(filepath.Join(outside, SkillFile)); err != nil || string(data) != string(skillMarkdown("linked", "desc", "outside")) {
		t.Fatalf("outside skill file was modified through link: %q %v", data, err)
	}

	if err := os.MkdirAll(filepath.Join(project, ".featheragent", "skills", "real"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".featheragent", "skills", "real", SkillFile), skillMarkdown("real", "desc", "body"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.md"), filepath.Join(project, ".featheragent", "skills", "real", "ref.md")); err == nil {
		if _, _, err := manager.Read("real", "ref.md"); err == nil {
			t.Fatal("symbolic-link reference was read")
		}
	} else if runtime.GOOS == "windows" {
		createDirectoryLink(t, outside, filepath.Join(project, ".featheragent", "skills", "real", "refdir"))
		if _, _, err := manager.Read("real", "refdir/secret.md"); err == nil {
			t.Fatal("reparse-point reference was read")
		}
	} else {
		t.Fatal(err)
	}
}
