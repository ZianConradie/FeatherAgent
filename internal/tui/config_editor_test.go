package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/permissions"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/subagents"
)

func configEditorModel(t *testing.T, content string) (*Model, string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "user-config"))
	project := filepath.Join(root, "project")
	path := filepath.Join(project, ".featheragent", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if content != "" {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	model := New(&sessions.Runtime{Session: sessions.Metadata{WorkingDir: project}})
	return model, project
}

var (
	formEnterKey = tea.KeyMsg{Type: tea.KeyEnter}
	formDownKey  = tea.KeyMsg{Type: tea.KeyDown}
	formUpKey    = tea.KeyMsg{Type: tea.KeyUp}
	formEscKey   = tea.KeyMsg{Type: tea.KeyEsc}
)

func pressForm(m *Model, msg tea.KeyMsg) {
	m.handleFormKey(msg)
}

func selectFormRow(m *Model, index int) {
	for m.form != nil && m.form.Index < index {
		pressForm(m, formDownKey)
	}
	for m.form != nil && m.form.Index > index {
		pressForm(m, formUpKey)
	}
}

func setFormValue(m *Model, index int, value string) {
	selectFormRow(m, index)
	pressForm(m, formEnterKey)
	pressForm(m, tea.KeyMsg{Type: tea.KeyCtrlU})
	if value != "" {
		pressForm(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(value)})
	}
	pressForm(m, formEnterKey)
}

func TestProviderMenuEditsWithoutLeakingCredentialValues(t *testing.T) {
	t.Setenv("FEATHER_EDITOR_TEST_KEY", "super-secret-value")
	model, project := configEditorModel(t, `providers:
  openai:
    base_url: https://api.example/v1
    api_key_env: FEATHER_EDITOR_TEST_KEY
budget:
  max_tokens: 42
`)
	model.openProvidersOverlay()
	if model.form == nil {
		t.Fatal("providers menu did not open")
	}
	overlay := ansi.Strip(model.overlay)
	if strings.Contains(overlay, "super-secret-value") {
		t.Fatalf("provider overlay leaked a credential value: %q", overlay)
	}
	if !strings.Contains(overlay, "credential loaded") {
		t.Fatalf("provider overlay missing credential availability: %q", overlay)
	}

	// Enter the add-provider action, then edit its three fields.
	selectFormRow(model, len(model.form.Fields)-1)
	pressForm(model, formEnterKey)
	if model.form == nil || !strings.Contains(model.form.Title, "Add provider") {
		t.Fatalf("add provider form = %+v", model.form)
	}
	setFormValue(model, 0, "local")
	setFormValue(model, 1, "https://local.example/v1")
	setFormValue(model, 2, "LOCAL_KEY")
	selectFormRow(model, len(model.form.Fields))
	pressForm(model, formEnterKey)
	if model.form != nil {
		t.Fatalf("save did not close the form: %q", model.form.Status)
	}
	if !strings.Contains(model.status, "saved") {
		t.Fatalf("status = %q", model.status)
	}

	reloaded, err := config.Load(project)
	if err != nil {
		t.Fatal(err)
	}
	local, ok := reloaded.Providers["local"]
	if !ok || local.BaseURL != "https://local.example/v1" || local.APIKeyEnv != "LOCAL_KEY" {
		t.Fatalf("saved provider = %+v, ok=%v", local, ok)
	}
	if reloaded.Providers["openai"].APIKeyEnv != "FEATHER_EDITOR_TEST_KEY" {
		t.Fatalf("existing provider was overwritten: %+v", reloaded.Providers)
	}
	if reloaded.Budget.MaxTokens != 42 {
		t.Fatalf("unrelated configuration was overwritten: %+v", reloaded.Budget)
	}
}

func TestProviderMenuPreventsRemovingReferencedProvider(t *testing.T) {
	model, project := configEditorModel(t, `providers:
  openai:
    base_url: https://api.example/v1
    api_key_env: TEST_KEY
  spare:
    base_url: https://spare.example/v1
    api_key_env: SPARE_KEY
models:
  main: main
subagents:
  main:
    model: main-model
    description: Main model
    provider: openai
`)
	model.openProvidersOverlay()
	if model.form == nil {
		t.Fatal("providers menu did not open")
	}
	// Remove the referenced provider.
	selectFormRow(model, 0)
	pressForm(model, formEnterKey)
	selectFormRow(model, 3)
	pressForm(model, formEnterKey)
	if model.form == nil || !strings.Contains(model.form.Status, "used by model profile") {
		t.Fatalf("referenced removal status = %+v", model.form)
	}
	pressForm(model, formEscKey)

	// An unreferenced provider can be removed.
	model.openProvidersOverlay()
	selectFormRow(model, 1)
	pressForm(model, formEnterKey)
	selectFormRow(model, 3)
	pressForm(model, formEnterKey)
	if model.form != nil {
		t.Fatalf("removal did not close the form: %q", model.form.Status)
	}
	if !strings.Contains(model.status, "removed") {
		t.Fatalf("status = %q", model.status)
	}
	reloaded, err := config.Load(project)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reloaded.Providers["spare"]; ok {
		t.Fatal("unreferenced provider was not removed")
	}
	if _, ok := reloaded.Providers["openai"]; !ok {
		t.Fatal("referenced provider was removed")
	}
}

func TestSettingsMenuValidatesAndAppliesChanges(t *testing.T) {
	model, project := configEditorModel(t, `providers:
  openai:
    base_url: https://api.example/v1
    api_key_env: TEST_KEY
context:
  window_tokens: 128000
budget:
  max_tokens: 10
web:
  provider: ddgs
  timeout_seconds: 15
rtk:
  path: /opt/rtk
  enabled: false
permissions:
  mode: manual
subagent_concurrency: 2
`)
	model.permissions = permissions.New(permissions.ModeManual)
	model.openSettingsOverlay()
	if model.form == nil {
		t.Fatal("settings menu did not open")
	}
	if model.form.Fields[12].Value != "8" {
		t.Fatalf("default pane setting = %q", model.form.Fields[12].Value)
	}
	overlay := ansi.Strip(model.overlay)
	if !strings.Contains(overlay, "(restart)") || !strings.Contains(overlay, "(immediate)") {
		t.Fatalf("settings overlay does not distinguish restart vs immediate: %q", overlay)
	}

	// Escape discards an in-progress edit without saving it.
	selectFormRow(model, 0)
	pressForm(model, formEnterKey)
	pressForm(model, tea.KeyMsg{Type: tea.KeyCtrlU})
	pressForm(model, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("999")})
	pressForm(model, formEscKey)
	if model.form == nil || model.form.Editing || model.form.Fields[0].Value != "128000" {
		t.Fatalf("escape did not discard the edit: %+v", model.form)
	}

	setFormValue(model, 0, "64000")
	setFormValue(model, 11, "99")
	setFormValue(model, 12, "32")
	selectFormRow(model, len(model.form.Fields))
	pressForm(model, formEnterKey)
	if model.form == nil || !strings.Contains(model.form.Status, "subagent_concurrency") {
		t.Fatalf("invalid save was not reported: %+v", model.form)
	}
	reloaded, err := config.Load(project)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Context.WindowTokens != 128000 {
		t.Fatalf("invalid save changed the config: %+v", reloaded.Context)
	}

	setFormValue(model, 11, "4")
	setFormValue(model, 12, "12")
	setFormValue(model, 10, "plan")
	selectFormRow(model, len(model.form.Fields))
	pressForm(model, formEnterKey)
	if model.form != nil {
		t.Fatalf("save did not close the form: %q", model.form.Status)
	}
	if !strings.Contains(model.status, "restart") {
		t.Fatalf("status does not mention restart: %q", model.status)
	}
	if model.permissions.Mode() != permissions.ModePlan {
		t.Fatalf("permission mode was not applied immediately: %s", model.permissions.Mode())
	}

	reloaded, err = config.Load(project)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Context.WindowTokens != 64000 || reloaded.SubagentConcurrency != 4 || reloaded.MaxPanes != 12 {
		t.Fatalf("saved settings = context %d concurrency %d", reloaded.Context.WindowTokens, reloaded.SubagentConcurrency)
	}
	if reloaded.Permissions.Mode != "plan" || reloaded.RTK.Path != "/opt/rtk" || reloaded.RTKEnabled() {
		t.Fatalf("saved settings = %+v %+v", reloaded.Permissions, reloaded.RTK)
	}
	if reloaded.Budget.MaxTokens != 10 || reloaded.Web.TimeoutSeconds != 15 {
		t.Fatalf("unrelated settings were overwritten: %+v %+v", reloaded.Budget, reloaded.Web)
	}
}

func TestGoalSettingsLoadEditValidateAndSave(t *testing.T) {
	model, project := configEditorModel(t, `context:
  window_tokens: 128000
budget:
  max_tokens: 10
`)
	model.openSettingsOverlay()
	if model.form == nil || model.form.Fields[13].Value != "" || model.form.Fields[14].Value != "0" {
		t.Fatalf("goal defaults = %+v", model.form)
	}
	setFormValue(model, 13, "judge-profile")
	setFormValue(model, 14, "-1")
	selectFormRow(model, len(model.form.Fields))
	pressForm(model, formEnterKey)
	if model.form == nil || !strings.Contains(model.form.Status, "must not be negative") {
		t.Fatalf("negative rounds not rejected: %+v", model.form)
	}
	if reloaded, err := config.Load(project); err != nil || reloaded.Goal.JudgeModel != "" || reloaded.Budget.MaxTokens != 10 {
		t.Fatalf("invalid save changed config: %+v, err=%v", reloaded, err)
	}
	setFormValue(model, 14, "5")
	selectFormRow(model, len(model.form.Fields))
	pressForm(model, formEnterKey)
	if model.form != nil {
		t.Fatalf("save failed: %s", model.form.Status)
	}
	reloaded, err := config.Load(project)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Goal.JudgeModel != "judge-profile" || reloaded.Goal.MaxRounds != 5 || reloaded.Context.WindowTokens != 128000 || reloaded.Budget.MaxTokens != 10 {
		t.Fatalf("saved config = %+v", reloaded)
	}
}

func TestGoalSettingsManagedPatchPersistsOnlyEditedGoalFields(t *testing.T) {
	for _, tc := range []struct {
		name       string
		model      string
		rounds     string
		wantModel  string
		wantRounds int
	}{
		{name: "judge model only", model: "judge-profile", wantModel: "judge-profile"},
		{name: "rounds only", rounds: "3", wantRounds: 3},
		{name: "both", model: "judge-profile", rounds: "3", wantModel: "judge-profile", wantRounds: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model, project := configEditorModel(t, `context:
  window_tokens: 128000
budget:
  max_tokens: 10
`)
			store := sessions.NewStore(filepath.Join(t.TempDir(), "sessions"))
			g, err := gateway.New(gateway.Options{Store: store})
			if err != nil {
				t.Fatal(err)
			}
			defer g.Shutdown()
			runtime, err := g.Create(context.Background(), project)
			if err != nil {
				t.Fatal(err)
			}
			model.executionAPI = client.NewGatewayAdapter(g, store)
			model.executionSession = runtime.Session.ID
			model.openSettingsOverlay()
			goalModelIndex, goalRoundsIndex := goalSettingsFieldIndices(model.form)
			if goalModelIndex != 14 || goalRoundsIndex != 15 {
				t.Fatalf("gateway goal field indices = %d, %d", goalModelIndex, goalRoundsIndex)
			}
			if tc.model != "" {
				setFormValue(model, goalModelIndex, tc.model)
			}
			if tc.rounds != "" {
				setFormValue(model, goalRoundsIndex, tc.rounds)
			}
			selectFormRow(model, len(model.form.Fields))
			pressForm(model, formEnterKey)
			if model.form != nil {
				t.Fatalf("managed save failed: %s", model.form.Status)
			}
			view, err := model.executionAPI.Config(context.Background(), runtime.Session.ID, gateway.ConfigProject)
			if err != nil {
				t.Fatal(err)
			}
			if view.Layer.Goal.JudgeModel != tc.wantModel || view.Layer.Goal.MaxRounds != tc.wantRounds {
				t.Fatalf("managed goal config = %+v", view.Layer.Goal)
			}
			if content, err := os.ReadFile(filepath.Join(project, ".featheragent", "config.yaml")); err != nil || !strings.Contains(string(content), "window_tokens: 128000") || !strings.Contains(string(content), "max_tokens: 10") {
				t.Fatalf("managed goal edit changed local settings: %s, err=%v", content, err)
			}
		})
	}
}

func TestConfigMenusBlockSavingWhileSubagentsActive(t *testing.T) {
	model, project := configEditorModel(t, `providers:
  openai:
    base_url: https://api.example/v1
    api_key_env: TEST_KEY
context:
  window_tokens: 1000
`)
	manager := subagents.NewManager(subagents.Options{
		Profiles:      map[string]subagents.Profile{"worker": {Description: "worker"}},
		MaxConcurrent: 1,
		Factory: func(subagents.Profile, string) (subagents.WorkerDeps, error) {
			return subagents.WorkerDeps{Runtime: agent.Runtime{Provider: blockingProvider{}}}, nil
		},
	})
	t.Cleanup(func() { _ = manager.Close() })
	model.subagents = manager
	worker, err := manager.Delegate("worker", "hold configuration", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(worker.Cancel)

	model.openSettingsOverlay()
	setFormValue(model, 0, "999")
	selectFormRow(model, len(model.form.Fields))
	pressForm(model, formEnterKey)
	if model.form == nil || !strings.Contains(model.form.Status, "active subagent") {
		t.Fatalf("active-subagent save was not blocked: %+v", model.form)
	}
	pressForm(model, formEscKey)
	reloaded, err := config.Load(project)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Context.WindowTokens != 1000 {
		t.Fatalf("active-subagent save changed the config: %+v", reloaded.Context)
	}

	model.openProvidersOverlay()
	selectFormRow(model, 0)
	pressForm(model, formEnterKey)
	selectFormRow(model, 3)
	pressForm(model, formEnterKey)
	if model.form == nil || !strings.Contains(model.form.Status, "active subagent") {
		t.Fatalf("active-subagent provider removal was not blocked: %+v", model.form)
	}
	reloaded, err = config.Load(project)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reloaded.Providers["openai"]; !ok {
		t.Fatal("active-subagent removal deleted the provider")
	}
}

func TestConfigMenusBlockSavingDuringActiveTurn(t *testing.T) {
	model, project := configEditorModel(t, `providers:
  openai:
    base_url: https://api.example/v1
    api_key_env: TEST_KEY
context:
  window_tokens: 1000
`)
	model.turnActive = true
	model.openSettingsOverlay()
	if model.form == nil {
		t.Fatal("settings menu did not open")
	}
	setFormValue(model, 0, "999")
	selectFormRow(model, len(model.form.Fields))
	pressForm(model, formEnterKey)
	if model.form == nil || !strings.Contains(model.form.Status, "wait for the active turn") {
		t.Fatalf("active-turn save was not blocked: %+v", model.form)
	}
	pressForm(model, formEscKey)
	reloaded, err := config.Load(project)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Context.WindowTokens != 1000 {
		t.Fatalf("active-turn save changed the config: %+v", reloaded.Context)
	}

	model.openProvidersOverlay()
	selectFormRow(model, 0)
	pressForm(model, formEnterKey)
	selectFormRow(model, 3)
	pressForm(model, formEnterKey)
	if model.form == nil || !strings.Contains(model.form.Status, "wait for the active turn") {
		t.Fatalf("active-turn provider removal was not blocked: %+v", model.form)
	}
	reloaded, err = config.Load(project)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reloaded.Providers["openai"]; !ok {
		t.Fatal("active-turn removal deleted the provider")
	}
}

func TestClientSettingsLayerScopeInheritanceAndNotifications(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "home"))
	store := sessions.NewStore(filepath.Join(root, "sessions"))
	g, err := gateway.New(gateway.Options{Store: store})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Shutdown()
	workDir := filepath.Join(root, "project")
	if err := os.MkdirAll(workDir, 0700); err != nil {
		t.Fatal(err)
	}
	runtime, err := g.Create(context.Background(), workDir)
	if err != nil {
		t.Fatal(err)
	}
	api := client.NewGatewayAdapter(g, store)
	m, err := NewClientModel(api, runtime.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer m.CloseClient()
	globalWindow := 10000
	projectWindow := 20000
	globalCost := float64(1.5)
	if err = config.UpdateManaged(runtime.Session.WorkingDir, config.ScopeGlobal, config.ManagedPatch{Context: &config.Context{WindowTokens: globalWindow}, Budget: &config.Budget{MaxCostUSD: globalCost}}); err != nil {
		t.Fatal(err)
	}
	if err = config.UpdateManaged(runtime.Session.WorkingDir, config.ScopeProject, config.ManagedPatch{Context: &config.Context{WindowTokens: projectWindow}, RTK: &config.RTK{Enabled: boolPtr(false)}}); err != nil {
		t.Fatal(err)
	}
	other, err := NewClientModel(api, runtime.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer other.CloseClient()
	m.openSettingsOverlay()
	if m.form == nil || m.form.Fields[0].Value != "20000" || !strings.Contains(m.form.Fields[1].Note, "inherited") {
		t.Fatalf("project form values=%+v", m.form)
	}
	selectFormRow(m, 13)
	pressForm(m, formEnterKey)
	if m.form.Scope != gateway.ConfigGlobal || m.form.Fields[0].Value != "10000" || m.form.Fields[7].Value != "auto" {
		t.Fatalf("global layer not loaded: %+v", m.form)
	}
	setFormValue(m, 0, "12000")
	selectFormRow(m, 13)
	pressForm(m, formEnterKey) // switching discards pending global edit
	setFormValue(m, 0, "22000")
	selectFormRow(m, len(m.form.Fields))
	pressForm(m, formEnterKey)
	if m.form != nil {
		t.Fatalf("save failed: %s", m.form.Status)
	}
	gv, err := api.Config(context.Background(), runtime.Session.ID, gateway.ConfigGlobal)
	if err != nil {
		t.Fatal(err)
	}
	pv, err := api.Config(context.Background(), runtime.Session.ID, gateway.ConfigProject)
	if err != nil {
		t.Fatal(err)
	}
	if gv.Layer.Context.WindowTokens != globalWindow || gv.Layer.Budget.MaxCostUSD != globalCost || pv.Layer.Context.WindowTokens != 22000 || pv.Layer.RTK.Enabled == nil || *pv.Layer.RTK.Enabled {
		t.Fatalf("layer persistence global=%+v project=%+v", gv.Layer, pv.Layer)
	}
	if pv.Context.WindowTokens != 22000 {
		t.Fatalf("effective project precedence not applied: %+v", pv.Context)
	}
	if pv.Layer.Explicit["context"].(map[string]any)["window_tokens"] != 22000 {
		t.Fatalf("edited project field not explicit: %#v", pv.Layer.Explicit)
	}
	if _, exists := pv.Layer.Explicit["budget"]; exists {
		t.Fatalf("inherited budget materialized by unrelated context edit: %#v", pv.Layer.Explicit["budget"])
	}
	// Updating a global sibling later must remain visible through inherited project fields.
	newGlobalCost := float64(2.5)
	if err = config.UpdateManaged(runtime.Session.WorkingDir, config.ScopeGlobal, config.ManagedPatch{Fields: map[string]any{"budget.max_cost_usd": newGlobalCost}}); err != nil {
		t.Fatal(err)
	}
	pv, err = api.Config(context.Background(), runtime.Session.ID, gateway.ConfigProject)
	if err != nil {
		t.Fatal(err)
	}
	if pv.Budget.MaxCostUSD != newGlobalCost {
		t.Fatalf("project stopped inheriting global budget: %+v", pv.Budget)
	}
	found := false
	deadline := time.After(2 * time.Second)
	for !found {
		select {
		case ev := <-other.attachment.Events:
			if ev.Event.Type == "config.changed" {
				found = true
			}
		case <-deadline:
			t.Fatal("attached client missed configuration notification")
		}
	}
	if !found {
		t.Fatal("attached client missed configuration notification")
	}
	if !strings.Contains(m.status, "restart") {
		t.Fatalf("restart notification=%q", m.status)
	}
}
func boolPtr(v bool) *bool { return &v }

func TestClientProvidersOverlayUsesClientAPIAndHealthPassively(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "home"))
	t.Setenv("FEATHER_PROVIDER_TOKEN", "secret-value")
	store := sessions.NewStore(filepath.Join(root, "sessions"))
	g, err := gateway.New(gateway.Options{Store: store})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Shutdown()
	dir := filepath.Join(root, "project")
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	runtime, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = config.UpdateManaged(dir, config.ScopeGlobal, config.ManagedPatch{Providers: map[string]config.Provider{"base": {BaseURL: "https://global.example/v1", APIKeyEnv: "FEATHER_PROVIDER_TOKEN"}}}); err != nil {
		t.Fatal(err)
	}
	api := client.NewGatewayAdapter(g, store)
	m, err := NewClientModel(api, runtime.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer m.CloseClient()
	before, err := api.ProviderHealth(context.Background(), runtime.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	m.openProvidersOverlay()
	if !strings.Contains(m.overlay, "unknown") && !strings.Contains(m.overlay, "credential available") {
		t.Fatalf("passive provider status missing: %q", m.overlay)
	}
	if strings.Contains(m.overlay, "secret-value") {
		t.Fatal("secret leaked")
	}
	// Add provider via client and confirm it does not replace inherited provider.
	selectFormRow(m, len(m.form.Fields)-1)
	pressForm(m, formEnterKey)
	setFormValue(m, 0, "local")
	setFormValue(m, 1, "https://local.example/v1")
	setFormValue(m, 2, "LOCAL_ENV")
	selectFormRow(m, len(m.form.Fields))
	pressForm(m, formEnterKey)
	if m.form != nil {
		t.Fatalf("save: %s", m.form.Status)
	}
	view, err := api.Config(context.Background(), runtime.Session.ID, gateway.ConfigProject)
	if err != nil {
		t.Fatal(err)
	}
	if view.Providers["base"].BaseURL != "https://global.example/v1" || view.Providers["local"].BaseURL != "https://local.example/v1" {
		t.Fatalf("provider inheritance lost: %+v", view.Providers)
	}
	after, err := api.ProviderHealth(context.Background(), runtime.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Providers) != len(before.Providers)+1 {
		t.Fatalf("provider health report %d before %d", len(after.Providers), len(before.Providers))
	}
	if !strings.Contains(m.status, "restart") {
		t.Fatalf("restart notice %q", m.status)
	}
}

func TestWebFeatherBrowserSettingsLoadValidateAndSave(t *testing.T) {
	model, project := configEditorModel(t, `web:
  provider: featherbrowser
  timeout_seconds: 15
  cache_seconds: 30
`)
	model.openSettingsOverlay()
	if model.form == nil {
		t.Fatal("settings menu did not open")
	}
	if got := len(model.form.Fields); got != 22 {
		t.Fatalf("settings field count = %d, want 22", got)
	}
	for i, label := range []string{
		"Web engine (auto/http/chromium)",
		"Web cache directory",
		"Web cache mode (persistent/private/stateless)",
		"Web offline (true/false)",
		"Web allow private network (true/false)",
		"Web default max chars",
		"Web browser executable",
	} {
		if model.form.Fields[15+i].Label != label {
			t.Fatalf("field %d label = %q, want %q", 15+i, model.form.Fields[15+i].Label, label)
		}
	}
	// Invalid engine and boolean values are rejected atomically.
	setFormValue(model, 15, "gecko")
	selectFormRow(model, len(model.form.Fields))
	pressForm(model, formEnterKey)
	if model.form == nil || !strings.Contains(model.form.Status, "web.engine") {
		t.Fatalf("invalid engine status = %+v", model.form)
	}
	setFormValue(model, 15, "chromium")
	setFormValue(model, 16, filepath.Join(project, "cache"))
	setFormValue(model, 17, "private")
	setFormValue(model, 18, "maybe")
	selectFormRow(model, len(model.form.Fields))
	pressForm(model, formEnterKey)
	if model.form == nil || !strings.Contains(model.form.Status, "web offline must be true or false") {
		t.Fatalf("invalid boolean status = %+v", model.form)
	}
	if loaded, err := config.Load(project); err != nil || loaded.Web.Engine == "chromium" || loaded.Web.Offline {
		t.Fatalf("invalid save changed config: %+v, err=%v", loaded.Web, err)
	}
	setFormValue(model, 18, "true")
	setFormValue(model, 19, "true")
	setFormValue(model, 20, "9000")
	setFormValue(model, 21, "/opt/chromium")
	selectFormRow(model, len(model.form.Fields))
	pressForm(model, formEnterKey)
	if model.form != nil {
		t.Fatalf("save failed: %s", model.form.Status)
	}
	reloaded, err := config.Load(project)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Web.Engine != "chromium" || reloaded.Web.CacheDir != filepath.Join(project, "cache") ||
		reloaded.Web.CacheMode != "private" || !reloaded.Web.Offline || !reloaded.Web.AllowPrivateNetwork ||
		reloaded.Web.MaxChars != 9000 || reloaded.Web.BrowserExecutable != "/opt/chromium" {
		t.Fatalf("saved web settings = %+v", reloaded.Web)
	}
	if reloaded.Web.Provider != "featherbrowser" || reloaded.Web.TimeoutSeconds != 15 || reloaded.Web.CacheSeconds != 30 {
		t.Fatalf("unrelated web settings overwritten: %+v", reloaded.Web)
	}
}
