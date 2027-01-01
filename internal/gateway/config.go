package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/permissions"
)

var ErrConfigBusy = errors.New("configuration cannot change while a session turn is active")

type ConfigScope = config.Scope

const (
	ConfigProject             = config.ScopeProject
	ConfigGlobal              = config.ScopeGlobal
	ConfigSession ConfigScope = "session"
)

type ConfigLayerView struct {
	Providers           map[string]config.Provider    `json:"providers"`
	Models              map[string]string             `json:"models"`
	Subagents           map[string]config.Subagent    `json:"subagents"`
	MCP                 map[string]config.Integration `json:"mcp,omitempty"`
	Permissions         config.Permissions            `json:"permissions"`
	RTK                 config.RTK                    `json:"rtk"`
	Context             config.Context                `json:"context"`
	Budget              config.Budget                 `json:"budget"`
	Web                 config.Web                    `json:"web"`
	Goal                config.Goal                   `json:"goal"`
	Cache               config.Cache                  `json:"cache"`
	SubagentConcurrency int                           `json:"subagent_concurrency"`
	MaxPanes            int                           `json:"max_panes"`
	Presence            map[string]bool               `json:"presence"`
	Explicit            map[string]any                `json:"explicit"`
}

type ConfigView struct {
	Layer               ConfigLayerView               `json:"layer"`
	Scope               ConfigScope                   `json:"scope"`
	Providers           map[string]config.Provider    `json:"providers"`
	Models              map[string]string             `json:"models"`
	Subagents           map[string]config.Subagent    `json:"subagents"`
	MCP                 map[string]config.Integration `json:"mcp,omitempty"`
	Permissions         config.Permissions            `json:"permissions"`
	RTK                 config.RTK                    `json:"rtk"`
	Context             config.Context                `json:"context"`
	Budget              config.Budget                 `json:"budget"`
	Web                 config.Web                    `json:"web"`
	Goal                config.Goal                   `json:"goal"`
	Cache               config.Cache                  `json:"cache"`
	SubagentConcurrency int                           `json:"subagent_concurrency"`
	MaxPanes            int                           `json:"max_panes"`
	SessionModel        string                        `json:"session_model,omitempty"`
	SessionEffort       string                        `json:"session_effort,omitempty"`
	SessionPermission   string                        `json:"session_permission,omitempty"`
	RestartRequired     []string                      `json:"restart_required,omitempty"`
	RestartRequiredNow  bool                          `json:"restart_required_now,omitempty"`
}
type ConfigUpdate struct {
	Scope             ConfigScope         `json:"scope"`
	Patch             config.ManagedPatch `json:"patch"`
	SessionModel      *string             `json:"session_model,omitempty"`
	SessionEffort     *string             `json:"session_effort,omitempty"`
	SessionPermission *string             `json:"session_permission,omitempty"`
}

func (g *Gateway) Config(id string, scope ConfigScope) (ConfigView, error) {
	if scope != ConfigSession && scope != ConfigGlobal && scope != ConfigProject {
		return ConfigView{}, fmt.Errorf("invalid config scope %q", scope)
	}
	g.mu.Lock()
	e := g.sessions[id]
	closed := g.closed
	g.mu.Unlock()
	if closed {
		return ConfigView{}, ErrClosed
	}
	if e == nil {
		return ConfigView{}, ErrNotFound
	}
	e.mu.Lock()
	workDir := e.session.Session.WorkingDir
	sessionModel, sessionEffort, sessionPermission := e.session.Agent.Model, e.session.Agent.Effort, effectivePermission(e)
	restartNow := e.permissionsRestartRequired
	e.mu.Unlock()
	if scope == ConfigSession {
		out := ConfigView{Scope: scope, SessionModel: sessionModel, SessionEffort: sessionEffort, SessionPermission: sessionPermission, RestartRequiredNow: restartNow}
		return *redactConfig(&out, e.redact), nil
	}
	v, err := config.ReadManaged(workDir, scope)
	if err != nil {
		return ConfigView{}, err
	}
	effective, err := config.Load(workDir)
	if err != nil {
		return ConfigView{}, err
	}
	layer := ConfigLayerView{Providers: v.Providers, Models: v.Models, Subagents: v.Subagents, MCP: v.MCP, Permissions: v.Permissions, RTK: v.RTK, Context: v.Context, Budget: v.Budget, Web: v.Web, Goal: v.Goal, Cache: v.Cache, SubagentConcurrency: v.SubagentConcurrency, MaxPanes: v.MaxPanes, Presence: v.Presence, Explicit: v.Explicit}
	model, effort := sessionModel, sessionEffort
	if model == "" {
		if prof, ok := v.Models["default"]; ok {
			if profile, exists := v.Subagents[prof]; exists {
				model = profile.Model
				effort = profile.Effort
			}
		}
	}
	out := ConfigView{Scope: scope, Layer: layer, Providers: effective.Providers, Models: effective.Models, Subagents: effective.Subagents, MCP: effective.MCP, Permissions: effective.Permissions, RTK: effective.RTK, Context: effective.Context, Budget: effective.Budget, Web: effective.Web, Goal: effective.Goal, Cache: effective.Cache, SubagentConcurrency: effective.SubagentConcurrency, MaxPanes: effective.MaxPanes, SessionModel: model, SessionEffort: effort, SessionPermission: sessionPermission, RestartRequiredNow: restartNow, RestartRequired: []string{"providers", "context", "budget", "web", "goal", "rtk", "cache", "subagent_concurrency", "max_panes", "models", "subagents", "mcp"}}
	return *redactConfig(&out, e.redact), nil
}

// snapshotConfig returns a resolved effective configuration and session overrides.
func snapshotConfigLocked(e *entry) (*ConfigView, error) {
	workDir := e.session.Session.WorkingDir
	v, err := config.Load(workDir)
	if err != nil {
		return nil, err
	}
	out := &ConfigView{Scope: ConfigProject, Providers: v.Providers, Models: v.Models, Subagents: v.Subagents, MCP: v.MCP, Permissions: v.Permissions, RTK: v.RTK, Context: v.Context, Budget: v.Budget, Web: v.Web, Goal: v.Goal, Cache: v.Cache, SubagentConcurrency: v.SubagentConcurrency, MaxPanes: v.MaxPanes, SessionModel: e.session.Agent.Model, SessionEffort: e.session.Agent.Effort, SessionPermission: effectivePermission(e), RestartRequiredNow: e.permissionsRestartRequired, RestartRequired: []string{"providers", "models", "subagents", "mcp", "context", "budget", "web", "goal", "rtk", "cache", "subagent_concurrency", "max_panes"}}
	return redactConfig(out, e.redact), nil
}
func effectivePermission(e *entry) string {
	if p, ok := e.session.Agent.Authorizer.(*permissions.Manager); ok {
		return p.Mode().String()
	}
	return "manual"
}
func (g *Gateway) UpdateConfig(ctx context.Context, id string, u ConfigUpdate) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	g.configMu.Lock()
	defer g.configMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	g.mu.Lock()
	e := g.sessions[id]
	closed := g.closed
	g.mu.Unlock()
	if closed {
		return ErrClosed
	}
	if e == nil {
		return ErrNotFound
	}
	e.mu.Lock()
	for e.active != nil && e.active.finishing && e.active.done != nil {
		done := e.active.done
		e.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
		e.mu.Lock()
	}
	if e.active != nil {
		e.mu.Unlock()
		return fmt.Errorf("%w in session %s", ErrConfigBusy, id)
	}
	workDir := e.session.Session.WorkingDir
	if u.Scope == ConfigSession {
		if u.SessionEffort != nil {
			if err := config.ValidateEffort(*u.SessionEffort); err != nil {
				e.mu.Unlock()
				return err
			}
		}
		if u.SessionModel != nil && strings.TrimSpace(*u.SessionModel) == "" {
			e.mu.Unlock()
			return errors.New("session model must not be empty")
		}
		if u.SessionPermission != nil {
			mode, err := permissions.ParseMode(*u.SessionPermission)
			if err != nil {
				e.mu.Unlock()
				return err
			}
			manager, ok := e.session.Agent.Authorizer.(*permissions.Manager)
			if !ok {
				e.mu.Unlock()
				return errors.New("session permission manager unavailable")
			}
			if err = manager.SetMode(mode); err != nil {
				e.mu.Unlock()
				return err
			}
			e.permissionsRestartRequired = false
		}
		if u.SessionModel != nil {
			e.session.Agent.Model = strings.TrimSpace(*u.SessionModel)
		}
		if u.SessionEffort != nil {
			e.session.Agent.Effort = strings.TrimSpace(*u.SessionEffort)
		}
		g.publishConfigLocked(e, u.Scope, []string{"model", "effort", "permission"})
		e.mu.Unlock()
		return nil
	}
	e.mu.Unlock()
	if u.SessionModel != nil || u.SessionEffort != nil || u.SessionPermission != nil {
		return errors.New("session overrides require session scope")
	}
	if u.Scope != ConfigProject && u.Scope != ConfigGlobal {
		return fmt.Errorf("invalid config scope %q", u.Scope)
	}
	g.mu.Lock()
	targets := make([]*entry, 0, len(g.sessions))
	for _, candidate := range g.sessions {
		dir := candidate.session.Session.WorkingDir
		if u.Scope == ConfigGlobal || sameProject(dir, workDir) {
			targets = append(targets, candidate)
		}
	}
	g.mu.Unlock()
	sort.Slice(targets, func(i, j int) bool {
		return targets[i].session.Session.ID < targets[j].session.Session.ID
	})
	for {
		var finishing <-chan struct{}
		var blockingID string
		for i, target := range targets {
			target.mu.Lock()
			if target.active == nil {
				continue
			}
			blockingID = target.session.Session.ID
			if target.active.finishing {
				finishing = target.active.done
			}
			for j := i; j >= 0; j-- {
				targets[j].mu.Unlock()
			}
			break
		}
		if blockingID == "" {
			break // all target locks are held for the transaction below
		}
		if finishing == nil {
			return fmt.Errorf("%w in session %s", ErrConfigBusy, blockingID)
		}
		select {
		case <-finishing:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	defer func() {
		for i := len(targets) - 1; i >= 0; i-- {
			targets[i].mu.Unlock()
		}
	}()
	if err := config.UpdateManaged(workDir, u.Scope, u.Patch); err != nil {
		return err
	}
	keys := changedConfigKeys(u.Patch)
	if u.Patch.Permissions != nil && u.Patch.Permissions.Mode != "" {
		for _, target := range targets {
			dir := target.session.Session.WorkingDir
			if !target.closed && !target.closing && (u.Scope == ConfigGlobal || sameProject(dir, workDir)) {
				target.permissionsRestartRequired = true
				if !target.queuePaused {
					target.queuePaused = true
					g.publishQueueLocked(target, "paused", "", "")
				}
			}
		}
	}
	for _, target := range targets {
		dir := target.session.Session.WorkingDir
		affected := u.Scope == ConfigGlobal || sameProject(dir, workDir)
		if affected && !target.closed && !target.closing {
			g.publishConfigLocked(target, u.Scope, keys)
		}
	}
	return nil
}

func changedConfigKeys(p config.ManagedPatch) []string {
	var x []string
	if p.Providers != nil {
		x = append(x, "providers")
	}
	if p.Models != nil {
		x = append(x, "models")
	}
	if p.Subagents != nil {
		x = append(x, "subagents")
	}
	if p.MCP != nil {
		x = append(x, "mcp")
	}
	if p.Permissions != nil {
		x = append(x, "permissions")
	}
	if p.RTK != nil {
		x = append(x, "rtk")
	}
	if p.Context != nil {
		x = append(x, "context")
	}
	if p.Budget != nil {
		x = append(x, "budget")
	}
	if p.Web != nil {
		x = append(x, "web")
	}
	if p.Goal != nil {
		x = append(x, "goal")
	}
	if p.Cache != nil {
		x = append(x, "cache")
	}
	if p.SubagentConcurrency != nil {
		x = append(x, "subagent_concurrency")
	}
	if p.MaxPanes != nil {
		x = append(x, "max_panes")
	}
	if len(p.ProviderChanges) > 0 {
		x = append(x, "providers")
	}
	for field := range p.Fields {
		group := strings.SplitN(field, ".", 2)[0]
		found := false
		for _, old := range x {
			if old == group {
				found = true
				break
			}
		}
		if !found {
			x = append(x, group)
		}
	}
	return x
}
func sameProject(a, b string) bool {
	x, _ := filepath.Abs(a)
	y, _ := filepath.Abs(b)
	return filepath.Clean(x) == filepath.Clean(y)
}
func (g *Gateway) publishConfigLocked(e *entry, scope ConfigScope, keys []string) {
	e.configVersion++
	version := e.configVersion
	data, _ := json.Marshal(map[string]any{"scope": scope, "changed": keys, "version": version})
	e.sequence++
	ev := Event{SessionID: e.session.Session.ID, Sequence: e.sequence, Event: agent.Event{Type: agent.EventConfigChanged, Data: data}}
	ev.Event.Data = json.RawMessage(redactJSON(ev.Event.Data, e.redact))
	e.replay.add(ev, g.replayLimit)
	for _, s := range e.subscribers {
		select {
		case s.ch <- ev:
		default:
			s.closed = true
			delete(e.subscribers, s.id)
			close(s.ch)
			close(s.done)
		}
	}
}
