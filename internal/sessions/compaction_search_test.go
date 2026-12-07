package sessions

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
)

type sessionCompactor struct {
	result agent.CompactionResult
	err    error
	calls  int
}

func (c *sessionCompactor) Compact(context.Context, agent.CompactionRequest) (agent.CompactionResult, error) {
	c.calls++
	return c.result, c.err
}

func TestManualCompactionKeepsOriginalJSONLAndUsesReplacementContext(t *testing.T) {
	store := NewStore(t.TempDir())
	metadata, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range []Record{
		{Type: "user_message", Content: "original question"},
		{Type: "assistant_delta", Content: "original answer"},
		{Type: "user_message", Content: "original follow-up"},
	} {
		if err := store.Append(metadata.ID, record); err != nil {
			t.Fatal(err)
		}
	}
	compactor := &sessionCompactor{result: agent.CompactionResult{
		Summary: "summary kept",
		Context: []agent.Message{{Role: "system", Content: "summary kept"}, {Role: "user", Content: "original follow-up"}},
		Removed: 2,
	}}
	invalidations := 0
	runtime := &Runtime{
		Agent:   agent.Runtime{Compactor: compactor, InvalidateContext: func() { invalidations++ }},
		Store:   store,
		Session: metadata,
	}
	result, err := runtime.Compact(context.Background())
	if err != nil || result.Removed != 2 || invalidations != 1 {
		t.Fatalf("result=%+v err=%v invalidations=%d", result, err, invalidations)
	}
	session, err := store.Load(metadata.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(session.Records) != 4 || session.Records[0].Content != "original question" || session.Records[3].Type != "compaction" {
		t.Fatalf("original records were not preserved: %+v", session.Records)
	}
	if len(session.Messages) != 2 || session.Messages[0].Content != "summary kept" || session.Messages[1].Content != "original follow-up" {
		t.Fatalf("replayed context = %+v", session.Messages)
	}
	if err := store.Append(metadata.ID, Record{Type: "user_message", Content: "after compaction"}); err != nil {
		t.Fatal(err)
	}
	session, err = store.Load(metadata.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(session.Messages) != 3 || session.Messages[2].Content != "after compaction" {
		t.Fatalf("later records were not appended to replacement context: %+v", session.Messages)
	}
}

func TestManualCompactionFailureOrNoOpDoesNotAppend(t *testing.T) {
	store := NewStore(t.TempDir())
	metadata, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append(metadata.ID, Record{Type: "user_message", Content: "keep me"}); err != nil {
		t.Fatal(err)
	}
	invalidations := 0
	runtime := &Runtime{
		Agent:   agent.Runtime{Compactor: &sessionCompactor{err: errors.New("provider down")}, InvalidateContext: func() { invalidations++ }},
		Store:   store,
		Session: metadata,
	}
	if _, err := runtime.Compact(context.Background()); err == nil {
		t.Fatal("compaction failure was not returned")
	}
	runtime.Agent.Compactor = &sessionCompactor{result: agent.CompactionResult{Context: []agent.Message{{Role: "user", Content: "keep me"}}}}
	if _, err := runtime.Compact(context.Background()); err != nil {
		t.Fatal(err)
	}
	session, err := store.Load(metadata.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(session.Records) != 1 || invalidations != 0 {
		t.Fatalf("failed/no-op compaction changed state: records=%d invalidations=%d", len(session.Records), invalidations)
	}
}

func TestSearchAroundStaysCenteredBeyondResultLimit(t *testing.T) {
	store := NewStore(t.TempDir())
	metadata, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 9; i++ {
		if err := store.Append(metadata.ID, Record{Type: "user_message", Content: fmt.Sprintf("message-%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err := store.Load(metadata.ID)
	if err != nil {
		t.Fatal(err)
	}
	matches, err := store.Search(SearchOptions{Scope: "current", CurrentSession: metadata.ID, Around: loaded.Records[4].ID, Window: 3})
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 7 || matches[0].Snippet != "message-1" || matches[3].RecordID != loaded.Records[4].ID || matches[6].Snippet != "message-7" {
		t.Fatalf("centered around matches = %+v", matches)
	}
}

func TestSessionSearchScopesAroundAndCompactedHistory(t *testing.T) {
	store := NewStore(t.TempDir())
	projectA := t.TempDir()
	projectB := t.TempDir()
	current, err := store.Create(projectA)
	if err != nil {
		t.Fatal(err)
	}
	other, err := store.Create(projectB)
	if err != nil {
		t.Fatal(err)
	}
	records := []Record{
		{Type: "user_message", Content: "first needle context"},
		{Type: "assistant_delta", Content: "answer without match"},
		{Type: "user_message", Content: "third message"},
	}
	for _, record := range records {
		if err := store.Append(current.ID, record); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Append(other.ID, Record{Type: "user_message", Content: "other needle"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(current.ID, Record{Type: "compaction", Content: "compacted summary", Context: []agent.Message{{Role: "system", Content: "remember needle in compacted history"}}}); err != nil {
		t.Fatal(err)
	}

	currentMatches, err := store.Search(SearchOptions{Query: "needle", Scope: "current", CurrentSession: current.ID, ProjectDir: projectA})
	if err != nil {
		t.Fatal(err)
	}
	if len(currentMatches) != 2 || currentMatches[0].SessionID != current.ID || currentMatches[1].Type != "compacted_system" {
		t.Fatalf("current matches = %+v", currentMatches)
	}
	projectMatches, err := store.Search(SearchOptions{Query: "needle", Scope: "project", CurrentSession: current.ID, ProjectDir: projectA})
	if err != nil {
		t.Fatal(err)
	}
	for _, match := range projectMatches {
		if match.SessionID != current.ID {
			t.Fatalf("project scope leaked another project: %+v", match)
		}
	}
	global, err := store.Search(SearchOptions{Query: "needle", Scope: "global", CurrentSession: current.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(global) != 3 {
		t.Fatalf("global matches = %+v", global)
	}

	loaded, err := store.Load(current.ID)
	if err != nil {
		t.Fatal(err)
	}
	target := loaded.Records[1].ID
	around, err := store.Search(SearchOptions{Scope: "current", CurrentSession: current.ID, Around: target, Window: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(around) != 3 || around[0].RecordID != loaded.Records[0].ID || around[2].RecordID != loaded.Records[2].ID {
		t.Fatalf("around matches = %+v", around)
	}

	limited, err := store.Search(SearchOptions{Query: "needle", Scope: "global", Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(limited) != 1 {
		t.Fatalf("limit was not enforced: %+v", limited)
	}
	if _, err := store.Search(SearchOptions{Query: "needle", Scope: "project"}); err == nil {
		t.Fatal("project scope without a directory was accepted")
	}
}
