package search

import (
	"math"
	"sort"
	"sync"
	"time"
)

type providerStatCounters struct {
	name         string
	requests     int
	successes    int
	failures     int
	totalResults int
	totalLatency time.Duration
}

type statsTracker struct {
	mu     sync.Mutex
	byName map[string]*providerStatCounters
}

func newStatsTracker(names []string) *statsTracker {
	tracker := &statsTracker{byName: make(map[string]*providerStatCounters, len(names))}
	for _, name := range names {
		tracker.byName[name] = &providerStatCounters{name: name}
	}
	return tracker
}

func (s *statsTracker) record(name string, success bool, results int, latency time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	counters, ok := s.byName[name]
	if !ok {
		counters = &providerStatCounters{name: name}
		s.byName[name] = counters
	}
	counters.requests++
	counters.totalLatency += latency
	if success {
		counters.successes++
		counters.totalResults += results
	} else {
		counters.failures++
	}
}

func (s *statsTracker) snapshot(name string) ProviderStats {
	s.mu.Lock()
	counters, ok := s.byName[name]
	if !ok {
		counters = &providerStatCounters{name: name}
	}
	requests := counters.requests
	successes := counters.successes
	failures := counters.failures
	totalResults := counters.totalResults
	totalLatency := counters.totalLatency
	s.mu.Unlock()

	availability := float64(successes+1) / float64(requests+2)
	averageLatency := 0.0
	latencyScore := 0.5
	if requests > 0 && totalLatency > 0 {
		averageLatency = float64(totalLatency) / float64(time.Millisecond) / float64(requests)
		latencyScore = 1.0 / (1.0 + averageLatency/1000.0)
	}
	averageResults := 0.0
	qualityScore := 0.5
	if successes > 0 {
		averageResults = float64(totalResults) / float64(successes)
		qualityScore = math.Min(1.0, averageResults/10.0)
	}
	healthy := requests < 2 || float64(successes)/float64(requests) >= 0.5
	score := 0.5*availability + 0.25*latencyScore + 0.25*qualityScore
	return ProviderStats{
		Name:           name,
		Requests:       requests,
		Successes:      successes,
		Failures:       failures,
		TotalResults:   totalResults,
		Availability:   availability,
		AverageLatency: averageLatency,
		AverageResults: averageResults,
		Score:          score,
		Healthy:        healthy,
	}
}

func (s *statsTracker) all(names []string) []ProviderStats {
	stats := make([]ProviderStats, 0, len(names))
	for _, name := range names {
		stats = append(stats, s.snapshot(name))
	}
	sort.Slice(stats, func(i, j int) bool { return stats[i].Name < stats[j].Name })
	return stats
}
