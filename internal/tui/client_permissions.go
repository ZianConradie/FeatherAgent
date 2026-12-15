package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/permissions"
)

// configUpdateError makes an active-turn configuration rejection actionable.
func configUpdateError(err error) error {
	if errors.Is(err, gateway.ErrConfigBusy) {
		return fmt.Errorf("%w; wait for the active turn to finish or cancel it, then try again", err)
	}
	return err
}

func (m *Model) refreshClientPermissionMode() { m.refreshClientConfiguration() }
func (m *Model) refreshClientConfiguration() {
	if m.executionAPI == nil || m.executionSession == "" {
		return
	}
	cfg, err := m.executionAPI.Config(context.Background(), m.executionSession, gateway.ConfigSession)
	if err != nil {
		return
	}
	m.clientPermissionMode, m.clientModel, m.clientExecutionMode = cfg.SessionPermission, cfg.SessionModel, "gateway"
	if usages, err := m.executionAPI.Usage(context.Background(), m.executionSession); err == nil {
		m.clientUsage = usages
		total := 0.0
		known := false
		for _, u := range usages {
			if u.CostKnown && u.CostUSD != nil {
				total += *u.CostUSD
				known = true
			}
		}
		m.clientUsageCost = "unknown"
		if known {
			m.clientUsageCost = fmt.Sprintf("$%.4f", total)
		}
	}
}

func (m *Model) handleClientPermissions(argument string) {
	cfg, err := m.executionAPI.Config(context.Background(), m.executionSession, gateway.ConfigSession)
	if err != nil {
		m.overlay = err.Error()
		return
	}
	m.clientPermissionMode = cfg.SessionPermission
	options := []string{"plan", "manual", "auto", "bypass"}
	apply := func(mode string) {
		if _, err := permissions.ParseMode(mode); err != nil {
			m.overlay = err.Error()
			return
		}
		if err := m.executionAPI.UpdateConfig(context.Background(), m.executionSession, client.ConfigUpdate{Scope: gateway.ConfigSession, SessionPermission: &mode}); err != nil {
			m.overlay = configUpdateError(err).Error()
			return
		}
		m.clientPermissionMode = mode
		m.status = "permissions: " + mode
	}
	if argument != "" {
		apply(argument)
		return
	}
	index := 0
	for i, option := range options {
		if option == cfg.SessionPermission {
			index = i
		}
	}
	lines := []string{fmt.Sprintf("Permission mode: %s", cfg.SessionPermission), "", "plan   read-only, side effects blocked", "manual approve every tool call", "auto   deterministic checks plus the configured classifier", "bypass no interactive approval"}
	m.openOverlayOptions(strings.Join(lines, "\n"), options, index, func(i int) { apply(options[i]) })
}
