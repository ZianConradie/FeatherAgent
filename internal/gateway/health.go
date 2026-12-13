package gateway

import (
	"context"
	"errors"
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/config"
	"sort"
	"time"
)

// ProviderHealth is passive observed state; Connection is unknown until an actual provider request completes.
type ProviderHealth struct {
	Provider            string    `json:"provider"`
	Configured          bool      `json:"configured"`
	CredentialAvailable bool      `json:"credential_available"`
	Connection          string    `json:"connection"`
	LastError           string    `json:"last_error,omitempty"`
	LastObserved        time.Time `json:"last_observed,omitempty"`
}
type ProviderHealthReport struct {
	SessionID  string           `json:"session_id"`
	Providers  []ProviderHealth `json:"providers"`
	TurnActive bool             `json:"turn_active"`
}
type observedProvider struct {
	inner    agent.Provider
	name     string
	onResult func(string, error)
}

func (p *observedProvider) Stream(ctx context.Context, r agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	if p.inner == nil {
		return nil, errorChannel(errors.New("provider unavailable"))
	}
	events, errs := p.inner.Stream(ctx, r)
	out := make(chan agent.StreamEvent)
	eout := make(chan error, 1)
	go func() {
		defer close(out)
		defer close(eout)
		var result error
		defer func() {
			if p.onResult != nil {
				p.onResult(p.name, result)
			}
		}()
		for events != nil || errs != nil {
			select {
			case <-ctx.Done():
				result = ctx.Err()
				return
			case ev, ok := <-events:
				if !ok {
					events = nil
					continue
				}
				select {
				case out <- ev:
				case <-ctx.Done():
					result = ctx.Err()
					return
				}
			case err, ok := <-errs:
				if !ok {
					errs = nil
					continue
				}
				if err != nil {
					result = err
					eout <- err
					return
				}
			}
		}
	}()
	return out, eout
}
func errorChannel(err error) <-chan error { c := make(chan error, 1); c <- err; close(c); return c }
func (g *Gateway) recordProviderHealth(e *entry, name string, err error) {
	e.providerMu.Lock()
	defer e.providerMu.Unlock()
	s := e.providerHealth[name]
	s.Provider = name
	s.Configured = true
	s.LastObserved = time.Now().UTC()
	if err != nil {
		s.Connection = "error"
		s.LastError = redactText(err.Error(), e.redact)
	} else {
		s.Connection = "connected"
		s.LastError = ""
	}
	e.providerHealth[name] = s
}
func (g *Gateway) ProviderHealth(session string) (ProviderHealthReport, error) {
	g.mu.Lock()
	e := g.sessions[session]
	closed := g.closed
	g.mu.Unlock()
	if closed {
		return ProviderHealthReport{}, ErrClosed
	}
	if e == nil {
		return ProviderHealthReport{}, ErrNotFound
	}
	e.mu.Lock()
	active := e.active != nil
	workDir := e.session.Session.WorkingDir
	e.mu.Unlock()
	cfg, err := config.Load(workDir)
	if err != nil {
		return ProviderHealthReport{}, err
	}
	names := make([]string, 0, len(cfg.Providers))
	for n := range cfg.Providers {
		names = append(names, n)
	}
	sort.Strings(names)
	report := ProviderHealthReport{SessionID: session, TurnActive: active}
	e.providerMu.Lock()
	defer e.providerMu.Unlock()
	for _, n := range names {
		p := cfg.Providers[n]
		s, seen := e.providerHealth[n]
		if !seen {
			s = ProviderHealth{Provider: n, Connection: "unknown"}
		}
		s.Configured = true
		s.CredentialAvailable = p.APIKeyEnv == ""
		if p.APIKeyEnv != "" {
			_, credentialErr := cfg.Credential(n)
			s.CredentialAvailable = credentialErr == nil
		}
		report.Providers = append(report.Providers, s)
	}
	return report, nil
}

func mainProviderName(dir string) string {
	cfg, err := config.Load(dir)
	if err != nil {
		return "default"
	}
	_, profile, ok := cfg.ProfileForRole("main")
	if !ok {
		return "default"
	}
	name, _, ok := cfg.ProviderFor(profile)
	if !ok {
		return "default"
	}
	return name
}
