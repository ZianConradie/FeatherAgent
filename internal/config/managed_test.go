package config

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestUpdateManagedPreservesLayersAndCredentialReferences(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "home"))
	work := filepath.Join(root, "work")
	if e := os.MkdirAll(work, 0700); e != nil {
		t.Fatal(e)
	}
	global := filepath.Join(root, "home", "featheragent", "config.yaml")
	if e := os.MkdirAll(filepath.Dir(global), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(global, []byte("providers:\n  base:\n    base_url: https://g.example/v1\n    api_key_env: GLOBAL_TOKEN\ncontext:\n  compact_at: 0.7\n"), 0600); e != nil {
		t.Fatal(e)
	}
	project := filepath.Join(work, ".featheragent", "config.yaml")
	if e := os.MkdirAll(filepath.Dir(project), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(project, []byte("context:\n  compact_at: 0.7\n"), 0600); e != nil {
		t.Fatal(e)
	}
	v, e := ReadManaged(work, ScopeProject)
	if e != nil {
		t.Fatal(e)
	}
	if v.Providers["base"].APIKeyEnv != "GLOBAL_TOKEN" {
		t.Fatalf("credential env missing: %+v", v)
	}
	n := 12
	patch := ManagedPatch{MaxPanes: &n, Providers: map[string]Provider{"base": {BaseURL: "https://g.example/v1", APIKeyEnv: "GLOBAL_TOKEN"}, "local": {BaseURL: "https://l.example/v1", APIKeyEnv: "LOCAL_TOKEN"}}}
	if e = UpdateManaged(work, ScopeProject, patch); e != nil {
		t.Fatal(e)
	}
	got, e := Load(work)
	if e != nil {
		t.Fatal(e)
	}
	if got.MaxPanes != n || got.Context.CompactAt != 0.7 || got.Providers["local"].APIKeyEnv != "LOCAL_TOKEN" {
		t.Fatalf("loaded config: %+v", got)
	}
	data, _ := os.ReadFile(project)
	if string(data) == "" || !contains(string(data), "compact_at") {
		t.Fatal("unrelated project yaml lost")
	}
	if contains(string(data), "secret") {
		t.Fatal("unexpected raw credential")
	}
	gdata, _ := os.ReadFile(global)
	if !contains(string(gdata), "GLOBAL_TOKEN") {
		t.Fatal("global layer changed")
	}
}
func TestUpdateManagedInvalidPatchIsAtomic(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "home"))
	work := t.TempDir()
	path := filepath.Join(work, ".featheragent", "config.yaml")
	os.MkdirAll(filepath.Dir(path), 0700)
	before := []byte("context:\n  window_tokens: 1024\n")
	os.WriteFile(path, before, 0600)
	bad := 999
	n := ManagedPatch{SubagentConcurrency: &bad}
	if e := UpdateManaged(work, ScopeProject, n); e == nil {
		t.Fatal("invalid config accepted")
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("failed update modified file")
	}
}
func TestConcurrentManagedPatchesDoNotLoseUpdates(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "home"))
	work := t.TempDir()
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			v := 2 + i
			p := ManagedPatch{}
			if i == 0 {
				p.MaxPanes = &v
			} else {
				p.SubagentConcurrency = &v
			}
			if e := UpdateManaged(work, ScopeProject, p); e != nil {
				t.Error(e)
			}
		}(i)
	}
	wg.Wait()
	cfg, e := Load(work)
	if e != nil {
		t.Fatal(e)
	}
	if cfg.MaxPanes != 2 || cfg.SubagentConcurrency != 3 {
		t.Fatalf("lost update: %+v", cfg)
	}
}
func contains(s, sub string) bool {
	return len(sub) == 0 || len(s) >= len(sub) && func() bool {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	}()
}

func TestProjectOverridesGlobalForEffectiveManagedRead(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "home"))
	work := filepath.Join(root, "p")
	if err := os.MkdirAll(work, 0700); err != nil {
		t.Fatal(err)
	}
	global := filepath.Join(root, "home", "featheragent", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(global), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(global, []byte("budget:\n  max_tokens: 100\n"), 0600); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(work, ".featheragent", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(project), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(project, []byte("budget:\n  max_tokens: 200\n"), 0600); err != nil {
		t.Fatal(err)
	}
	v, err := ReadManaged(work, ScopeProject)
	if err != nil {
		t.Fatal(err)
	}
	if v.Budget.MaxTokens != 200 {
		t.Fatalf("project precedence = %d", v.Budget.MaxTokens)
	}
	n := int64(300)
	if err = UpdateManaged(work, ScopeGlobal, ManagedPatch{Budget: &Budget{MaxTokens: n}}); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(work)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Budget.MaxTokens != 200 {
		t.Fatalf("global update overrode project: %d", cfg.Budget.MaxTokens)
	}
}

func TestReadManagedDistinguishesExplicitLayerAndInheritance(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "home"))
	work := filepath.Join(root, "work")
	if err := os.MkdirAll(work, 0700); err != nil {
		t.Fatal(err)
	}
	global := filepath.Join(root, "home", "featheragent", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(global), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(global, []byte("context:\n  window_tokens: 9000\nrtk:\n  enabled: true\nsubagent_concurrency: 3\n"), 0600); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(work, ".featheragent", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(project), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(project, []byte("context:\n  window_tokens: 0\nrtk:\n  enabled: false\nsubagent_concurrency: 0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gv, err := ReadManaged(work, ScopeGlobal)
	if err != nil {
		t.Fatal(err)
	}
	pv, err := ReadManaged(work, ScopeProject)
	if err != nil {
		t.Fatal(err)
	}
	if gv.Context.WindowTokens != 9000 || !gv.Presence["context"] {
		t.Fatalf("global explicit view: %+v", gv)
	}
	if pv.Context.WindowTokens != 0 || !pv.Presence["context"] || pv.RTK.Enabled == nil || *pv.RTK.Enabled || pv.SubagentConcurrency != 0 || !pv.Presence["subagent_concurrency"] {
		t.Fatalf("project explicit zero/false: %+v", pv)
	}
	effective, err := Load(work)
	if err != nil {
		t.Fatal(err)
	}
	if effective.Context.WindowTokens != 0 || effective.RTK.Enabled == nil || *effective.RTK.Enabled || effective.SubagentConcurrency != 0 {
		t.Fatalf("effective override not honored: %+v", effective)
	}
	if err := UpdateManaged(work, ScopeProject, ManagedPatch{Budget: &Budget{MaxTokens: 42}}); err != nil {
		t.Fatal(err)
	}
	pv, err = ReadManaged(work, ScopeProject)
	if err != nil {
		t.Fatal(err)
	}
	if pv.Context.WindowTokens != 0 || pv.RTK.Enabled == nil || *pv.RTK.Enabled || pv.Budget.MaxTokens != 42 {
		t.Fatalf("reload lost explicit values: %+v", pv)
	}
	if err := UpdateManaged(work, ScopeProject, ManagedPatch{Context: nil}); err != nil {
		t.Fatal(err)
	}
}

func TestManagedFieldPatchPreservesGroupSiblingsInheritanceAndPresence(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "home"))
	work := filepath.Join(root, "work")
	if err := os.MkdirAll(work, 0700); err != nil {
		t.Fatal(err)
	}
	global := filepath.Join(root, "home", "featheragent", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(global), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(global, []byte("web:\n  provider: ddgs\n  python: global-python\n  timeout_seconds: 21\n  cache_seconds: 18\nrtk:\n  enabled: true\n  path: /global/rtk\n"), 0600); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(work, ".featheragent", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(project), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(project, []byte("web:\n  python: project-python\n  cache_seconds: 0\nrtk:\n  enabled: false\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := UpdateManaged(work, ScopeProject, ManagedPatch{Fields: map[string]any{"web.provider": "ddgs"}}); err != nil {
		t.Fatal(err)
	}
	got, err := Load(work)
	if err != nil {
		t.Fatal(err)
	}
	if got.Web.Provider != "ddgs" || got.Web.Python != "project-python" || got.Web.TimeoutSeconds != 21 || got.Web.CacheSeconds != 0 || got.RTK.Enabled == nil || *got.RTK.Enabled {
		t.Fatalf("effective merged values: %+v %+v", got.Web, got.RTK)
	}
	view, err := ReadManaged(work, ScopeProject)
	if err != nil {
		t.Fatal(err)
	}
	if view.Explicit["web"].(map[string]any)["cache_seconds"] != 0 || view.Explicit["rtk"].(map[string]any)["enabled"] != false {
		t.Fatalf("explicit false/zero lost: %#v", view.Explicit)
	}
	if err := UpdateManaged(work, ScopeGlobal, ManagedPatch{Fields: map[string]any{"web.timeout_seconds": 31}}); err != nil {
		t.Fatal(err)
	}
	got, err = Load(work)
	if err != nil {
		t.Fatal(err)
	}
	if got.Web.TimeoutSeconds != 31 || got.Web.Python != "project-python" || got.Web.Provider != "ddgs" {
		t.Fatalf("inheritance after global reload: %+v", got.Web)
	}
}

func TestManagedWebFeatherBrowserFieldsPersistAndValidate(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "home"))
	work := filepath.Join(root, "work")
	if err := os.MkdirAll(work, 0700); err != nil {
		t.Fatal(err)
	}
	global := filepath.Join(root, "home", "featheragent", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(global), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(global, []byte("web:\n  provider: featherbrowser\n  engine: auto\n  cache_mode: persistent\n  max_chars: 12000\n"), 0600); err != nil {
		t.Fatal(err)
	}
	patch := ManagedPatch{Fields: map[string]any{
		"web.engine":                "chromium",
		"web.cache_dir":             filepath.Join(root, "cache"),
		"web.cache_mode":            "private",
		"web.offline":               true,
		"web.allow_private_network": true,
		"web.max_chars":             8000,
		"web.browser_executable":    "/opt/chromium",
	}}
	if err := UpdateManaged(work, ScopeProject, patch); err != nil {
		t.Fatal(err)
	}
	got, err := Load(work)
	if err != nil {
		t.Fatal(err)
	}
	if got.Web.Provider != "featherbrowser" || got.Web.Engine != "chromium" || got.Web.CacheDir != filepath.Join(root, "cache") ||
		got.Web.CacheMode != "private" || !got.Web.Offline || !got.Web.AllowPrivateNetwork || got.Web.MaxChars != 8000 ||
		got.Web.BrowserExecutable != "/opt/chromium" {
		t.Fatalf("merged web config = %+v", got.Web)
	}
	view, err := ReadManaged(work, ScopeProject)
	if err != nil {
		t.Fatal(err)
	}
	explicit := view.Explicit["web"].(map[string]any)
	if explicit["engine"] != "chromium" || explicit["offline"] != true || explicit["max_chars"] != 8000 {
		t.Fatalf("explicit web fields = %#v", explicit)
	}
	// Invalid managed values are rejected atomically.
	before, _ := os.ReadFile(filepath.Join(work, ".featheragent", "config.yaml"))
	if err := UpdateManaged(work, ScopeProject, ManagedPatch{Fields: map[string]any{"web.engine": "gecko"}}); err == nil {
		t.Fatal("invalid managed web engine accepted")
	}
	if err := UpdateManaged(work, ScopeProject, ManagedPatch{Fields: map[string]any{"web.offline": "yes"}}); err == nil {
		t.Fatal("invalid managed web bool accepted")
	}
	after, _ := os.ReadFile(filepath.Join(work, ".featheragent", "config.yaml"))
	if string(before) != string(after) {
		t.Fatal("invalid managed web update changed project file")
	}
}
