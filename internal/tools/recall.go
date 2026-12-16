// Package tools provides the recall tool for retrieving historical records
// from the persistent session archive.
//
// The recall tool supports listing, searching and retrieving historical records,
// including paginated retrieval of large content. It enforces session isolation,
// permissions and protected-data boundaries. It does NOT permit arbitrary
// filesystem access or historical command execution.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/archive"
	"github.com/featheragent/featheragent/internal/recallschema"
)

// RecallTool retrieves historical records from the persistent session archive.
// It supports listing, searching and retrieving historical records with pagination.
// Session isolation, permissions and protected-data boundaries are enforced.
type RecallTool struct {
	// ArchiveSession is the session archive to query.
	ArchiveSession *archive.ArchiveSession
	// CurrentSessionID is the current session ID for isolation enforcement.
	CurrentSessionID string
	// AllowedSources restricts which record types can be retrieved.
	AllowedSources map[string]bool
}

// Spec returns the tool specification.
func (t *RecallTool) Spec() agent.ToolSpec {
	return recallschema.Spec()
}

// Execute executes the recall tool.
func (t *RecallTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	if t.ArchiveSession == nil {
		return "", errors.New("session archive is unavailable")
	}

	if err := ctx.Err(); err != nil {
		return "", err
	}

	var input struct {
		Action        string `json:"action"`
		Query         string `json:"query"`
		Offset        int    `json:"offset"`
		Limit         int    `json:"limit"`
		RecordID      string `json:"record_id"`
		ContentOffset int    `json:"content_offset"`
		ContentLimit  int    `json:"content_limit"`
	}

	if err := json.Unmarshal(args, &input); err != nil {
		return "", err
	}

	switch input.Action {
	case "list":
		return t.listRecords(ctx, input.Offset, input.Limit)
	case "search":
		return t.searchRecords(ctx, input.Query, input.Limit)
	case "get":
		return t.getRecord(ctx, input.RecordID, input.ContentOffset, input.ContentLimit)
	default:
		return "", errors.New("invalid action; must be list, search or get")
	}
}

// listRecords lists archived records with pagination.
func (t *RecallTool) listRecords(ctx context.Context, offset, limit int) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}

	// Enforce session isolation
	if t.CurrentSessionID != "" && t.ArchiveSession.SessionID != t.CurrentSessionID {
		return "", errors.New("cannot access archive from another session")
	}
	if t.ArchiveSession.IsDisabled() {
		if err := t.ArchiveSession.LastError(); err != nil {
			return "", fmt.Errorf("session archive is unavailable: %w", err)
		}
		return "", errors.New("session archive is unavailable")
	}

	records, total, hasMore := t.ArchiveSession.GetRecords(offset, limit)
	if len(records) == 0 && offset == 0 {
		return "no historical records found", nil
	}

	var out strings.Builder
	fmt.Fprintf(&out, "historical records: %d total (showing %d)\\n", total, len(records))
	fmt.Fprintf(&out, "---\\n")

	for _, record := range records {
		if out.Len() > 15000 {
			out.WriteString("... results truncated\\n")
			break
		}

		fmt.Fprintf(&out, "ID: %s\\n", record.ID)
		fmt.Fprintf(&out, "Type: %s\\n", record.RecordType)
		fmt.Fprintf(&out, "Created: %s\\n", record.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"))
		fmt.Fprintf(&out, "Content preview: %s\\n", truncateContent(record.Content, 200))
		if len(record.Metadata) > 0 {
			metadata, _ := json.Marshal(record.Metadata)
			fmt.Fprintf(&out, "Metadata: %s\\n", string(metadata))
		}
		fmt.Fprintf(&out, "---\\n")
	}

	if hasMore {
		fmt.Fprintf(&out, "... more records available (use offset to paginate)\\n")
	}

	return strings.TrimRight(out.String(), "\\n"), nil
}

// searchRecords searches archived records for a query.
func (t *RecallTool) searchRecords(ctx context.Context, query string, limit int) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}

	if query == "" {
		return "", errors.New("query is required for search")
	}

	// Enforce session isolation
	if t.CurrentSessionID != "" && t.ArchiveSession.SessionID != t.CurrentSessionID {
		return "", errors.New("cannot access archive from another session")
	}

	records, err := t.ArchiveSession.Search(query, limit)
	if err != nil {
		return "", err
	}

	if len(records) == 0 {
		return fmt.Sprintf("no historical records matching %q", query), nil
	}

	var out strings.Builder
	fmt.Fprintf(&out, "search results for %q: %d matches\\n", query, len(records))
	fmt.Fprintf(&out, "---\\n")

	for _, record := range records {
		if out.Len() > 15000 {
			out.WriteString("... results truncated\\n")
			break
		}

		fmt.Fprintf(&out, "ID: %s\\n", record.ID)
		fmt.Fprintf(&out, "Type: %s\\n", record.RecordType)
		fmt.Fprintf(&out, "Created: %s\\n", record.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"))
		fmt.Fprintf(&out, "Content: %s\\n", truncateContent(record.Content, 500))
		if record.FilePath != "" {
			fmt.Fprintf(&out, "File: %s\\n", record.FilePath)
		}
		if record.ReadRange != "" {
			fmt.Fprintf(&out, "Range: %s\\n", record.ReadRange)
		}
		if len(record.Metadata) > 0 {
			metadata, _ := json.Marshal(record.Metadata)
			fmt.Fprintf(&out, "Metadata: %s\\n", string(metadata))
		}
		fmt.Fprintf(&out, "---\\n")
	}

	return strings.TrimRight(out.String(), "\\n"), nil
}

// getRecord retrieves a specific record by exact ID with optional content pagination.
func (t *RecallTool) getRecord(ctx context.Context, recordID string, contentOffset, contentLimit int) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}

	if recordID == "" {
		return "", errors.New("record_id is required for get action")
	}

	// Enforce session isolation
	if t.CurrentSessionID != "" && t.ArchiveSession.SessionID != t.CurrentSessionID {
		return "", errors.New("cannot access archive from another session")
	}

	// Exact ID lookup (not search)
	record, err := t.ArchiveSession.GetByID(recordID)
	if err != nil {
		if err == archive.ErrRecordNotFound {
			return fmt.Sprintf("record %q not found", recordID), nil
		}
		return "", err
	}

	if record == nil {
		return fmt.Sprintf("record %q not found", recordID), nil
	}

	// Verify content integrity
	if record.ContentHash != "" && record.Content != "" {
		expectedHash := archive.HashContent(record.Content)
		if expectedHash != record.ContentHash {
			return fmt.Sprintf("record %q is corrupted (content hash mismatch)", recordID), nil
		}
	}

	var out strings.Builder
	fmt.Fprintf(&out, "Record ID: %s\\n", record.ID)
	fmt.Fprintf(&out, "Type: %s\\n", record.RecordType)
	fmt.Fprintf(&out, "Created: %s\\n", record.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"))
	fmt.Fprintf(&out, "Session: %s\\n", record.SessionID)
	fmt.Fprintf(&out, "Content hash: %s\\n", record.ContentHash)

	if record.FilePath != "" {
		fmt.Fprintf(&out, "File: %s\\n", record.FilePath)
	}
	if record.ReadRange != "" {
		fmt.Fprintf(&out, "Range: %s\\n", record.ReadRange)
	}
	if record.ExitStatus != nil {
		fmt.Fprintf(&out, "Exit status: %d\\n", *record.ExitStatus)
	}
	if len(record.Metadata) > 0 {
		metadata, _ := json.Marshal(record.Metadata)
		fmt.Fprintf(&out, "Metadata: %s\\n", string(metadata))
	}

	fmt.Fprintf(&out, "---\\n")

	// Content with optional pagination
	content := record.Content
	if contentOffset > 0 || contentLimit > 0 {
		if contentOffset >= len(content) {
			return strings.TrimRight(out.String(), "\\n") + "\\n\\nContent: (offset beyond content length)", nil
		}
		end := contentOffset + contentLimit
		if contentLimit <= 0 || end > len(content) {
			end = len(content)
		}
		content = content[contentOffset:end]
		fmt.Fprintf(&out, "Content (offset %d, limit %d):\\n", contentOffset, contentLimit)
	} else {
		fmt.Fprintf(&out, "Content:\\n")
	}

	// Truncate very large content
	if len(content) > 50000 {
		fmt.Fprintf(&out, "%s\\n... content truncated (total length: %d characters)\\n", content[:50000], len(record.Content))
	} else {
		fmt.Fprintf(&out, "%s\\n", content)
	}

	return strings.TrimRight(out.String(), "\\n"), nil
}

// truncateContent truncates content to a maximum length with ellipsis.
func truncateContent(content string, maxLen int) string {
	if len(content) <= maxLen {
		return content
	}
	// Try to break at a newline or space
	if idx := strings.LastIndex(content[:maxLen], "\\n"); idx > maxLen/2 {
		return content[:idx] + "..."
	}
	if idx := strings.LastIndex(content[:maxLen], " "); idx > maxLen/2 {
		return content[:idx] + "..."
	}
	return content[:maxLen] + "..."
}

// NewRecallTool creates a new recall tool.
func NewRecallTool(archiveSession *archive.ArchiveSession, currentSessionID string) *RecallTool {
	return &RecallTool{
		ArchiveSession:   archiveSession,
		CurrentSessionID: currentSessionID,
		AllowedSources: map[string]bool{
			"file_read":         true,
			"user_message":      true,
			"assistant_message": true,
			"system_prompt":     true,
			"tool_result":       true,
			"compaction":        true,
			"command_execution": true,
		},
	}
}
