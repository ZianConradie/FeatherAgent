// Package skills discovers and manages standard Agent Skills stored as
// SKILL.md files. Only names and descriptions enter ordinary prompts; full
// instructions are read on demand.
package skills

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/featheragent/featheragent/internal/config"
	"gopkg.in/yaml.v3"
)

const (
	ScopeGlobal  = "global"
	ScopeProject = "project"
	ScopeBuiltin = "builtin"
	SkillFile    = "SKILL.md"
)

type Skill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Scope       string `json:"scope"`
	Dir         string `json:"-"`
	Builtin     bool   `json:"-"`
}

type Mutation struct {
	Path    string
	Before  []byte
	After   []byte
	Created bool
	Deleted bool
}

type Manager struct {
	ProjectRoot string
	GlobalRoot  string
	projectBase string
	globalBase  string
}

//go:embed bundled/featheragent/SKILL.md
var bundled embed.FS

func NewManager(workingDir string) (*Manager, error) {
	abs, err := filepath.Abs(workingDir)
	if err != nil {
		return nil, err
	}
	configDir, err := config.UserConfigDir()
	if err != nil {
		return nil, err
	}
	return &Manager{
		ProjectRoot: filepath.Join(abs, ".featheragent", "skills"),
		GlobalRoot:  filepath.Join(configDir, "featheragent", "skills"),
		projectBase: abs,
		globalBase:  configDir,
	}, nil
}

var validName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

func (m *Manager) List() ([]Skill, error) {
	if m == nil {
		return nil, errors.New("skills manager is unavailable")
	}
	found := map[string]Skill{}
	for _, source := range []struct {
		root  string
		scope string
	}{
		{m.ProjectRoot, ScopeProject},
		{m.GlobalRoot, ScopeGlobal},
	} {
		if err := m.rejectScopeRoot(source.scope); err != nil {
			return nil, err
		}
		items, err := discover(source.root, source.scope)
		if err != nil {
			return nil, err
		}
		for _, skill := range items {
			if _, exists := found[skill.Name]; !exists {
				found[skill.Name] = skill
			}
		}
	}
	items, err := bundledSkills()
	if err != nil {
		return nil, err
	}
	for _, skill := range items {
		if _, exists := found[skill.Name]; !exists {
			found[skill.Name] = skill
		}
	}
	out := make([]Skill, 0, len(found))
	for _, skill := range found {
		out = append(out, skill)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func discover(root, scope string) ([]Skill, error) {
	if root == "" {
		return nil, nil
	}
	if err := rejectReparse(root, ""); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Skill
	for _, entry := range entries {
		if !entry.IsDir() || !validName.MatchString(entry.Name()) {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		info, err := os.Lstat(dir)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || isReparsePoint(dir, info) {
			continue
		}
		skillPath := filepath.Join(dir, SkillFile)
		if info, err := os.Lstat(skillPath); err != nil || info.Mode()&os.ModeSymlink != 0 || isReparsePoint(skillPath, info) {
			continue
		}
		data, err := os.ReadFile(skillPath)
		if err != nil {
			continue
		}
		meta, err := parseFrontmatter(data)
		if err != nil || meta.Name != entry.Name() || strings.TrimSpace(meta.Description) == "" {
			continue
		}
		out = append(out, Skill{Name: meta.Name, Description: shortDescription(meta.Description), Scope: scope, Dir: dir})
	}
	return out, nil
}

func bundledSkills() ([]Skill, error) {
	entries, err := fs.ReadDir(bundled, "bundled")
	if err != nil {
		return nil, err
	}
	var out []Skill
	for _, entry := range entries {
		if !entry.IsDir() || !validName.MatchString(entry.Name()) {
			continue
		}
		data, err := fs.ReadFile(bundled, "bundled/"+entry.Name()+"/"+SkillFile)
		if err != nil {
			continue
		}
		meta, err := parseFrontmatter(data)
		if err != nil || meta.Name != entry.Name() {
			continue
		}
		out = append(out, Skill{Name: meta.Name, Description: shortDescription(meta.Description), Scope: ScopeBuiltin, Builtin: true})
	}
	return out, nil
}

func (m *Manager) Get(name string) (Skill, bool) {
	if m == nil {
		return Skill{}, false
	}
	items, err := m.List()
	if err != nil {
		return Skill{}, false
	}
	for _, skill := range items {
		if skill.Name == name {
			return skill, true
		}
	}
	return Skill{}, false
}

func (m *Manager) Read(name, file string) (Skill, string, error) {
	skill, ok := m.Get(name)
	if !ok {
		return Skill{}, "", fmt.Errorf("unknown skill %q", name)
	}
	file = strings.TrimSpace(file)
	if file == "" {
		file = SkillFile
	}
	if skill.Builtin {
		if file != SkillFile {
			return Skill{}, "", errors.New("bundled skills only provide SKILL.md")
		}
		data, err := fs.ReadFile(bundled, "bundled/"+name+"/"+SkillFile)
		if err != nil {
			return Skill{}, "", err
		}
		return skill, string(data), nil
	}
	path, err := safeJoin(skill.Dir, file)
	if err != nil {
		return Skill{}, "", err
	}
	if err := rejectReparse(skill.Dir, file); err != nil {
		return Skill{}, "", err
	}
	if info, err := os.Lstat(path); err == nil && (info.Mode()&os.ModeSymlink != 0 || isReparsePoint(path, info)) {
		return Skill{}, "", errors.New("skill reference must not be a symbolic link")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Skill{}, "", err
	}
	if len(data) > 1<<20 {
		return Skill{}, "", errors.New("skill reference exceeds 1 MiB")
	}
	if !utf8Text(data) {
		return Skill{}, "", errors.New("skill reference must be UTF-8 text")
	}
	return skill, string(data), nil
}

func (m *Manager) Mutate(action, name, scope, file string, content []byte) (Mutation, error) {
	if m == nil {
		return Mutation{}, errors.New("skills manager is unavailable")
	}
	if !validName.MatchString(name) {
		return Mutation{}, errors.New("skill name must use lowercase letters, digits and hyphens")
	}
	scope = strings.TrimSpace(scope)
	if scope == "" {
		scope = ScopeGlobal
	}
	root, err := m.scopeRoot(scope)
	if err != nil {
		return Mutation{}, err
	}
	if err := m.rejectScopeRoot(scope); err != nil {
		return Mutation{}, err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return Mutation{}, err
	}
	if err := m.rejectScopeRoot(scope); err != nil {
		return Mutation{}, err
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return Mutation{}, err
	}
	file = strings.TrimSpace(file)
	if file == "" {
		file = SkillFile
	}
	dir := filepath.Join(root, name)
	target, err := safeJoin(dir, file)
	if err != nil {
		return Mutation{}, err
	}
	if err := rejectReparse(root, filepath.Join(name, file)); err != nil {
		return Mutation{}, err
	}
	if info, err := os.Lstat(dir); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || isReparsePoint(dir, info) {
			return Mutation{}, errors.New("skill directory must not be a symbolic link")
		}
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil || !within(resolvedRoot, resolved) {
			return Mutation{}, errors.New("skill directory escapes the authorized scope")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return Mutation{}, err
	}
	if info, err := os.Lstat(target); err == nil && (info.Mode()&os.ModeSymlink != 0 || isReparsePoint(target, info)) {
		return Mutation{}, errors.New("skill file must not be a symbolic link")
	}
	if _, ok := m.GetBuiltin(name); ok {
		return Mutation{}, errors.New("bundled skills are read-only")
	}
	switch action {
	case "create":
		dirExists := false
		if _, err := os.Stat(dir); err == nil {
			dirExists = true
		} else if !errors.Is(err, os.ErrNotExist) {
			return Mutation{}, err
		}
		if len(content) == 0 || !utf8Text(content) {
			return Mutation{}, errors.New("skill content must be non-empty UTF-8 text")
		}
		if file == SkillFile {
			if dirExists {
				return Mutation{}, fmt.Errorf("skill %q already exists in %s scope", name, scope)
			}
			meta, err := parseFrontmatter(content)
			if err != nil {
				return Mutation{}, err
			}
			if meta.Name != name || strings.TrimSpace(meta.Description) == "" {
				return Mutation{}, errors.New("SKILL.md frontmatter name must match the skill and description must not be empty")
			}
		} else {
			if !dirExists {
				return Mutation{}, errors.New("create SKILL.md before adding reference files")
			}
			if _, err := os.Stat(filepath.Join(dir, SkillFile)); err != nil {
				return Mutation{}, errors.New("create SKILL.md before adding reference files")
			}
			if _, err := os.Stat(target); err == nil {
				return Mutation{}, fmt.Errorf("skill file %q already exists", file)
			} else if !errors.Is(err, os.ErrNotExist) {
				return Mutation{}, err
			}
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return Mutation{}, err
		}
		if err := atomicWrite(target, content); err != nil {
			return Mutation{}, err
		}
		return Mutation{Path: target, After: content, Created: true}, nil
	case "update":
		if _, err := os.Stat(dir); err != nil {
			return Mutation{}, fmt.Errorf("skill %q does not exist in %s scope", name, scope)
		}
		before, err := os.ReadFile(target)
		if err != nil {
			return Mutation{}, err
		}
		if !utf8Text(before) || len(content) == 0 || !utf8Text(content) {
			return Mutation{}, errors.New("skill content must be non-empty UTF-8 text")
		}
		if file == SkillFile {
			meta, err := parseFrontmatter(content)
			if err != nil {
				return Mutation{}, err
			}
			if meta.Name != name || strings.TrimSpace(meta.Description) == "" {
				return Mutation{}, errors.New("SKILL.md frontmatter name must match the skill and description must not be empty")
			}
		}
		if err := atomicWrite(target, content); err != nil {
			return Mutation{}, err
		}
		return Mutation{Path: target, Before: before, After: content}, nil
	case "delete":
		if _, err := os.Stat(dir); err != nil {
			return Mutation{}, fmt.Errorf("skill %q does not exist in %s scope", name, scope)
		}
		before, err := os.ReadFile(target)
		if err != nil {
			return Mutation{}, err
		}
		if file == SkillFile {
			entries, err := os.ReadDir(dir)
			if err != nil {
				return Mutation{}, err
			}
			if len(entries) == 1 && entries[0].Name() == SkillFile {
				if err := os.RemoveAll(dir); err != nil {
					return Mutation{}, err
				}
				return Mutation{Path: target, Before: before, Deleted: true}, nil
			}
		}
		if err := os.Remove(target); err != nil {
			return Mutation{}, err
		}
		return Mutation{Path: target, Before: before, Deleted: true}, nil
	default:
		return Mutation{}, errors.New("action must be read, create, update or delete")
	}
}

func (m *Manager) GetBuiltin(name string) (Skill, bool) {
	items, _ := bundledSkills()
	for _, skill := range items {
		if skill.Name == name {
			return skill, true
		}
	}
	return Skill{}, false
}

func (m *Manager) scopeRoot(scope string) (string, error) {
	switch scope {
	case ScopeProject:
		return m.ProjectRoot, nil
	case ScopeGlobal:
		return m.GlobalRoot, nil
	case ScopeBuiltin:
		return "", errors.New("bundled skills are read-only")
	default:
		return "", errors.New("scope must be global or project")
	}
}

func (m *Manager) Index() string {
	items, err := m.List()
	if err != nil || len(items) == 0 {
		return ""
	}
	var out strings.Builder
	out.WriteString("Available Agent Skills (names and short descriptions only; use the skill tool to load complete instructions on demand):\n")
	for _, skill := range items {
		fmt.Fprintf(&out, "- %s (%s): %s\n", skill.Name, skill.Scope, skill.Description)
	}
	return strings.TrimRight(out.String(), "\n")
}

func shortDescription(description string) string {
	description = strings.Join(strings.Fields(description), " ")
	if len(description) > 300 {
		cut := description[:300]
		for len(cut) > 0 && !utf8.ValidString(cut) {
			cut = cut[:len(cut)-1]
		}
		description = cut + "…"
	}
	return description
}

type frontmatter struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
}

func parseFrontmatter(data []byte) (frontmatter, error) {
	if !bytes.HasPrefix(data, []byte("---\n")) && !bytes.HasPrefix(data, []byte("---\r\n")) {
		return frontmatter{}, errors.New("SKILL.md must start with YAML frontmatter")
	}
	normalized := bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	end := bytes.Index(normalized[4:], []byte("\n---"))
	if end < 0 {
		return frontmatter{}, errors.New("SKILL.md frontmatter is not closed")
	}
	var meta frontmatter
	if err := yaml.Unmarshal(normalized[4:4+end], &meta); err != nil {
		return frontmatter{}, fmt.Errorf("invalid SKILL.md frontmatter: %w", err)
	}
	if !validName.MatchString(meta.Name) {
		return frontmatter{}, errors.New("SKILL.md name must use lowercase letters, digits and hyphens")
	}
	if strings.TrimSpace(meta.Description) == "" {
		return frontmatter{}, errors.New("SKILL.md description is required")
	}
	return meta, nil
}

func safeJoin(base, relative string) (string, error) {
	if filepath.IsAbs(relative) {
		return "", errors.New("skill file must be relative")
	}
	clean := filepath.Clean(relative)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", errors.New("skill file escapes the skill directory")
	}
	target := filepath.Join(base, clean)
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("skill file escapes the skill directory")
	}
	if resolvedBase, err := filepath.EvalSymlinks(base); err == nil {
		parent := filepath.Dir(target)
		for {
			if resolved, err := filepath.EvalSymlinks(parent); err == nil {
				inside, err := filepath.Rel(resolvedBase, resolved)
				if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
					return "", errors.New("skill file escapes through a symbolic link")
				}
				break
			}
			next := filepath.Dir(parent)
			if next == parent {
				break
			}
			parent = next
		}
	}
	return target, nil
}

// rejectScopeRoot rejects symbolic links or reparse points between the
// configured scope base and its skills root, including an ancestor such as a
// linked .featheragent directory or the skills root itself.
func (m *Manager) rejectScopeRoot(scope string) error {
	root, err := m.scopeRoot(scope)
	if err != nil {
		return err
	}
	base := ""
	switch scope {
	case ScopeProject:
		base = m.projectBase
	case ScopeGlobal:
		base = m.globalBase
	}
	if base == "" {
		return rejectReparse(root, "")
	}
	rel, err := filepath.Rel(base, root)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return errors.New("skill root escapes the authorized scope")
	}
	return rejectReparseBelow(base, rel)
}

// rejectReparse rejects any existing path component, including base, that is
// a symbolic link or Windows reparse point (such as a directory junction).
func rejectReparse(base, relative string) error {
	if info, err := os.Lstat(base); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || isReparsePoint(base, info) {
			return errors.New("skill path must not traverse symbolic links or reparse points")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return rejectReparseBelow(base, relative)
}

// rejectReparseBelow rejects any existing component of relative below base
// that is a symbolic link or reparse point.
func rejectReparseBelow(base, relative string) error {
	clean := filepath.Clean(relative)
	if clean == "." || clean == "" {
		return nil
	}
	current := base
	for _, part := range strings.Split(clean, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || isReparsePoint(current, info) {
			return errors.New("skill path must not traverse symbolic links or reparse points")
		}
	}
	return nil
}

func within(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func atomicWrite(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".featheragent-skill-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func utf8Text(data []byte) bool {
	return !bytes.Contains(data, []byte{0}) && utf8.Valid(data)
}
