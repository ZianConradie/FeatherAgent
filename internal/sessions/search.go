package sessions

import (
	"errors"
	"sort"
	"strings"
	"time"
)

type SearchOptions struct {
	Query          string
	Scope          string
	CurrentSession string
	ProjectDir     string
	SessionID      string
	Around         string
	Window         int
	Limit          int
}

type SearchMatch struct {
	SessionID string
	RecordID  string
	Type      string
	At        time.Time
	Snippet   string
}

// Search scans JSONL records with case-insensitive keywords. It never uses
// embeddings, a database or a background service.
func (s *Store) Search(options SearchOptions) ([]SearchMatch, error) {
	scope := strings.ToLower(strings.TrimSpace(options.Scope))
	if scope == "" {
		scope = "project"
	}
	if scope != "current" && scope != "project" && scope != "global" {
		return nil, errors.New("scope must be current, project or global")
	}
	if scope == "current" && options.CurrentSession == "" {
		return nil, errors.New("current session is unavailable")
	}
	if scope == "project" && options.ProjectDir == "" {
		return nil, errors.New("project scope requires a working directory")
	}
	limit := options.Limit
	if limit <= 0 {
		limit = 5
	}
	if limit > 20 {
		limit = 20
	}
	window := options.Window
	if window <= 0 {
		window = 5
	}
	if window > 20 {
		window = 20
	}
	items, err := s.List()
	if err != nil {
		return nil, err
	}
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.After(items[j].CreatedAt) })
	var matches []SearchMatch
	query := strings.ToLower(strings.TrimSpace(options.Query))
	for _, metadata := range items {
		if options.SessionID != "" && metadata.ID != options.SessionID {
			continue
		}
		if scope == "current" && metadata.ID != options.CurrentSession {
			continue
		}
		if scope == "project" && options.ProjectDir != "" && metadata.WorkingDir != options.ProjectDir {
			continue
		}
		session, err := s.Load(metadata.ID)
		if err != nil {
			continue
		}
		if options.Around != "" {
			if index := recordIndex(session.Records, options.Around); index >= 0 {
				start := max(0, index-window)
				end := min(len(session.Records), index+window+1)
				for _, record := range session.Records[start:end] {
					matches = append(matches, matchRecord(metadata.ID, record))
				}
				// Surrounding-message retrieval is bounded by its window, not the
				// search-result limit, so the referenced record stays centered.
				return matches, nil
			}
			continue
		}
		if query == "" {
			continue
		}
		for _, record := range session.Records {
			if matchesRecord(record, query) {
				matches = append(matches, matchRecord(metadata.ID, record))
			} else if record.Type == "compaction" {
				for _, message := range record.Context {
					if strings.Contains(strings.ToLower(message.Content), query) {
						matches = append(matches, SearchMatch{
							SessionID: metadata.ID,
							RecordID:  record.ID,
							Type:      "compacted_" + message.Role,
							At:        record.At,
							Snippet:   snippet(message.Content),
						})
						break
					}
				}
			}
			if len(matches) >= limit {
				return matches, nil
			}
		}
	}
	return matches, nil
}

func recordIndex(records []Record, id string) int {
	for i, record := range records {
		if record.ID == id {
			return i
		}
	}
	return -1
}

func matchesRecord(record Record, query string) bool {
	fields := []string{record.Content, record.Output, record.Error, record.ToolName, record.Type}
	if record.Call != nil {
		fields = append(fields, record.Call.Name, string(record.Call.Arguments))
	}
	for _, call := range record.Calls {
		fields = append(fields, call.Name, string(call.Arguments))
	}
	for _, field := range fields {
		if strings.Contains(strings.ToLower(field), query) {
			return true
		}
	}
	return false
}

func matchRecord(sessionID string, record Record) SearchMatch {
	text := record.Content
	if text == "" {
		text = record.Output
	}
	if text == "" {
		text = record.Error
	}
	if text == "" && record.Call != nil {
		text = record.Call.Name + " " + string(record.Call.Arguments)
	}
	if text == "" && len(record.Calls) > 0 {
		text = record.Calls[0].Name + " " + string(record.Calls[0].Arguments)
	}
	return SearchMatch{SessionID: sessionID, RecordID: record.ID, Type: record.Type, At: record.At, Snippet: snippet(text)}
}

func snippet(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) <= 240 {
		return text
	}
	return text[:240] + "…"
}
