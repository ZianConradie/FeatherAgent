package network

import (
	"sync"
	"time"
)

// Per-domain adaptive limit defaults. These are provisional engineering choices,
// not benchmarked product thresholds. The limiter reacts to server-provided
// rate-limit signals instead of inventing a fixed request budget for every
// domain: a 429 (or any response carrying Retry-After) starts a cooldown, and
// repeated signals for the same host increase the cooldown exponentially.
const (
	domainPenaltyBase = 500 * time.Millisecond
	domainPenaltyMax  = 30 * time.Second
	maxDomainStates   = 256
)

// domainLimiter tracks a bounded, session-local cooldown per host. It never
// blocks longer than maxRetryAfterWait in one request; a longer server-requested
// cooldown makes subsequent requests fail fast with ErrRateLimited so callers are
// not silently stalled for minutes.
type domainLimiter struct {
	mu     sync.Mutex
	states map[string]*domainState
}

type domainState struct {
	cooldownUntil time.Time
	penalty       time.Duration
	lastSeen      time.Time
}

func newDomainLimiter() *domainLimiter {
	return &domainLimiter{states: make(map[string]*domainState)}
}

// delay reports how long a request to host should wait before starting. A zero
// delay means the host has no active cooldown.
func (l *domainLimiter) delay(host string, now time.Time) time.Duration {
	if l == nil || host == "" {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	state, ok := l.states[host]
	if !ok {
		return 0
	}
	if !now.Before(state.cooldownUntil) {
		if state.penalty == 0 {
			delete(l.states, host)
		}
		return 0
	}
	return state.cooldownUntil.Sub(now)
}

// observe records the outcome of one completed response. Successful responses
// clear the host's penalty; 429 responses or any Retry-After signal set or extend
// a cooldown.
func (l *domainLimiter) observe(host string, status int, retryAfter time.Duration, now time.Time) {
	if l == nil || host == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	state := l.states[host]
	if status >= 200 && status < 400 {
		if state != nil {
			state.penalty = 0
			state.lastSeen = now
			if !now.Before(state.cooldownUntil) {
				delete(l.states, host)
			}
		}
		return
	}
	if status != 429 && retryAfter <= 0 {
		return
	}
	if state == nil {
		if len(l.states) >= maxDomainStates {
			l.evictLocked(now)
		}
		state = &domainState{}
		l.states[host] = state
	}
	if state.penalty == 0 {
		state.penalty = domainPenaltyBase
	} else if state.penalty < domainPenaltyMax {
		state.penalty *= 2
		if state.penalty > domainPenaltyMax {
			state.penalty = domainPenaltyMax
		}
	}
	state.lastSeen = now
	wait := state.penalty
	if retryAfter > wait {
		wait = retryAfter
	}
	until := now.Add(wait)
	if until.After(state.cooldownUntil) {
		state.cooldownUntil = until
	}
}

// evictLocked removes expired states, then the least-recently-seen state if the
// map is still at its bound. The caller holds l.mu.
func (l *domainLimiter) evictLocked(now time.Time) {
	for host, state := range l.states {
		if !now.Before(state.cooldownUntil) {
			delete(l.states, host)
		}
	}
	if len(l.states) < maxDomainStates {
		return
	}
	var oldestHost string
	var oldest time.Time
	for host, state := range l.states {
		if oldestHost == "" || state.lastSeen.Before(oldest) {
			oldestHost = host
			oldest = state.lastSeen
		}
	}
	delete(l.states, oldestHost)
}
