package runtimebuild

import (
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/interaction"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/skills"
	"github.com/featheragent/featheragent/internal/subagents"
	"github.com/featheragent/featheragent/internal/tokens"
	"github.com/featheragent/featheragent/internal/usage"
)

// Candidate owns its runtime bundle and prepared activation values. Tracker and
// counter are borrowed; Close never closes or mutates either shared resource.
type Candidate struct {
	Runtime        agent.Runtime
	Skills         *skills.Manager
	Clarifications *interaction.Broker
	Subagents      *subagents.Manager
	tracker        *usage.Tracker
	counter        *tokens.Counter
	pricing        map[string]usage.Pricing
	activated      bool
	closed         bool
}

// PrepareCandidate builds an independently owned bundle and retains pricing for
// activation. It does not alter shared tracker pricing or migrate todo records.
func PrepareCandidate(workingDir, sessionID string, live, interactive bool, store *sessions.Store, tracker *usage.Tracker, counter *tokens.Counter) (*Candidate, error) {
	runtime, skillsManager, clarifications, subs, pricing, err := build(workingDir, sessionID, live, interactive, store, tracker, counter, false)
	if err != nil {
		return nil, err
	}
	return &Candidate{Runtime: runtime, Skills: skillsManager, Clarifications: clarifications, Subagents: subs, tracker: tracker, counter: counter, pricing: pricing}, nil
}

// Activate installs the already-prepared pricing map. It performs no filesystem
// access or fallible work; candidate disposal before activation is side-effect-free.
func (c *Candidate) Activate() {
	if c == nil || c.closed || c.activated {
		return
	}
	if c.tracker != nil {
		c.tracker.ReplacePricing(c.pricing)
	}
	c.activated = true
}

// Close releases candidate-owned runtime resources exactly once.
func (c *Candidate) Close() error {
	if c == nil || c.closed {
		return nil
	}
	c.closed = true
	if c.Runtime.Close != nil {
		return c.Runtime.Close()
	}
	return nil
}
