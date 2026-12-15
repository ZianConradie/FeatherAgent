package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/gateway"
)

func (m *Model) openClientModelOverlay() {
	api, id := m.executionAPI, m.executionSession
	cfg, err := api.Config(context.Background(), id, gateway.ConfigProject)
	if err != nil {
		m.overlay = "Model selection: " + err.Error()
		return
	}
	roles := make([]string, 0, len(cfg.Models))
	for role := range cfg.Models {
		roles = append(roles, role)
	}
	sort.Strings(roles)
	var options, lines []string
	for _, role := range roles {
		profileName := cfg.Models[role]
		profile, ok := cfg.Subagents[profileName]
		if !ok {
			continue
		}
		options = append(options, role)
		lines = append(lines, fmt.Sprintf("%s -> %s (model %s, effort %s)", role, profileName, profile.Model, profile.Effort))
	}
	if len(options) == 0 {
		m.overlay = "No model profiles configured"
		return
	}
	index := 0
	if cfg.SessionModel != "" {
		for i, role := range options {
			p := cfg.Subagents[cfg.Models[role]]
			if p.Model == cfg.SessionModel {
				index = i
			}
		}
	}
	m.openOverlayOptions("Model and reasoning effort (↑/↓ select, Enter apply, Esc close)\n\n"+strings.Join(lines, "\n"), options, index, func(i int) {
		role := options[i]
		profile := cfg.Subagents[cfg.Models[role]]
		model, effort := profile.Model, profile.Effort
		if err := api.UpdateConfig(context.Background(), id, client.ConfigUpdate{Scope: gateway.ConfigSession, SessionModel: &model, SessionEffort: &effort}); err != nil {
			m.status = "model selection failed: " + configUpdateError(err).Error()
			return
		}
		m.status = "model: " + model + " · effort " + effort
	})
}
