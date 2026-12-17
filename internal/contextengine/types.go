// Package contextengine provides a centralized context management foundation
// for FeatherAgent. It tracks context records with stable identifiers, source
// information, timestamps, token estimates and priority metadata to support
// future deduplication, archival, differential reads, cache-aware optimization
// and progressive compaction.
//
// Initially operated in pass-through mode: existing model requests remain
// equivalent. The engine records context metadata without modifying request
// content, preserving conversation history, system instructions, tool
// definitions, permissions and provider compatibility.
//
// The context engine supports main agents and subagents without leaking
// information across sessions. Each session has its own isolated engine
// instance with session-scoped identifiers.
package contextengine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
)

// RecordType identifies the source category of a context record.
type RecordType string

const (
	// TypeSystemPrompt marks the system instruction record.
	TypeSystemPrompt RecordType = "system_prompt"
	// TypeUserMessage marks a user message record.
	TypeUserMessage RecordType = "user_message"
	// TypeAssistantMessage marks an assistant response record.
	TypeAssistantMessage RecordType = "assistant_message"
	// TypeToolResult marks a tool execution result record.
	TypeToolResult RecordType = "tool_result"
	// TypeToolCall marks a tool call request record.
	TypeToolCall RecordType = "tool_call"
	// TypeCompactedContext marks a compacted context summary record.
	TypeCompactedContext RecordType = "compacted_context"
	// TypeSkillIndex marks a skill index fragment record.
	TypeSkillIndex RecordType = "skill_index"
	// TypeSubagentIndex marks a subagent index fragment record.
	TypeSubagentIndex RecordType = "subagent_index"
	// TypeMCPIndex marks an MCP integration index fragment record.
	TypeMCPIndex RecordType = "mcp_index"
	// TypeArchiveRecord marks a persistent archive record.
	TypeArchiveRecord RecordType = "archive_record"
	// TypeHistoricalRead marks a historical file read record.
	TypeHistoricalRead RecordType = "historical_read"
	// TypeHistoricalCommand marks a historical command execution record.
	TypeHistoricalCommand RecordType = "historical_command"
	// TypeHistoricalOutput marks captured command output.
	TypeHistoricalOutput RecordType = "historical_output"
	// TypeContentHash marks a content hash record for duplicate detection.
	TypeContentHash RecordType = "content_hash"
	// TypePriorityClassification marks a priority classification record.
	TypePriorityClassification RecordType = "priority_classification"
)

// Priority indicates the relative importance of a context record for retention
// decisions. Higher values are retained preferentially during compaction.
type Priority int

const (
	// PriorityLow records are candidates for early archival or compaction.
	PriorityLow Priority = -1
	// PriorityNormal records have standard retention priority.
	PriorityNormal Priority = 0
	// PriorityHigh records are important and should be retained longer.
	PriorityHigh Priority = 1
	// PriorityCritical records must be preserved (e.g., system prompt, current turn).
	PriorityCritical Priority = 2
)

// SourceInfo identifies where a context record originated.
type SourceInfo struct {
	// Component is the FeatherAgent component that produced the record
	// (e.g., "runtime", "subagents", "skills", "mcp", "tools").
	Component string `json:"component"`
	// ToolName is the tool name if the record originated from a tool call
	// or result. Empty for non-tool records.
	ToolName string `json:"tool_name,omitempty"`
	// Descriptor is a human-readable description of the record source.
	Descriptor string `json:"descriptor,omitempty"`
}

// ContextRecord represents a unit of context with metadata for tracking,
// prioritization and future optimization operations.
type ContextRecord struct {
	// ID is a stable, unique identifier for this record within its session.
	// The ID format is session-scoped: "<sessionID>:<monotonic>".
	ID string `json:"id"`
	// Type categorizes the record for processing and filtering.
	Type RecordType `json:"type"`
	// Content is the actual context content (text, JSON, etc.).
	Content string `json:"content"`
	// Source describes where the record came from.
	Source SourceInfo `json:"source"`
	// TokenEstimate is an estimated token count for this record's content.
	// This is an approximation used for context management decisions.
	TokenEstimate int `json:"token_estimate"`
	// Priority drives retention decisions during compaction and archival.
	Priority Priority `json:"priority"`
	// CreatedAt is the wall-clock timestamp when the record was created.
	CreatedAt time.Time `json:"created_at"`
	// SessionID scopes the record to a specific session. Records from
	// different sessions must never be mixed or leaked across sessions.
	SessionID string `json:"session_id"`
}

// ContextRecordJSON is the JSON-serializable form of a ContextRecord for
// storage and transmission.
type ContextRecordJSON struct {
	ID            string     `json:"id"`
	Type          RecordType `json:"type"`
	Content       string     `json:"content"`
	Source        SourceInfo `json:"source"`
	TokenEstimate int        `json:"token_estimate"`
	Priority      Priority   `json:"priority"`
	CreatedAt     time.Time  `json:"created_at"`
	SessionID     string     `json:"session_id"`
}

// ToJSON converts a ContextRecord to its JSON-serializable form.
func (r ContextRecord) ToJSON() ContextRecordJSON {
	return ContextRecordJSON{
		ID:            r.ID,
		Type:          r.Type,
		Content:       r.Content,
		Source:        r.Source,
		TokenEstimate: r.TokenEstimate,
		Priority:      r.Priority,
		CreatedAt:     r.CreatedAt,
		SessionID:     r.SessionID,
	}
}

// FromJSON reconstructs a ContextRecord from its JSON form.
func FromJSON(j ContextRecordJSON) ContextRecord {
	return ContextRecord{
		ID:            j.ID,
		Type:          j.Type,
		Content:       j.Content,
		Source:        j.Source,
		TokenEstimate: j.TokenEstimate,
		Priority:      j.Priority,
		CreatedAt:     j.CreatedAt,
		SessionID:     j.SessionID,
	}
}

// UnmarshalBinary implements encoding.BinaryUnmarshaler for gob etc.
func (r *ContextRecord) UnmarshalBinary(data []byte) error {
	return json.Unmarshal(data, r)
}

// MarshalBinary implements encoding.BinaryMarshaler for gob etc.
func (r ContextRecord) MarshalBinary() ([]byte, error) {
	return json.Marshal(r)
}

// ContextIDGenerator generates stable, unique identifiers for context records
// within a session. IDs are session-scoped to prevent cross-session leakage.
type ContextIDGenerator struct {
	sessionID string
	mu        sync.Mutex
	counter   uint64
}

// NewContextIDGenerator creates a new ID generator for the given session.
func NewContextIDGenerator(sessionID string) *ContextIDGenerator {
	return &ContextIDGenerator{
		sessionID: sessionID,
	}
}

// Next returns the next unique ID for this session. IDs are formatted as
// "<sessionID>:<monotonic>" where monotonic is a zero-padded counter.
func (g *ContextIDGenerator) Next() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.counter++
	return fmt.Sprintf("%s:%016d", g.sessionID, g.counter)
}

// SessionID returns the session ID for this generator.
func (g *ContextIDGenerator) SessionID() string {
	return g.sessionID
}

// RecordOption configures a context record during creation.
type RecordOption func(*ContextRecord)

// WithTokenEstimate sets the token estimate for a record.
func WithTokenEstimate(estimate int) RecordOption {
	return func(r *ContextRecord) {
		r.TokenEstimate = estimate
	}
}

// WithPriority sets the priority for a record.
func WithPriority(priority Priority) RecordOption {
	return func(r *ContextRecord) {
		r.Priority = priority
	}
}

// WithSource sets the source information for a record.
func WithSource(component string, toolName string, descriptor string) RecordOption {
	return func(r *ContextRecord) {
		r.Source = SourceInfo{
			Component:  component,
			ToolName:   toolName,
			Descriptor: descriptor,
		}
	}
}

// NewRecord creates a context record with the given parameters.
func NewRecord(id string, recordType RecordType, content string, source SourceInfo, sessionID string, options ...RecordOption) ContextRecord {
	r := ContextRecord{
		ID:            id,
		Type:          recordType,
		Content:       content,
		Source:        source,
		TokenEstimate: 0,
		Priority:      PriorityNormal,
		CreatedAt:     time.Now().UTC(),
		SessionID:     sessionID,
	}
	for _, opt := range options {
		opt(&r)
	}
	return r
}

// ContextSnapshot represents a point-in-time capture of context state.
type ContextSnapshot struct {
	// Records is the set of context records at snapshot time.
	Records []ContextRecord `json:"records"`
	// TotalTokens is the estimated total token count of all records.
	TotalTokens int `json:"total_tokens"`
	// SnapshotAt is the wall-clock timestamp of the snapshot.
	SnapshotAt time.Time `json:"snapshot_at"`
	// SessionID scopes the snapshot to a specific session.
	SessionID string `json:"session_id"`
	// ArchiveCount is the number of archived records.
	ArchiveCount int `json:"archive_count"`
	// CompactionCount is the number of compaction events.
	CompactionCount int `json:"compaction_count"`
	// RecordCount is the number of records in the snapshot.
	RecordCount int `json:"record_count"`
}

// ContextEngine is the interface for context management operations.
// Implementations must be safe for concurrent use within a session.
//
// The engine supports:
//   - Recording context with stable identifiers and metadata
//   - Snapshotting context state for analysis
//   - Deduplication of redundant context
//   - Archival of low-priority historical records
//   - Differential reads (what changed since last snapshot)
//   - Persistent session archive with integrity verification
//   - Content hashing for duplicate detection
//   - Priority classification for context management
//   - Provider request assembly integration
//
// The engine operates in pass-through mode where records are tracked and
// requests are assembled with context awareness while preserving existing
// behavior.
type ContextEngine interface {
	// Record adds a context record to the engine. The record is associated
	// with the engine's session and receives a stable ID if not already set.
	//
	// This method is safe for concurrent use.
	Record(record ContextRecord) ContextRecord

	// RecordMessage records a message (system, user, assistant, tool) as a
	// context record. The record type is inferred from the message role.
	//
	// This method is safe for concurrent use.
	RecordMessage(role string, content string, toolCallID string, sessionID string, options ...RecordOption) ContextRecord

	// RecordToolCall records a tool call request.
	//
	// This method is safe for concurrent use.
	RecordToolCall(toolName string, callID string, arguments string, sessionID string) ContextRecord

	// RecordToolResult records a tool execution result.
	//
	// This method is safe for concurrent use.
	RecordToolResult(toolName string, callID string, output string, errorStr string, sessionID string) ContextRecord

	// RecordAssistantMessage records an assistant message with optional tool calls.
	//
	// This method is safe for concurrent use.
	RecordAssistantMessage(content string, toolCalls []agent.ToolCall, sessionID string) ContextRecord

	// RecordCompaction records a compaction event.
	//
	// This method is safe for concurrent use.
	RecordCompaction(summary string, removedCount int, sessionID string) ContextRecord

	// RecordArchiveRecord records a persistent archive entry.
	//
	// This method is safe for concurrent use.
	RecordArchiveRecord(recordType string, content string, metadata map[string]any, sessionID string) ContextRecord

	// RecordHistoricalRead records a historical file read.
	//
	// This method is safe for concurrent use.
	RecordHistoricalRead(filePath string, readRange string, contentHash string, sessionID string) ContextRecord

	// RecordHistoricalCommand records a historical command execution.
	//
	// This method is safe for concurrent use.
	RecordHistoricalCommand(command string, exitStatus int, sessionID string) ContextRecord

	// RecordHistoricalOutput records captured command output.
	//
	// This method is safe for concurrent use.
	RecordHistoricalOutput(commandID string, output string, exitStatus int, sessionID string) ContextRecord

	// RecordContentHash records a content hash for duplicate detection.
	//
	// This method is safe for concurrent use.
	RecordContentHash(contentHash string, contentRef string, sessionID string) ContextRecord

	// RecordPriorityClassification records a priority classification.
	//
	// This method is safe for concurrent use.
	RecordPriorityClassification(contentID string, classification PriorityClassification, sessionID string) ContextRecord

	// Snapshot captures the current context state for analysis or external
	// consumption. The snapshot includes all records and their aggregate
	// token estimate.
	//
	// This method is safe for concurrent use.
	Snapshot() ContextSnapshot

	// RecordsByType returns all records of a specific type, in creation order.
	//
	// This method is safe for concurrent use.
	RecordsByType(typ RecordType) []ContextRecord

	// TotalTokenEstimate returns the sum of token estimates for all records.
	TotalTokenEstimate() int

	// RecordCount returns the number of records in the engine.
	RecordCount() int

	// Reset clears all records from the engine. This is used when a session
	// ends or context is fully replaced.
	Reset()

	// SessionID returns the session ID this engine is scoped to.
	SessionID() string

	// ProviderRequestContext returns the context to pass to the provider's
	// Stream method, integrating the context engine into the request pipeline.
	//
	// This method is safe for concurrent use.
	ProviderRequestContext(ctx context.Context, model string, effort string, messages []agent.Message, tools []agent.ToolSpec, maxOutputTokens int) (*ProviderRequest, error)

	// AssembleRequest integrates the engine into the live provider request
	// pipeline. It returns the request unchanged: the executable tool registry
	// is the authoritative source of tool schemas.
	//
	// This method is safe for concurrent use.
	AssembleRequest(ctx context.Context, request agent.Request) (agent.Request, error)

	// ClassifyPriority classifies content for priority-based retention.
	//
	// This method is safe for concurrent use.
	ClassifyPriority(contentID string, content string, contextInfo PriorityContext) PriorityClassification

	// FindDuplicates finds potential duplicate records based on content hashes.
	//
	// This method is safe for concurrent use.
	FindDuplicates(contentHash string) []ContextRecord

	// GetArchiveRecords returns archive records for the session.
	//
	// This method is safe for concurrent use.
	GetArchiveRecords(offset, limit int) []ContextRecord
}

// ProviderRequest wraps the information needed to make a provider request,
// augmented with context engine metadata for future optimization.
type ProviderRequest struct {
	// Model is the model identifier.
	Model string
	// Effort is the effort level for the request.
	Effort string
	// Messages are the conversation messages to send to the provider.
	Messages []agent.Message
	// Tools are the tool specifications available to the model.
	Tools []agent.ToolSpec
	// MaxOutputTokens is the maximum tokens for the model's output.
	MaxOutputTokens int
	// ContextSnapshot is the context state at request time, for debugging
	// and future optimization. This is informational only.
	ContextSnapshot ContextSnapshot
	// RecordCount is the number of context records at request time.
	RecordCount int
}

// Validate performs basic validation on a context record.
func ValidateRecord(r ContextRecord) error {
	if r.ID == "" {
		return errors.New("context record ID is required")
	}
	if r.SessionID == "" {
		return errors.New("context record session ID is required")
	}
	if r.Type == "" {
		return errors.New("context record type is required")
	}
	if r.CreatedAt.IsZero() {
		return errors.New("context record created_at is required")
	}
	return nil
}

// PriorityClassification describes how content is classified for retention.
type PriorityClassification struct {
	// Category is the classification category.
	Category string `json:"category"`
	// Priority is the assigned priority level.
	Priority Priority `json:"priority"`
	// Reason explains why this classification was assigned.
	Reason string `json:"reason"`
	// Dependencies are record IDs that this content depends on.
	Dependencies []string `json:"dependencies,omitempty"`
	// References are archive record IDs referenced by this content.
	References []string `json:"references,omitempty"`
}

// PriorityContext provides context for priority classification.
type PriorityContext struct {
	// SessionID is the session being analyzed.
	SessionID string
	// CurrentTurn is the current user/AI interaction turn.
	CurrentTurn string
	// ActiveObjectives are the current active objectives.
	ActiveObjectives []string
	// RecentDiagnostics are recent diagnostic findings.
	RecentDiagnostics []string
	// HistoricalReads are historical file read records.
	HistoricalReads []HistoricalReadInfo
	// HasSystemPrompt indicates if a system prompt is present.
	HasSystemPrompt bool
	// IsSubagent indicates if this is a subagent context.
	IsSubagent bool
}

// HistoricalReadInfo describes a historical file read.
type HistoricalReadInfo struct {
	// FilePath is the path of the file that was read.
	FilePath string
	// ReadRange is the range that was read (e.g., "1-100").
	ReadRange string
	// ContentHash is the hash of the read content.
	ContentHash string
	// Timestamp is when the read occurred.
	Timestamp time.Time
	// RecordID is the context record ID for this read.
	RecordID string
}

// ValidateRecordJSON performs basic validation on a context record JSON form.
func ValidateRecordJSON(j ContextRecordJSON) error {
	if j.ID == "" {
		return errors.New("context record ID is required")
	}
	if j.SessionID == "" {
		return errors.New("context record session ID is required")
	}
	if j.Type == "" {
		return errors.New("context record type is required")
	}
	if j.CreatedAt.IsZero() {
		return errors.New("context record created_at is required")
	}
	return nil
}
