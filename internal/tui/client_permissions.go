package tui

import (
	"context"
	"fmt"
	"strings"

	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/permissions"
)

func (m *Model) refreshClientPermissionMode() {
	if m.executionAPI == nil || m.executionSession == "" {
		return
	}
	cfg, err := m.executionAPI.Config(context.Background(), m.executionSession, gateway.ConfigSession)
	if err != nil {
		return
	}
	m.clientPermissionMode = cfg.SessionPermission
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
			m.overlay = err.Error()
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
