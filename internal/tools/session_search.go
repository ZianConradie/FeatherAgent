package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/sessions"
)

// SessionSearchTool searches local JSONL session history without embeddings or
// a database. It has no dedicated TUI pane.
type SessionSearchTool struct {
	Store          *sessions.Store
	CurrentSession string
	ProjectDir     string
}

func (t *SessionSearchTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{
		Name:        "session_search",
		Description: "Search local session history by keyword. Scopes: current, project or global. Use around_message_id to retrieve surrounding records.",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"},"scope":{"type":"string","enum":["current","project","global"],"default":"project"},"limit":{"type":"integer","default":5},"session_id":{"type":"string"},"around_message_id":{"type":"string"},"window":{"type":"integer","default":5}},"required":[]}`),
	}
}

func (t *SessionSearchTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	if t.Store == nil {
		return "", errors.New("session store is unavailable")
	}
	var input struct {
		Query   string `json:"query"`
		Scope   string `json:"scope"`
		Limit   int    `json:"limit"`
		Session string `json:"session_id"`
		Around  string `json:"around_message_id"`
		Window  int    `json:"window"`
	}
	if err := json.Unmarshal(args, &input); err != nil {
		return "", err
	}
	if strings.TrimSpace(input.Query) == "" && strings.TrimSpace(input.Around) == "" {
		return "", errors.New("query or around_message_id is required")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	scope := input.Scope
	if scope == "" {
		scope = "project"
	}
	if scope == "project" && t.ProjectDir == "" {
		return "", errors.New("project scope requires a working directory")
	}
	matches, err := t.Store.Search(sessions.SearchOptions{
		Query:          input.Query,
		Scope:          scope,
		CurrentSession: t.CurrentSession,
		ProjectDir:     t.ProjectDir,
		SessionID:      input.Session,
		Around:         input.Around,
		Window:         input.Window,
		Limit:          input.Limit,
	})
	if err != nil {
		return "", err
	}
	if len(matches) == 0 {
		return "no session matches", nil
	}
	var out strings.Builder
	fmt.Fprintf(&out, "matches: %d\n", len(matches))
	for _, match := range matches {
		if out.Len() > 12000 {
			out.WriteString("… results truncated\n")
			break
		}
		fmt.Fprintf(&out, "- session %s · record %s · %s · %s\n  %s\n",
			match.SessionID, match.RecordID, match.Type, match.At.UTC().Format("2006-01-02T15:04:05Z"), match.Snippet)
	}
	return strings.TrimRight(out.String(), "\n"), nil
}
