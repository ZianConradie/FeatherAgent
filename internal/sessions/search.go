package sessions

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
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
	Index     int
	Type      string
	At        time.Time
	Snippet   string
}

// Preview returns at most limit trailing records without materializing history.
func (s *Store) Preview(id string, limit int) ([]Record, error) {
	if limit < 1 || limit > 100 {
		return nil, errors.New("preview limit must be between 1 and 100")
	}
	first, err := s.LoadPage(id, 0, 1)
	if err != nil {
		return nil, err
	}
	off := max(0, first.Total-limit)
	page, err := s.LoadPage(id, off, limit)
	if err != nil {
		return nil, err
	}
	return page.Records, nil
}

// Search scans JSONL records with case-insensitive keywords. It never uses
// embeddings, a database or a background service.
func (s *Store) Search(options SearchOptions) ([]SearchMatch, error) {
	return s.SearchContext(context.Background(), options)
}
func (s *Store) SearchContext(ctx context.Context, options SearchOptions) ([]SearchMatch, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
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
	limit = min(limit, 20)
	window := options.Window
	if window <= 0 {
		window = 5
	}
	window = min(window, 20)
	items, err := s.List()
	if err != nil {
		return nil, err
	}
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.After(items[j].CreatedAt) })
	query := strings.ToLower(strings.TrimSpace(options.Query))
	var matches []SearchMatch
	for _, m := range items {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if options.SessionID != "" && m.ID != options.SessionID || scope == "current" && m.ID != options.CurrentSession || scope == "project" && m.WorkingDir != options.ProjectDir {
			continue
		}
		if options.Around != "" {
			found, e := s.findAroundContext(ctx, m.ID, options.Around, window)
			if e != nil {
				continue
			}
			if found != nil {
				return found, nil
			}
			continue
		}
		if query == "" {
			continue
		}
		if e := s.scanSearchFileContext(ctx, m.ID, query, limit, &matches); e != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue
		}
		if len(matches) >= limit {
			return matches[:limit], nil
		}
	}
	return matches, nil
}
func (s *Store) scanSearchFile(id, query string, limit int, out *[]SearchMatch) error {
	return s.scanSearchFileContext(context.Background(), id, query, limit, out)
}
func (s *Store) scanSearchFileContext(ctx context.Context, id, query string, limit int, out *[]SearchMatch) error {
	if !validID(id) {
		return fmt.Errorf("invalid session id %q", id)
	}
	process, lockErr := s.processLock(id)
	if lockErr != nil {
		return lockErr
	}
	defer unlockProcess(process)
	f, e := os.Open(filepath.Join(s.Root, id, "events.jsonl"))
	if e != nil {
		return e
	}
	defer f.Close()
	r := bufio.NewReader(f)
	index := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		line, er := r.ReadBytes('\n')

		if len(line) > MaxRecordBytes {
			return fmt.Errorf("session record exceeds limit")
		}
		if len(line) > 0 {
			var rec Record
			if json.Unmarshal(line, &rec) == nil {
				matched := matchesRecord(rec, query)
				if matched {
					match := matchRecord(id, rec)
					match.Index = index
					*out = append(*out, match)
				} else if rec.Type == "compaction" {
					for _, msg := range rec.Context {
						if strings.Contains(strings.ToLower(msg.Content), query) {
							*out = append(*out, SearchMatch{SessionID: id, RecordID: rec.ID, Index: index, Type: "compacted_" + msg.Role, At: rec.At, Snippet: snippet(msg.Content)})
							break
						}
					}
				}
				if len(*out) >= limit {
					return nil
				}
			}
			index++
		}
		if er != nil {
			if er == io.EOF {
				return nil
			}
			return er
		}
	}
}
func compactedMatch(r Record, q string) bool {
	if r.Type == "compaction" {
		for _, m := range r.Context {
			if strings.Contains(strings.ToLower(m.Content), q) {
				return true
			}
		}
	}
	return false
}
func (s *Store) findAround(id, target string, window int) ([]SearchMatch, error) {
	return s.findAroundContext(context.Background(), id, target, window)
}
func (s *Store) findAroundContext(ctx context.Context, id, target string, window int) ([]SearchMatch, error) {
	if !validID(id) {
		return nil, fmt.Errorf("invalid session id %q", id)
	}
	process, lockErr := s.processLock(id)
	if lockErr != nil {
		return nil, lockErr
	}
	defer unlockProcess(process)
	const pageSize = 256
	for off := 0; ; off += pageSize {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page, err := s.loadPageLocked(id, off, pageSize, 0, false)
		if err != nil {
			return nil, err
		}
		for i, r := range page.Records {
			if r.ID == target {
				begin := max(0, off+i-window)
				tail, err := s.loadPageLocked(id, begin, 2*window+1, 0, false)
				if err != nil {
					return nil, err
				}
				out := make([]SearchMatch, 0, len(tail.Records))
				for _, record := range tail.Records {
					match := matchRecord(id, record)
					match.Index = begin + len(out)
					out = append(out, match)
				}
				return out, nil
			}
		}
		if !page.HasMore {
			return nil, nil
		}
	}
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

// ScanSubagentRecords streams the session JSONL and returns only the records
// that describe subagent lifecycle and activity. The file is decoded line by
// line with a cheap type/agent header check, so memory stays bounded by the
// number of subagent records rather than the size of the transcript.
func (s *Store) ScanSubagentRecords(id string) ([]Record, error) {
	if !validID(id) {
		return nil, fmt.Errorf("invalid session id %q", id)
	}
	process, lockErr := s.processLock(id)
	if lockErr != nil {
		return nil, lockErr
	}
	defer unlockProcess(process)
	f, err := os.Open(filepath.Join(s.Root, id, "events.jsonl"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := bufio.NewReader(f)
	var out []Record
	for {
		line, readErr := r.ReadBytes('\n')
		if len(line) > MaxRecordBytes {
			return nil, fmt.Errorf("session record exceeds %d-byte limit", MaxRecordBytes)
		}
		if len(line) > 0 {
			var header struct {
				AgentID string `json:"agent_id"`
				Type    string `json:"type"`
			}
			if json.Unmarshal(line, &header) != nil {
				return nil, errors.New("decode session record: invalid JSONL record")
			}
			if header.AgentID != "" && strings.HasPrefix(header.Type, "subagent_") {
				var record Record
				if json.Unmarshal(line, &record) != nil || record.Type == "" {
					return nil, errors.New("decode session record: invalid JSONL record")
				}
				if record.ID == "" {
					record.ID = fmt.Sprintf("legacy-%d", len(out))
				}
				out = append(out, record)
			}
		}
		if readErr != nil {
			if readErr != io.EOF {
				return nil, readErr
			}
			break
		}
	}
	return out, nil
}
