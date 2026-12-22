package search

import (
	"math"
	"sort"
)

type aggregatedInput struct {
	provider string
	results  []ProviderResult
}

type aggregateEntry struct {
	canonical   string
	title       string
	url         string
	description string
	score       float64
	bestRank    int
	bestOrder   int
	provider    string
	providers   []string
	seen        map[string]bool
}

// aggregateResults performs deterministic reciprocal rank fusion over provider
// results in the supplied provider order. It validates URLs, deduplicates by
// canonical URL, retains attribution and returns at most maxResults entries.
func aggregateResults(inputs []aggregatedInput, maxResults int) []Result {
	entries := make(map[string]*aggregateEntry)
	for inputIndex, input := range inputs {
		for rankIndex, raw := range input.results {
			rank := rankIndex + 1
			normalized, canonical, ok := CanonicalizeURL(raw.URL)
			if !ok {
				continue
			}
			title := sanitizeText(raw.Title, maxProviderTitleRunes)
			description := sanitizeText(raw.Description, maxProviderDescription)
			entry, exists := entries[canonical]
			if !exists {
				entry = &aggregateEntry{
					canonical:   canonical,
					title:       title,
					url:         normalized,
					description: description,
					bestRank:    rank,
					bestOrder:   inputIndex,
					provider:    input.provider,
					seen:        make(map[string]bool),
				}
				entries[canonical] = entry
			} else if betterSource(rank, inputIndex, entry.bestRank, entry.bestOrder) {
				entry.bestRank = rank
				entry.bestOrder = inputIndex
				entry.provider = input.provider
				entry.url = normalized
				if title != "" {
					entry.title = title
				}
				if description != "" {
					entry.description = description
				}
			}
			if entry.seen[input.provider] {
				continue
			}
			entry.seen[input.provider] = true
			entry.providers = append(entry.providers, input.provider)
			entry.score += 1.0 / (RRFConstant + float64(rank))
			if entry.title == "" && title != "" {
				entry.title = title
			}
			if entry.description == "" && description != "" {
				entry.description = description
			}
		}
	}

	ordered := make([]*aggregateEntry, 0, len(entries))
	for _, entry := range entries {
		ordered = append(ordered, entry)
	}
	sort.Slice(ordered, func(i, j int) bool {
		left, right := ordered[i], ordered[j]
		if left.score != right.score {
			return left.score > right.score
		}
		if left.bestRank != right.bestRank {
			return left.bestRank < right.bestRank
		}
		if left.canonical != right.canonical {
			return left.canonical < right.canonical
		}
		if left.title != right.title {
			return left.title < right.title
		}
		return left.provider < right.provider
	})

	if maxResults > 0 && len(ordered) > maxResults {
		ordered = ordered[:maxResults]
	}
	results := make([]Result, 0, len(ordered))
	for index, entry := range ordered {
		providers := append([]string(nil), entry.providers...)
		results = append(results, Result{
			Rank:        index + 1,
			Title:       entry.title,
			URL:         entry.url,
			Description: entry.description,
			Provider:    entry.provider,
			Providers:   providers,
			Score:       math.Round(entry.score*1e9) / 1e9,
		})
	}
	return results
}

func betterSource(rank, order, bestRank, bestOrder int) bool {
	if rank != bestRank {
		return rank < bestRank
	}
	return order < bestOrder
}
