package sessions

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

type RecordPage struct {
	Metadata      Metadata
	Records       []Record
	Offset, Total int
	HasMore       bool
}

// LoadPage decodes only the requested records into memory; the JSONL stream is
// scanned linearly so offsets remain stable and older transcript slices remain reachable.
func (s *Store) LoadPage(id string, offset, limit int) (RecordPage, error) {
	return s.loadPage(id, offset, limit, 0, false, false)
}

const MaxHistoryPageBytes = 8 << 20

func (s *Store) LoadPageBounded(id string, offset, limit int) (RecordPage, error) {
	return s.loadPage(id, offset, limit, MaxHistoryPageBytes, false, false)
}

// LoadPageBefore returns a bounded suffix ending before end.
func (s *Store) LoadPageBefore(id string, end, limit int) (RecordPage, error) {
	if end < 1 || limit < 1 || limit > 1000 {
		return RecordPage{}, errors.New("invalid history page bounds")
	}
	return s.loadPage(id, max(0, end-limit), min(end, limit), MaxHistoryPageBytes, true, false)
}

// loadPageLocked is like loadPage but assumes the caller already holds the
// process lock for the session. It is used by operations that acquire the lock
// once and then read multiple pages without releasing it.
func (s *Store) loadPageLocked(id string, offset, limit, maxBytes int, backwards bool) (RecordPage, error) {
	return s.loadPage(id, offset, limit, maxBytes, backwards, true)
}

func (s *Store) loadPage(id string, offset, limit, maxBytes int, backwards bool, locked bool) (RecordPage, error) {
	if offset < 0 || limit < 1 || limit > 1000 {
		return RecordPage{}, errors.New("invalid history page bounds")
	}
	if !validID(id) {
		return RecordPage{}, fmt.Errorf("invalid session id %q", id)
	}
	if !locked {
		process, e := s.processLock(id)
		if e != nil {
			return RecordPage{}, e
		}
		defer unlockProcess(process)
	}
	b, e := os.ReadFile(filepath.Join(s.Root, id, "session.json"))
	if e != nil {
		return RecordPage{}, e
	}
	var m Metadata
	if e = json.Unmarshal(b, &m); e != nil || m.ID != id {
		return RecordPage{}, errors.New("session metadata is incomplete")
	}
	f, e := os.Open(filepath.Join(s.Root, id, "events.jsonl"))
	if e != nil {
		return RecordPage{}, e
	}
	defer f.Close()
	reader := bufio.NewReader(f)
	page := RecordPage{Metadata: m, Offset: offset}
	index := 0
	pageBytes := 0
	budgetReached := false
	var sizes []int
	for {
		line, er := reader.ReadBytes('\n')
		if len(line) > MaxRecordBytes {
			return RecordPage{}, fmt.Errorf("session record exceeds %d-byte limit", MaxRecordBytes)
		}
		if len(line) > 0 {
			complete := line[len(line)-1] == '\n'
			payload := line
			if complete {
				payload = line[:len(line)-1]
			}
			take := index >= offset && len(page.Records) < limit && !budgetReached
			if backwards {
				take = index >= offset && index-offset < limit
			} else if take && maxBytes > 0 && len(page.Records) > 0 && len(line) > maxBytes-pageBytes {
				budgetReached = true
				take = false
			}
			if !complete || take {
				var r Record
				if json.Unmarshal(payload, &r) != nil || r.Type == "" {
					return RecordPage{}, errors.New("decode session record: invalid JSONL record")
				}
				if take {
					if r.ID == "" {
						r.ID = fmt.Sprintf("legacy-%d", index)
					}
					if backwards {
						for len(page.Records) > 0 && len(line) > maxBytes-pageBytes {
							pageBytes -= sizes[0]
							sizes = sizes[1:]
							page.Records[0] = Record{}
							page.Records = page.Records[1:]
							page.Offset++
						}
						sizes = append(sizes, len(line))
					}
					page.Records = append(page.Records, r)
					pageBytes += len(line)
				}
			} else {
				var header struct {
					Type string `json:"type"`
				}
				if json.Unmarshal(payload, &header) != nil || header.Type == "" {
					return RecordPage{}, errors.New("decode session record: invalid JSONL record")
				}
			}
			index++
		}
		if er != nil {
			if er != io.EOF {
				return RecordPage{}, er
			}
			break
		}
	}
	page.Total = index
	page.HasMore = page.Offset+len(page.Records) < index
	return page, nil
}
