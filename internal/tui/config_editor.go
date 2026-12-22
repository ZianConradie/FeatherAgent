package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/permissions"
	"github.com/featheragent/featheragent/internal/subagents"
)

// formField is one row in an interactive configuration overlay. Editable rows
// open an inline text buffer; action rows run a callback.
type formField struct {
	Label    string
	Value    string
	Note     string
	Editable bool
	Run      func(*overlayForm) error
}

// overlayForm is a small keyboard-driven editor rendered through the existing
// overlay plumbing. Nothing is persisted until Save runs, so Esc discards all
// edits. Values are validated by the save callback before any write.
type overlayForm struct {
	Scope     gateway.ConfigScope
	Baseline  []string
	Title     string
	Help      string
	Fields    []formField
	Index     int
	Editing   bool
	Buffer    string
	Status    string
	SaveLabel string
	Save      func(*overlayForm) (string, error)
}

func (f *overlayForm) render() string {
	var out strings.Builder
	out.WriteString(f.Title)
	if f.Help != "" {
		out.WriteString("\n")
		out.WriteString(dimStyle.Render(f.Help))
	}
	out.WriteString("\n\n")
	for i, field := range f.Fields {
		selected := i == f.Index
		prefix := "  "
		if selected {
			prefix = "> "
		}
		var line string
		switch {
		case field.Editable && selected && f.Editing:
			line = prefix + field.Label + ": " + f.Buffer + "█"
		case field.Editable:
			line = prefix + field.Label + ": " + field.Value
		default:
			line = prefix + field.Label
			if field.Value != "" {
				line += "  " + field.Value
			}
		}
		if field.Note != "" {
			line += "  (" + field.Note + ")"
		}
		if selected {
			line = selectedStyle.Render(line)
		}
		out.WriteString(line)
		out.WriteString("\n")
	}
	if f.SaveLabel != "" {
		line := "  " + f.SaveLabel
		if f.Index == len(f.Fields) {
			line = selectedStyle.Render("> " + f.SaveLabel)
		}
		out.WriteString(line)
		out.WriteString("\n")
	}
	out.WriteString("\n")
	if f.Editing {
		out.WriteString("type a value · Enter confirm · Esc discard · Ctrl+U clear")
	} else {
		out.WriteString("↑/↓ select · Enter edit or run · Esc cancel")
	}
	if f.Status != "" {
		out.WriteString("\n")
		out.WriteString(f.Status)
	}
	return out.String()
}

// configMutationBlocked explains why configuration cannot change right now.
// Both the parent turn and running subagents may hold config-derived state, so
// mutations wait for them to finish instead of being applied underneath them.
func (m *Model) configMutationBlocked() string {
	if m.turnActive {
		return "wait for the active turn before changing configuration"
	}
	manager := m.subagents
	if manager == nil && m.runtime != nil {
		manager, _ = m.runtime.Subagents.(*subagents.Manager)
	}
	if manager != nil && manager.Active() > 0 {
		return fmt.Sprintf("wait for %d active subagent(s) before changing configuration", manager.Active())
	}
	return ""
}

func (m *Model) openForm(form *overlayForm) {
	m.form = form
	m.overlayOptions = nil
	m.overlayApply = nil
	m.overlayTitle = ""
	m.overlay = form.render()
}

func (m *Model) closeForm() {
	m.form = nil
	m.overlay = ""
}

// handleFormKey drives the inline form. Escape cancels without saving, Enter
// edits a value or runs the selected action, and arrows move the selection.
func (m *Model) handleFormKey(msg tea.KeyMsg) tea.Cmd {
	form := m.form
	if form == nil {
		return nil
	}
	key := msg.String()
	if form.Editing {
		switch key {
		case "esc":
			form.Editing = false
			form.Buffer = ""
			form.Status = ""
		case "enter":
			form.Fields[form.Index].Value = strings.TrimSpace(form.Buffer)
			form.Editing = false
			form.Buffer = ""
			form.Status = ""
		case "backspace":
			if form.Buffer != "" {
				runes := []rune(form.Buffer)
				form.Buffer = string(runes[:len(runes)-1])
			}
		case "ctrl+u":
			form.Buffer = ""
		case "ctrl+c":
			m.closeForm()
			return tea.Quit
		default:
			if len(msg.Runes) > 0 {
				form.Buffer += string(msg.Runes)
			}
		}
		m.overlay = form.render()
		return nil
	}
	switch key {
	case "esc":
		m.closeForm()
	case "up", "shift+tab":
		if form.Index > 0 {
			form.Index--
		}
	case "down", "tab":
		last := len(form.Fields) - 1
		if form.SaveLabel != "" {
			last++
		}
		if form.Index < last {
			form.Index++
		}
	case "enter":
		if form.Index == len(form.Fields) && form.SaveLabel != "" {
			if blocked := m.configMutationBlocked(); blocked != "" {
				form.Status = blocked
				break
			}
			note, err := form.Save(form)
			if err != nil {
				form.Status = err.Error()
				break
			}
			m.closeForm()
			m.status = note
			return nil
		}
		field := form.Fields[form.Index]
		if field.Run != nil {
			if err := field.Run(form); err != nil {
				form.Status = err.Error()
			}
		} else if field.Editable {
			form.Editing = true
			form.Buffer = field.Value
			form.Status = ""
		}
	}
	if m.form == nil {
		return nil
	}
	m.overlay = form.render()
	return nil
}

// openProvidersOverlay lists configured providers with credential
// availability and opens the editor for add, edit and remove actions. Secret
// credential values are never read or displayed.
func (m *Model) openProvidersOverlay() {
	cfg, err := config.Load(m.workingDir())
	if m.executionAPI != nil {
		view, e := m.executionAPI.Config(context.Background(), m.executionSession, gateway.ConfigProject)
		if e != nil {
			err = e
		} else {
			cfg.Providers = view.Providers
		}
	}
	if err != nil {
		m.overlay = "Providers: " + err.Error()
		return
	}
	healthText := ""
	if m.executionAPI != nil {
		report, e := m.executionAPI.ProviderHealth(context.Background(), m.executionSession)
		if e == nil {
			var lines []string
			for _, h := range report.Providers {
				lines = append(lines, fmt.Sprintf("%s: %s · credential %s", h.Provider, h.Connection, map[bool]string{true: "available", false: "missing"}[h.CredentialAvailable]))
			}
			healthText = strings.Join(lines, "\n")
		}
	}
	names := make([]string, 0, len(cfg.Providers))
	for name := range cfg.Providers {
		names = append(names, name)
	}
	sort.Strings(names)
	fields := make([]formField, 0, len(names)+1)
	for _, name := range names {
		provider := cfg.Providers[name]
		env := provider.APIKeyEnv
		if env == "" {
			env = "no api_key_env"
		}
		credential := "no credential"
		if provider.APIKeyEnv != "" {
			if value, ok := os.LookupEnv(provider.APIKeyEnv); ok && value != "" {
				credential = "credential loaded"
			} else {
				credential = "credential missing"
			}
		}
		value := provider.BaseURL + " · env " + env + " · " + credential
		providerName := name
		fields = append(fields, formField{
			Label: name,
			Value: value,
			Run:   func(*overlayForm) error { m.openProviderEditor(providerName); return nil },
		})
	}
	fields = append(fields, formField{
		Label: "+ Add provider",
		Run:   func(*overlayForm) error { m.openProviderEditor(""); return nil },
	})
	m.openForm(&overlayForm{
		Title:  "Providers",
		Help:   "Credentials are read from the named environment variable; secret values are never stored or displayed.",
		Fields: fields,
	})
	if healthText != "" {
		m.overlay = "Providers\n" + healthText + "\n\n" + m.overlay
	}
}

// openProviderEditor edits one provider, or adds a new one when name is empty.
func (m *Model) openProviderEditor(name string) {
	cfg, err := config.Load(m.workingDir())
	if m.executionAPI != nil {
		view, e := m.executionAPI.Config(context.Background(), m.executionSession, gateway.ConfigProject)
		if e != nil {
			err = e
		} else {
			cfg.Providers = view.Providers
		}
	}
	if err != nil {
		if m.form != nil {
			m.form.Status = err.Error()
		} else {
			m.overlay = "Providers: " + err.Error()
		}
		return
	}
	existing, exists := cfg.Providers[name]
	title := "Add provider"
	if exists {
		title = "Edit provider " + name
	}
	fields := []formField{
		{Label: "Name", Value: name, Editable: true},
		{Label: "Base URL", Value: existing.BaseURL, Editable: true},
		{Label: "API key env", Value: existing.APIKeyEnv, Editable: true},
	}
	if exists {
		fields = append(fields, formField{
			Label: "Remove provider",
			Run: func(*overlayForm) error {
				if blocked := m.configMutationBlocked(); blocked != "" {
					return errors.New(blocked)
				}
				current, err := config.Load(m.workingDir())
				if m.executionAPI != nil {
					view, e := m.executionAPI.Config(context.Background(), m.executionSession, gateway.ConfigProject)
					if e != nil {
						err = e
					} else {
						current.Providers = view.Providers
					}
				}
				if err != nil {
					return err
				}
				providers := make(map[string]config.Provider, len(current.Providers))
				for providerName, provider := range current.Providers {
					providers[providerName] = provider
				}
				delete(providers, name)
				if m.executionAPI != nil {
					if err := m.executionAPI.UpdateConfig(context.Background(), m.executionSession, client.ConfigUpdate{Scope: gateway.ConfigProject, Patch: config.ManagedPatch{ProviderChanges: map[string]*config.Provider{name: nil}}}); err != nil {
						return configUpdateError(err)
					}
				} else if err := config.SaveProviders(m.workingDir(), providers); err != nil {
					return err
				}
				m.closeForm()
				m.status = "provider " + name + " removed · restart required"
				return nil
			},
		})
	}
	form := &overlayForm{
		Title:     title,
		Help:      "Only the environment variable name is stored. Values are validated before saving.",
		Fields:    fields,
		SaveLabel: "Save provider",
	}
	form.Save = func(form *overlayForm) (string, error) {
		newName := strings.TrimSpace(form.Fields[0].Value)
		baseURL := strings.TrimSpace(form.Fields[1].Value)
		apiKeyEnv := strings.TrimSpace(form.Fields[2].Value)
		if newName == "" {
			return "", errors.New("provider name is required")
		}
		current, err := config.Load(m.workingDir())
		if m.executionAPI != nil {
			view, e := m.executionAPI.Config(context.Background(), m.executionSession, gateway.ConfigProject)
			if e != nil {
				err = e
			} else {
				current.Providers = view.Providers
			}
		}
		if err != nil {
			return "", err
		}
		providers := make(map[string]config.Provider, len(current.Providers)+1)
		for providerName, provider := range current.Providers {
			providers[providerName] = provider
		}
		if newName != name {
			if _, taken := providers[newName]; taken {
				return "", fmt.Errorf("provider %q already exists", newName)
			}
			delete(providers, name)
		}
		providers[newName] = config.Provider{BaseURL: baseURL, APIKeyEnv: apiKeyEnv}
		if m.executionAPI != nil {
			if err := m.executionAPI.UpdateConfig(context.Background(), m.executionSession, client.ConfigUpdate{Scope: gateway.ConfigProject, Patch: config.ManagedPatch{ProviderChanges: providerChanges(name, newName, config.Provider{BaseURL: baseURL, APIKeyEnv: apiKeyEnv})}}); err != nil {
				return "", configUpdateError(err)
			}
		} else if err := config.SaveProviders(m.workingDir(), providers); err != nil {
			return "", err
		}
		return "provider " + newName + " saved · restart required", nil
	}
	m.openForm(form)
}

const (
	noteImmediate = "immediate"
	noteRestart   = "restart"
)

func effectiveMaxPanes(value int) int {
	if value == 0 {
		return DefaultMaxPanes
	}
	return value
}

// openSettingsOverlay presents the editable application settings. Saving
// validates every value first; only the permission mode is applied live.
func providerChanges(oldName, newName string, p config.Provider) map[string]*config.Provider {
	changes := map[string]*config.Provider{newName: &p}
	if oldName != "" && oldName != newName {
		changes[oldName] = nil
	}
	return changes
}

func (m *Model) openSettingsOverlay() {
	scope := gateway.ConfigProject
	cfg, err := config.Load(m.workingDir())
	var view client.Config
	if m.executionAPI != nil {
		view, err = m.executionAPI.Config(context.Background(), m.executionSession, scope)
		if err == nil {
			cfg = settingsLayerConfig(view.Layer)
		}
	}
	if err != nil {
		m.overlay = "Settings: " + err.Error()
		return
	}
	rtkEnabled := "auto"
	if cfg.RTK.Enabled != nil {
		rtkEnabled = "off"
		if *cfg.RTK.Enabled {
			rtkEnabled = "on"
		}
	}
	fields := []formField{
		{Label: "Context window tokens", Value: strconv.Itoa(cfg.Context.WindowTokens), Editable: true, Note: noteRestart},
		{Label: "Budget max tokens", Value: strconv.FormatInt(cfg.Budget.MaxTokens, 10), Editable: true, Note: noteRestart},
		{Label: "Budget max cost USD", Value: strconv.FormatFloat(cfg.Budget.MaxCostUSD, 'g', -1, 64), Editable: true, Note: noteRestart},
		{Label: "Web provider", Value: cfg.Web.Provider, Editable: true, Note: noteRestart},
		{Label: "Web python", Value: cfg.Web.Python, Editable: true, Note: noteRestart},
		{Label: "Web timeout seconds", Value: strconv.Itoa(cfg.Web.TimeoutSeconds), Editable: true, Note: noteRestart},
		{Label: "Web cache seconds", Value: strconv.Itoa(cfg.Web.CacheSeconds), Editable: true, Note: noteRestart},
		{Label: "RTK enabled (auto/on/off)", Value: rtkEnabled, Editable: true, Note: noteRestart},
		{Label: "RTK path", Value: cfg.RTK.Path, Editable: true, Note: noteRestart},
		{Label: "RTK timeout seconds", Value: strconv.Itoa(cfg.RTK.TimeoutSeconds), Editable: true, Note: noteRestart},
		{Label: "Permission mode", Value: cfg.PermissionMode(), Editable: true, Note: noteImmediate},
		{Label: "Subagent concurrency", Value: strconv.Itoa(cfg.SubagentConcurrency), Editable: true, Note: noteRestart},
		{Label: "Maximum Panes", Value: strconv.Itoa(effectiveMaxPanes(cfg.MaxPanes)), Editable: true, Note: noteRestart},
	}
	scopeIndex := -1
	if m.executionAPI != nil {
		scopeIndex = len(fields)
		fields = append(fields, formField{Label: "Scope: project", Value: "switch to global", Note: "Enter to reload selected layer", Run: func(f *overlayForm) error {
			next := gateway.ConfigGlobal
			if f.Scope == gateway.ConfigGlobal {
				next = gateway.ConfigProject
			}
			v, e := m.executionAPI.Config(context.Background(), m.executionSession, next)
			if e != nil {
				return e
			}
			f.Scope = next
			settingsLayerFields(f, v.Layer)
			f.Baseline = settingsFieldValues(f)
			f.Fields[scopeIndex].Label = "Scope: " + string(next)
			f.Fields[scopeIndex].Value = "switch to " + map[gateway.ConfigScope]string{gateway.ConfigGlobal: "project", gateway.ConfigProject: "global"}[next]
			f.Status = "unsaved edits discarded; loaded " + string(next) + " configuration"
			return nil
		}})
	}
	fields = append(fields, formField{Label: "Goal judge model (empty = main model)", Value: cfg.Goal.JudgeModel, Editable: true, Note: noteRestart}, formField{Label: "Goal maximum judging rounds (0 = unlimited)", Value: strconv.Itoa(cfg.Goal.MaxRounds), Editable: true, Note: noteRestart})
	// Web runtime settings are appended after the stable leading fields so
	// existing navigation indices remain valid.
	fields = append(fields,
		formField{Label: "Web engine (auto/http/chromium)", Value: cfg.Web.Engine, Editable: true, Note: noteRestart},
		formField{Label: "Web cache directory", Value: cfg.Web.CacheDir, Editable: true, Note: noteRestart},
		formField{Label: "Web cache mode (persistent/private/stateless)", Value: cfg.Web.CacheMode, Editable: true, Note: noteRestart},
		formField{Label: "Web offline (true/false)", Value: strconv.FormatBool(cfg.Web.Offline), Editable: true, Note: noteRestart},
		formField{Label: "Web allow private network (true/false)", Value: strconv.FormatBool(cfg.Web.AllowPrivateNetwork), Editable: true, Note: noteRestart},
		formField{Label: "Web default max chars", Value: strconv.Itoa(cfg.Web.MaxChars), Editable: true, Note: noteRestart},
		formField{Label: "Web browser executable", Value: cfg.Web.BrowserExecutable, Editable: true, Note: noteRestart},
	)
	form := &overlayForm{
		Scope:     scope,
		Title:     "Settings",
		Help:      "Changes marked immediate apply now; changes marked restart take effect after restarting FeatherAgent.",
		Fields:    fields,
		SaveLabel: "Save settings",
	}
	if m.executionAPI != nil {
		settingsLayerFields(form, view.Layer)
		form.Baseline = settingsFieldValues(form)
	}
	form.Save = func(form *overlayForm) (string, error) {
		base, err := config.Load(m.workingDir())
		if m.executionAPI != nil {
			v, e := m.executionAPI.Config(context.Background(), m.executionSession, form.Scope)
			if e != nil {
				return "", e
			}
			base = settingsLayerConfig(v.Layer)
		}
		if err != nil {
			return "", err
		}
		window, err := formInt(form, 0, "context window tokens")
		if err != nil {
			return "", err
		}
		maxTokens, err := formInt64(form, 1, "budget max tokens")
		if err != nil {
			return "", err
		}
		maxCost, err := formFloat(form, 2, "budget max cost USD")
		if err != nil {
			return "", err
		}
		webTimeout, err := formInt(form, 5, "web timeout seconds")
		if err != nil {
			return "", err
		}
		webCache, err := formInt(form, 6, "web cache seconds")
		if err != nil {
			return "", err
		}
		rtkTimeout, err := formInt(form, 9, "RTK timeout seconds")
		if err != nil {
			return "", err
		}
		concurrency, err := formInt(form, 11, "subagent concurrency")
		if err != nil {
			return "", err
		}
		maxPanes, err := formInt(form, 12, "maximum panes")
		if err != nil {
			return "", err
		}
		if maxPanes < 1 || maxPanes > 32 {
			return "", fmt.Errorf("maximum panes must be between 1 and 32")
		}
		rtk, err := parseRTKEnabled(strings.TrimSpace(form.Fields[7].Value))
		if err != nil {
			return "", err
		}
		updated := base
		updated.Context.WindowTokens = window
		updated.Budget.MaxTokens = maxTokens
		updated.Budget.MaxCostUSD = maxCost
		updated.Web.Provider = strings.TrimSpace(form.Fields[3].Value)
		updated.Web.Python = strings.TrimSpace(form.Fields[4].Value)
		updated.Web.TimeoutSeconds = webTimeout
		updated.Web.CacheSeconds = webCache
		updated.RTK.Enabled = rtk
		updated.RTK.Path = strings.TrimSpace(form.Fields[8].Value)
		updated.RTK.TimeoutSeconds = rtkTimeout
		updated.Permissions.Mode = strings.TrimSpace(form.Fields[10].Value)
		updated.SubagentConcurrency = concurrency
		updated.MaxPanes = maxPanes
		goalModelIndex, goalRoundsIndex := goalSettingsFieldIndices(form)
		if goalModelIndex < 0 || goalRoundsIndex < 0 {
			return "", errors.New("goal settings fields are missing")
		}
		goalRounds, err := formInt(form, goalRoundsIndex, "goal maximum judging rounds")
		if err != nil {
			return "", err
		}
		updated.Goal = config.Goal{JudgeModel: strings.TrimSpace(form.Fields[goalModelIndex].Value), MaxRounds: goalRounds}
		webIndices := settingsWebFieldIndices(form)
		if len(webIndices) != 7 {
			return "", errors.New("web settings fields are missing")
		}
		updated.Web.Engine = strings.TrimSpace(form.Fields[webIndices["engine"]].Value)
		updated.Web.CacheDir = strings.TrimSpace(form.Fields[webIndices["cache_dir"]].Value)
		updated.Web.CacheMode = strings.TrimSpace(form.Fields[webIndices["cache_mode"]].Value)
		webOffline, err := strconv.ParseBool(strings.TrimSpace(form.Fields[webIndices["offline"]].Value))
		if err != nil {
			return "", errors.New("web offline must be true or false")
		}
		updated.Web.Offline = webOffline
		webPrivate, err := strconv.ParseBool(strings.TrimSpace(form.Fields[webIndices["allow_private_network"]].Value))
		if err != nil {
			return "", errors.New("web allow private network must be true or false")
		}
		updated.Web.AllowPrivateNetwork = webPrivate
		webMaxChars, err := formInt(form, webIndices["max_chars"], "web default max chars")
		if err != nil {
			return "", err
		}
		updated.Web.MaxChars = webMaxChars
		updated.Web.BrowserExecutable = strings.TrimSpace(form.Fields[webIndices["browser_executable"]].Value)
		if err := updated.Validate(); err != nil {
			return "", err
		}
		if m.executionAPI != nil {
			patch := settingsPatch(form, updated)
			if emptySettingsPatch(patch) {
				return "", errors.New("no settings changed")
			}
			if err := m.executionAPI.UpdateConfig(context.Background(), m.executionSession, client.ConfigUpdate{Scope: form.Scope, Patch: patch}); err != nil {
				return "", configUpdateError(err)
			}
		} else if err := config.SaveSettings(m.workingDir(), updated); err != nil {
			return "", err
		}
		m.panes.SetMax(maxPanes)
		if m.permissions != nil {
			mode, err := permissions.ParseMode(updated.PermissionMode())
			if err != nil {
				return "", err
			}
			if err := m.permissions.SetMode(mode); err != nil {
				return "", fmt.Errorf("settings saved; permission mode not applied: %w", err)
			}
		}
		if m.executionAPI != nil {
			if form.Fields[10].Value != form.Baseline[10] {
				return "settings saved · permission mode updated immediately; restart required for other changed settings", nil
			}
			return "settings saved · restart required for changed settings", nil
		}
		return "settings saved · permission mode applies now; other changes after restart", nil
	}
	if m.executionAPI != nil {
		form.Baseline = settingsFieldValues(form)
	}
	m.openForm(form)
}

func settingsLayerConfig(l gateway.ConfigLayerView) config.Config {
	return config.Config{Context: l.Context, Budget: l.Budget, Web: l.Web, RTK: l.RTK, Permissions: l.Permissions, SubagentConcurrency: l.SubagentConcurrency, MaxPanes: l.MaxPanes, Goal: l.Goal}
}
func settingsFieldValues(f *overlayForm) []string {
	modelIndex, roundsIndex := goalSettingsFieldIndices(f)
	v := make([]string, 22)
	for i := 0; i < 13; i++ {
		v[i] = f.Fields[i].Value
	}
	if modelIndex >= 0 {
		v[13], v[14] = f.Fields[modelIndex].Value, f.Fields[roundsIndex].Value
	}
	webIndices := settingsWebFieldIndices(f)
	for i, key := range settingsWebKeys {
		if index, ok := webIndices[key]; ok {
			v[15+i] = f.Fields[index].Value
		}
	}
	return v
}

var settingsWebKeys = []string{"engine", "cache_dir", "cache_mode", "offline", "allow_private_network", "max_chars", "browser_executable"}

func settingsWebFieldIndices(f *overlayForm) map[string]int {
	labels := map[string]string{
		"engine":                "Web engine (auto/http/chromium)",
		"cache_dir":             "Web cache directory",
		"cache_mode":            "Web cache mode (persistent/private/stateless)",
		"offline":               "Web offline (true/false)",
		"allow_private_network": "Web allow private network (true/false)",
		"max_chars":             "Web default max chars",
		"browser_executable":    "Web browser executable",
	}
	out := map[string]int{}
	for i, field := range f.Fields {
		for key, label := range labels {
			if field.Label == label {
				out[key] = i
			}
		}
	}
	return out
}
func settingsLayerFields(f *overlayForm, l gateway.ConfigLayerView) {
	c := settingsLayerConfig(l)
	values := []string{strconv.Itoa(c.Context.WindowTokens), strconv.FormatInt(c.Budget.MaxTokens, 10), strconv.FormatFloat(c.Budget.MaxCostUSD, 'g', -1, 64), c.Web.Provider, c.Web.Python, strconv.Itoa(c.Web.TimeoutSeconds), strconv.Itoa(c.Web.CacheSeconds), "auto", c.RTK.Path, strconv.Itoa(c.RTK.TimeoutSeconds), c.Permissions.Mode, strconv.Itoa(c.SubagentConcurrency), strconv.Itoa(effectiveMaxPanes(c.MaxPanes))}
	if c.RTK.Enabled != nil {
		if *c.RTK.Enabled {
			values[7] = "on"
		} else {
			values[7] = "off"
		}
	}
	modelIndex, _ := goalSettingsFieldIndices(f)
	values = append(values, c.Goal.JudgeModel, strconv.Itoa(c.Goal.MaxRounds))
	values = append(values, c.Web.Engine, c.Web.CacheDir, c.Web.CacheMode, strconv.FormatBool(c.Web.Offline), strconv.FormatBool(c.Web.AllowPrivateNetwork), strconv.Itoa(c.Web.MaxChars), c.Web.BrowserExecutable)
	webIndices := settingsWebFieldIndices(f)
	for i, v := range values {
		fieldIndex := i
		if i >= 15 {
			index, ok := webIndices[settingsWebKeys[i-15]]
			if !ok {
				continue
			}
			fieldIndex = index
		} else if i >= 13 {
			fieldIndex = modelIndex + i - 13
		}
		if fieldIndex < 0 || fieldIndex >= len(f.Fields) {
			continue
		}
		f.Fields[fieldIndex].Value = v
		if !l.Presence[settingsGroup(i)] {
			f.Fields[fieldIndex].Note = noteRestart + ", inherited"
		} else {
			f.Fields[fieldIndex].Note = noteRestart + ", explicit"
		}
	}
}
func settingsGroup(i int) string {
	switch i {
	case 15, 16, 17, 18, 19, 20, 21:
		return "web"
	case 13, 14:
		return "goal"
	case 0:
		return "context"
	case 1, 2:
		return "budget"
	case 3, 4, 5, 6:
		return "web"
	case 7, 8, 9:
		return "rtk"
	case 10:
		return "permissions"
	case 11:
		return "subagent_concurrency"
	default:
		return "max_panes"
	}
}
func goalSettingsFieldIndices(f *overlayForm) (int, int) {
	for i, field := range f.Fields {
		if field.Label == "Goal judge model (empty = main model)" && i+1 < len(f.Fields) && strings.HasPrefix(f.Fields[i+1].Label, "Goal maximum judging rounds") {
			return i, i + 1
		}
	}
	return -1, -1
}

func settingsPatch(f *overlayForm, c config.Config) config.ManagedPatch {
	p := config.ManagedPatch{Fields: map[string]any{}}
	b := f.Baseline
	if len(b) != 22 || len(f.Fields) < 15 {
		return p
	}
	if f.Fields[0].Value != b[0] {
		p.Fields["context.window_tokens"] = c.Context.WindowTokens
	}
	if f.Fields[1].Value != b[1] {
		p.Fields["budget.max_tokens"] = c.Budget.MaxTokens
	}
	if f.Fields[2].Value != b[2] {
		p.Fields["budget.max_cost_usd"] = c.Budget.MaxCostUSD
	}
	for i, key := range map[int]string{3: "web.provider", 4: "web.python", 5: "web.timeout_seconds", 6: "web.cache_seconds"} {
		if f.Fields[i].Value != b[i] {
			switch i {
			case 3:
				p.Fields[key] = c.Web.Provider
			case 4:
				p.Fields[key] = c.Web.Python
			case 5:
				p.Fields[key] = c.Web.TimeoutSeconds
			case 6:
				p.Fields[key] = c.Web.CacheSeconds
			}
		}
	}
	if f.Fields[7].Value != b[7] && c.RTK.Enabled != nil {
		p.Fields["rtk.enabled"] = *c.RTK.Enabled
	}
	if f.Fields[8].Value != b[8] {
		p.Fields["rtk.path"] = c.RTK.Path
	}
	if f.Fields[9].Value != b[9] {
		p.Fields["rtk.timeout_seconds"] = c.RTK.TimeoutSeconds
	}
	if f.Fields[10].Value != b[10] {
		p.Fields["permissions.mode"] = c.Permissions.Mode
	}
	if f.Fields[11].Value != b[11] {
		p.Fields["subagent_concurrency"] = c.SubagentConcurrency
	}
	if f.Fields[12].Value != b[12] {
		p.Fields["max_panes"] = c.MaxPanes
	}
	modelIndex, roundsIndex := goalSettingsFieldIndices(f)
	if modelIndex >= 0 && f.Fields[modelIndex].Value != b[13] {
		p.Fields["goal.judge_model"] = c.Goal.JudgeModel
	}
	if roundsIndex >= 0 && f.Fields[roundsIndex].Value != b[14] {
		p.Fields["goal.max_rounds"] = c.Goal.MaxRounds
	}
	webKeys := map[string]string{
		"engine":                "web.engine",
		"cache_dir":             "web.cache_dir",
		"cache_mode":            "web.cache_mode",
		"offline":               "web.offline",
		"allow_private_network": "web.allow_private_network",
		"max_chars":             "web.max_chars",
		"browser_executable":    "web.browser_executable",
	}
	webIndices := settingsWebFieldIndices(f)
	for i, key := range settingsWebKeys {
		index, ok := webIndices[key]
		if !ok || f.Fields[index].Value == b[15+i] {
			continue
		}
		switch key {
		case "engine":
			p.Fields[webKeys[key]] = c.Web.Engine
		case "cache_dir":
			p.Fields[webKeys[key]] = c.Web.CacheDir
		case "cache_mode":
			p.Fields[webKeys[key]] = c.Web.CacheMode
		case "offline":
			p.Fields[webKeys[key]] = c.Web.Offline
		case "allow_private_network":
			p.Fields[webKeys[key]] = c.Web.AllowPrivateNetwork
		case "max_chars":
			p.Fields[webKeys[key]] = c.Web.MaxChars
		case "browser_executable":
			p.Fields[webKeys[key]] = c.Web.BrowserExecutable
		}
	}
	if len(p.Fields) == 0 {
		p.Fields = nil
	}
	return p
}
func emptySettingsPatch(p config.ManagedPatch) bool {
	return p.Context == nil && p.Budget == nil && p.Web == nil && p.RTK == nil && p.Permissions == nil && p.SubagentConcurrency == nil && p.MaxPanes == nil && len(p.Fields) == 0
}

func formInt(form *overlayForm, index int, name string) (int, error) {
	raw := strings.TrimSpace(form.Fields[index].Value)
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be a whole number", name)
	}
	return value, nil
}

func formInt64(form *overlayForm, index int, name string) (int64, error) {
	raw := strings.TrimSpace(form.Fields[index].Value)
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s must be a whole number", name)
	}
	return value, nil
}

func formFloat(form *overlayForm, index int, name string) (float64, error) {
	raw := strings.TrimSpace(form.Fields[index].Value)
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, fmt.Errorf("%s must be a number", name)
	}
	return value, nil
}

func parseRTKEnabled(raw string) (*bool, error) {
	switch strings.ToLower(raw) {
	case "", "auto":
		return nil, nil
	case "on", "true", "enabled":
		enabled := true
		return &enabled, nil
	case "off", "false", "disabled":
		disabled := false
		return &disabled, nil
	default:
		return nil, errors.New("RTK enabled must be auto, on or off")
	}
}
