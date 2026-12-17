// Package contextengine provides a centralized context management foundation
// for FeatherAgent.
//
// This file implements the core ContextEngine with initial pass-through mode.
// The engine tracks context records with metadata but does not modify model
// requests. Future optimizations (deduplication, archival, differential reads,
// cache-aware optimization, progressive compaction) will be added through the
// same interface without breaking existing behavior.
package contextengine

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
)

// Compile-time assertion that the engine satisfies the request-assembly
// contract used by agent.Runtime.
var _ agent.RequestAssembler = (*engine)(nil)

// AssembleRequest implements agent.RequestAssembler. The executable tool
// registry is the authoritative source of tool schemas, so assembly is a
// pass-through: it never injects or rewrites tool definitions. The engine is
// still the single integration point for request metadata.
func (e *engine) AssembleRequest(ctx context.Context, request agent.Request) (agent.Request, error) {
	if err := ctx.Err(); err != nil {
		return agent.Request{}, err
	}
	// Observe the active model context without rewriting it. Earlier messages
	// stay byte-for-byte stable for provider cache prefixes; the observation
	// keeps deduplication and differential references grounded in content that
	// is actually still present.
	e.syncActiveContext(request.Messages)
	return request, nil
}

// DefaultPriorityForType returns the default priority for a record type.
// System prompts are critical; tool calls/results are normal; user/assistant
// messages are normal unless they are recent.
func DefaultPriorityForType(typ RecordType) Priority {
	switch typ {
	case TypeSystemPrompt:
		return PriorityCritical
	case TypeCompactedContext:
		return PriorityHigh
	case TypeToolCall, TypeToolResult:
		return PriorityNormal
	default:
		return PriorityNormal
	}
}

// DefaultTokenEstimateForType returns a rough token estimate per character
// for a record type. This is a heuristic used when no better estimate is
// available. The estimate is approximately 1 token per 4 characters for
// English text, adjusted by type.
func DefaultTokenEstimateForType(typ RecordType, content string) int {
	// Rough heuristic: ~1 token per 4 characters for English text
	// Adjust based on type (some types have more structural overhead)
	base := len(content) / 4
	switch typ {
	case TypeSystemPrompt:
		return base // System prompts are usually dense text
	case TypeToolResult:
		return base / 2 // Tool results can be verbose but often have low information density
	case TypeSkillIndex, TypeSubagentIndex, TypeMCPIndex:
		return base // Index entries are concise
	default:
		return base
	}
}

// DefaultSourceForType returns the default source information for a record
// type when more specific information is not available.
func DefaultSourceForType(typ RecordType) SourceInfo {
	switch typ {
	case TypeSystemPrompt:
		return SourceInfo{Component: "runtime", Descriptor: "system instruction"}
	case TypeUserMessage:
		return SourceInfo{Component: "runtime", Descriptor: "user message"}
	case TypeAssistantMessage:
		return SourceInfo{Component: "runtime", Descriptor: "assistant response"}
	case TypeToolCall:
		return SourceInfo{Component: "runtime", Descriptor: "tool call"}
	case TypeToolResult:
		return SourceInfo{Component: "runtime", Descriptor: "tool result"}
	case TypeSkillIndex:
		return SourceInfo{Component: "skills", Descriptor: "skill index"}
	case TypeSubagentIndex:
		return SourceInfo{Component: "subagents", Descriptor: "subagent index"}
	case TypeMCPIndex:
		return SourceInfo{Component: "mcp", Descriptor: "MCP integration index"}
	case TypeCompactedContext:
		return SourceInfo{Component: "compaction", Descriptor: "compacted context summary"}
	default:
		return SourceInfo{Component: "unknown", Descriptor: "unknown source"}
	}
}

// messageRoleToRecordType maps message roles to context record types.
func messageRoleToRecordType(role string) RecordType {
	switch role {
	case "system":
		return TypeSystemPrompt
	case "user":
		return TypeUserMessage
	case "assistant":
		return TypeAssistantMessage
	case "tool":
		return TypeToolResult
	default:
		return TypeUserMessage
	}
}

// engine is the default ContextEngine implementation.
// It operates in pass-through mode with context-aware request assembly:
// records are tracked and requests are assembled with context metadata
// while preserving existing behavior.
type engine struct {
	mu             sync.RWMutex
	sessionID      string
	idGen          *ContextIDGenerator
	records        []ContextRecord
	recordIndex    map[RecordType][]int // indices into records slice by type
	contentHashes  map[string][]int     // content hash to record indices
	archiveRecords []ContextRecord      // persistent archive records
	archiveIndex   int                  // monotonic counter for archive records
	pipeline       *pipelineState       // tool-result optimization pipeline
}

// New creates a new ContextEngine for the given session.
// The engine is isolated to the session and will not leak information
// across sessions. It integrates with the request pipeline while preserving
// existing behavior.
func New(sessionID string) ContextEngine {
	return &engine{
		sessionID:      sessionID,
		idGen:          NewContextIDGenerator(sessionID),
		records:        make([]ContextRecord, 0, 64),
		recordIndex:    make(map[RecordType][]int),
		contentHashes:  make(map[string][]int),
		archiveRecords: make([]ContextRecord, 0, 32),
		archiveIndex:   0,
		pipeline:       newPipelineState(sessionID),
	}
}

// Record adds a context record to the engine. If the record has no ID, one is
// generated. The record is validated and associated with the engine's session.
//
// This method is safe for concurrent use.
func (e *engine) Record(record ContextRecord) ContextRecord {
	if record.ID == "" {
		record.ID = e.idGen.Next()
	}
	if err := ValidateRecord(record); err != nil {
		record.ID = e.idGen.Next()
		record.SessionID = e.sessionID
		record.CreatedAt = time.Now().UTC()
	}
	if record.SessionID == "" {
		record.SessionID = e.sessionID
	}
	if record.CreatedAt.IsZero() {
		record.CreatedAt = time.Now().UTC()
	}
	if record.Priority == 0 {
		record.Priority = DefaultPriorityForType(record.Type)
	}
	if record.TokenEstimate == 0 {
		record.TokenEstimate = DefaultTokenEstimateForType(record.Type, record.Content)
	}
	if record.Source.Component == "" {
		record.Source = DefaultSourceForType(record.Type)
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	e.records = append(e.records, record)
	e.recordIndex[record.Type] = append(e.recordIndex[record.Type], len(e.records)-1)

	return record
}

// RecordToolCall records a tool call request.
func (e *engine) RecordToolCall(toolName string, callID string, arguments string, sessionID string) ContextRecord {
	record := ContextRecord{
		Type:          TypeToolCall,
		Content:       fmt.Sprintf("Tool call: %s (id: %s)", toolName, callID),
		Source:        SourceInfo{Component: "runtime", ToolName: toolName, Descriptor: "tool call"},
		Priority:      PriorityNormal,
		TokenEstimate: DefaultTokenEstimateForType(TypeToolCall, arguments),
		CreatedAt:     time.Now().UTC(),
		SessionID:     sessionID,
	}
	record.Content = fmt.Sprintf("%s\nArguments: %s", record.Content, arguments)
	return e.Record(record)
}

// RecordToolResult records a tool execution result.
func (e *engine) RecordToolResult(toolName string, callID string, output string, errorStr string, sessionID string) ContextRecord {
	record := ContextRecord{
		Type:          TypeToolResult,
		Source:        SourceInfo{Component: "runtime", ToolName: toolName, Descriptor: "tool result"},
		Priority:      PriorityNormal,
		TokenEstimate: DefaultTokenEstimateForType(TypeToolResult, output),
		CreatedAt:     time.Now().UTC(),
		SessionID:     sessionID,
	}
	if errorStr != "" {
		record.Content = fmt.Sprintf("Tool error: %s", errorStr)
		record.Priority = PriorityHigh
	} else {
		record.Content = output
	}
	record.Source.ToolName = toolName
	record.ID = callID
	return e.Record(record)
}

// RecordAssistantMessage records an assistant message with optional tool calls.
func (e *engine) RecordAssistantMessage(content string, toolCalls []agent.ToolCall, sessionID string) ContextRecord {
	record := ContextRecord{
		Type:          TypeAssistantMessage,
		Content:       content,
		Source:        SourceInfo{Component: "runtime", Descriptor: "assistant response"},
		Priority:      PriorityNormal,
		TokenEstimate: DefaultTokenEstimateForType(TypeAssistantMessage, content),
		CreatedAt:     time.Now().UTC(),
		SessionID:     sessionID,
	}
	if len(toolCalls) > 0 {
		var sb strings.Builder
		sb.WriteString(content)
		sb.WriteString("\nTool calls:")
		for _, tc := range toolCalls {
			fmt.Fprintf(&sb, "\n- %s: %s", tc.Name, tc.Arguments)
		}
		record.Content = sb.String()
		record.TokenEstimate = DefaultTokenEstimateForType(TypeAssistantMessage, record.Content)
	}
	return e.Record(record)
}

// RecordCompaction records a compaction event.
func (e *engine) RecordCompaction(summary string, removedCount int, sessionID string) ContextRecord {
	record := ContextRecord{
		Type:          TypeCompactedContext,
		Content:       summary,
		Source:        SourceInfo{Component: "compaction", Descriptor: "compacted context"},
		Priority:      PriorityHigh,
		TokenEstimate: DefaultTokenEstimateForType(TypeCompactedContext, summary),
		CreatedAt:     time.Now().UTC(),
		SessionID:     sessionID,
	}
	record.Content = fmt.Sprintf("Compaction: removed %d messages\n%s", removedCount, summary)
	return e.Record(record)
}

// RecordArchiveRecord records a persistent archive entry.
func (e *engine) RecordArchiveRecord(recordType string, content string, metadata map[string]any, sessionID string) ContextRecord {
	archiveID := fmt.Sprintf("archive-%d", e.archiveIndex)
	e.archiveIndex++

	record := ContextRecord{
		Type:          TypeArchiveRecord,
		Content:       content,
		Source:        SourceInfo{Component: "archive", Descriptor: recordType},
		Priority:      PriorityLow,
		TokenEstimate: DefaultTokenEstimateForType(TypeArchiveRecord, content),
		CreatedAt:     time.Now().UTC(),
		SessionID:     sessionID,
	}
	record.ID = archiveID

	if metadata != nil {
		metaStr, _ := json.Marshal(metadata)
		record.Content = fmt.Sprintf("%s\nMetadata: %s", content, string(metaStr))
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	e.archiveRecords = append(e.archiveRecords, record)

	return record
}

// RecordHistoricalRead records a historical file read.
func (e *engine) RecordHistoricalRead(filePath string, readRange string, contentHash string, sessionID string) ContextRecord {
	record := ContextRecord{
		Type:          TypeHistoricalRead,
		Content:       fmt.Sprintf("File read: %s (range: %s)", filePath, readRange),
		Source:        SourceInfo{Component: "tools", ToolName: "read_file", Descriptor: "historical file read"},
		Priority:      PriorityNormal,
		TokenEstimate: 50,
		CreatedAt:     time.Now().UTC(),
		SessionID:     sessionID,
	}
	if contentHash != "" {
		record.Content = fmt.Sprintf("%s\nContent hash: %s", record.Content, contentHash)
		// Track content hash for duplicate detection
		e.mu.Lock()
		e.contentHashes[contentHash] = append(e.contentHashes[contentHash], len(e.records))
		e.mu.Unlock()
	}
	return e.Record(record)
}

// RecordHistoricalCommand records a historical command execution.
func (e *engine) RecordHistoricalCommand(command string, exitStatus int, sessionID string) ContextRecord {
	record := ContextRecord{
		Type:          TypeHistoricalCommand,
		Content:       fmt.Sprintf("Command executed: %s (exit status: %d)", command, exitStatus),
		Source:        SourceInfo{Component: "tools", Descriptor: "historical command"},
		Priority:      PriorityNormal,
		TokenEstimate: DefaultTokenEstimateForType(TypeHistoricalCommand, command),
		CreatedAt:     time.Now().UTC(),
		SessionID:     sessionID,
	}
	return e.Record(record)
}

// RecordHistoricalOutput records captured command output.
func (e *engine) RecordHistoricalOutput(commandID string, output string, exitStatus int, sessionID string) ContextRecord {
	record := ContextRecord{
		Type:          TypeHistoricalOutput,
		Content:       fmt.Sprintf("Output for %s (exit status: %d):\n%s", commandID, exitStatus, output),
		Source:        SourceInfo{Component: "tools", Descriptor: "historical output"},
		Priority:      PriorityNormal,
		TokenEstimate: DefaultTokenEstimateForType(TypeHistoricalOutput, output),
		CreatedAt:     time.Now().UTC(),
		SessionID:     sessionID,
	}
	record.ID = commandID
	return e.Record(record)
}

// RecordContentHash records a content hash for duplicate detection.
func (e *engine) RecordContentHash(contentHash string, contentRef string, sessionID string) ContextRecord {
	record := ContextRecord{
		Type:          TypeContentHash,
		Content:       fmt.Sprintf("Content hash: %s (ref: %s)", contentHash, contentRef),
		Source:        SourceInfo{Component: "context", Descriptor: "content hash"},
		Priority:      PriorityLow,
		TokenEstimate: 30,
		CreatedAt:     time.Now().UTC(),
		SessionID:     sessionID,
	}
	e.mu.Lock()
	e.contentHashes[contentHash] = append(e.contentHashes[contentHash], len(e.records))
	e.mu.Unlock()
	return e.Record(record)
}

// RecordPriorityClassification records a priority classification.
func (e *engine) RecordPriorityClassification(contentID string, classification PriorityClassification, sessionID string) ContextRecord {
	record := ContextRecord{
		Type:          TypePriorityClassification,
		Content:       fmt.Sprintf("Classification for %s: %s (priority: %d)", contentID, classification.Category, classification.Priority),
		Source:        SourceInfo{Component: "context", Descriptor: "priority classification"},
		Priority:      PriorityNormal,
		TokenEstimate: 50,
		CreatedAt:     time.Now().UTC(),
		SessionID:     sessionID,
	}
	if len(classification.Dependencies) > 0 {
		record.Content = fmt.Sprintf("%s\nDependencies: %v", record.Content, classification.Dependencies)
	}
	if len(classification.References) > 0 {
		record.Content = fmt.Sprintf("%s\nReferences: %v", record.Content, classification.References)
	}
	return e.Record(record)
}

// RecordMessage records a message as a context record. The record type is
// inferred from the message role.
//
// This method is safe for concurrent use.
func (e *engine) RecordMessage(role string, content string, toolCallID string, sessionID string, options ...RecordOption) ContextRecord {
	typ := messageRoleToRecordType(role)

	// Build source info based on role
	source := DefaultSourceForType(typ)
	if role == "tool" {
		source.ToolName = toolCallID // Use toolCallID as the tool name reference
		source.Descriptor = "tool result"
	}

	record := ContextRecord{
		Type:          typ,
		Content:       content,
		Source:        source,
		Priority:      DefaultPriorityForType(typ),
		TokenEstimate: DefaultTokenEstimateForType(typ, content),
		CreatedAt:     time.Now().UTC(),
		SessionID:     sessionID,
	}

	for _, opt := range options {
		opt(&record)
	}

	return e.Record(record)
}

// Snapshot captures the current context state.
//
// This method is safe for concurrent use.
func (e *engine) Snapshot() ContextSnapshot {
	e.mu.RLock()
	defer e.mu.RUnlock()

	// Copy records for the snapshot
	records := make([]ContextRecord, len(e.records))
	copy(records, e.records)

	totalTokens := 0
	for _, r := range records {
		totalTokens += r.TokenEstimate
	}

	return ContextSnapshot{
		Records:     records,
		TotalTokens: totalTokens,
		SnapshotAt:  time.Now().UTC(),
		SessionID:   e.sessionID,
		RecordCount: len(records),
	}
}

// RecordsByType returns all records of a specific type, in creation order.
//
// This method is safe for concurrent use.
func (e *engine) RecordsByType(typ RecordType) []ContextRecord {
	e.mu.RLock()
	defer e.mu.RUnlock()

	indices := e.recordIndex[typ]
	if len(indices) == 0 {
		return nil
	}

	records := make([]ContextRecord, len(indices))
	for i, idx := range indices {
		records[i] = e.records[idx]
	}
	return records
}

// TotalTokenEstimate returns the sum of token estimates for all records.
//
// This method is safe for concurrent use.
func (e *engine) TotalTokenEstimate() int {
	e.mu.RLock()
	defer e.mu.RUnlock()

	total := 0
	for _, r := range e.records {
		total += r.TokenEstimate
	}
	return total
}

// RecordCount returns the number of records in the engine.
//
// This method is safe for concurrent use.
func (e *engine) RecordCount() int {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return len(e.records)
}

// Reset clears all records from the engine.
func (e *engine) Reset() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.records = nil
	e.recordIndex = make(map[RecordType][]int)
}

// SessionID returns the session ID this engine is scoped to.
func (e *engine) SessionID() string {
	return e.sessionID
}

// ProviderRequestContext returns the context to pass to the provider's
// Stream method. The context engine integrates into the request pipeline,
// recording metadata while preserving existing request behavior.
//
// This method is safe for concurrent use.
func (e *engine) ProviderRequestContext(ctx context.Context, model string, effort string, messages []agent.Message, tools []agent.ToolSpec, maxOutputTokens int) (*ProviderRequest, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	// Take a snapshot for informational purposes
	snapshot := e.Snapshot()

	// In pass-through mode, return the original request unchanged
	// The context engine records metadata but does not modify the request
	return &ProviderRequest{
		Model:           model,
		Effort:          effort,
		Messages:        messages,
		Tools:           tools,
		MaxOutputTokens: maxOutputTokens,
		ContextSnapshot: snapshot,
		RecordCount:     len(e.records),
	}, nil
}

// ClassifyPriority classifies content for priority-based retention.
func (e *engine) ClassifyPriority(contentID string, content string, contextInfo PriorityContext) PriorityClassification {
	classification := PriorityClassification{
		Category: "general",
		Priority: PriorityNormal,
		Reason:   "standard classification",
	}

	// Critical user requirements and system instructions
	if contextInfo.HasSystemPrompt {
		if strings.Contains(contentID, "system_prompt") || strings.Contains(contentID, "system") {
			classification = PriorityClassification{
				Category:     "system_instruction",
				Priority:     PriorityCritical,
				Reason:       "system prompt must be preserved",
				Dependencies: []string{},
			}
			return classification
		}
	}

	// Active objectives and unresolved decisions
	for _, obj := range contextInfo.ActiveObjectives {
		if strings.Contains(contentID, obj) || strings.Contains(content, obj) {
			classification = PriorityClassification{
				Category:     "active_objective",
				Priority:     PriorityHigh,
				Reason:       "content relates to active objective",
				Dependencies: []string{},
				References:   []string{},
			}
			return classification
		}
	}

	// Recent diagnostic information
	for _, diag := range contextInfo.RecentDiagnostics {
		if strings.Contains(contentID, diag) || strings.Contains(content, diag) {
			classification = PriorityClassification{
				Category:     "recent_diagnostic",
				Priority:     PriorityHigh,
				Reason:       "recent diagnostic information",
				Dependencies: []string{},
			}
			return classification
		}
	}

	// Historical file versions and read ranges
	for _, read := range contextInfo.HistoricalReads {
		if read.RecordID == contentID || strings.Contains(content, read.FilePath) {
			classification = PriorityClassification{
				Category:     "historical_read",
				Priority:     PriorityNormal,
				Reason:       "historical file read",
				Dependencies: []string{read.RecordID},
				References:   []string{read.RecordID},
			}
			return classification
		}
	}

	// Current turn content is high priority
	if contextInfo.CurrentTurn != "" && (strings.Contains(contentID, contextInfo.CurrentTurn) || strings.Contains(content, contextInfo.CurrentTurn)) {
		classification = PriorityClassification{
			Category:     "current_turn",
			Priority:     PriorityHigh,
			Reason:       "current turn content",
			Dependencies: []string{},
		}
		return classification
	}

	// Subagent content
	if contextInfo.IsSubagent {
		classification = PriorityClassification{
			Category:     "subagent",
			Priority:     PriorityNormal,
			Reason:       "subagent context",
			Dependencies: []string{},
		}
	}

	return classification
}

// FindDuplicates finds potential duplicate records based on content hashes.
func (e *engine) FindDuplicates(contentHash string) []ContextRecord {
	e.mu.RLock()
	defer e.mu.RUnlock()

	indices, ok := e.contentHashes[contentHash]
	if !ok || len(indices) == 0 {
		return nil
	}

	records := make([]ContextRecord, 0, len(indices))
	for _, idx := range indices {
		if idx < len(e.records) {
			records = append(records, e.records[idx])
		}
	}
	return records
}

// GetArchiveRecords returns archive records for the session.
func (e *engine) GetArchiveRecords(offset, limit int) []ContextRecord {
	e.mu.RLock()
	defer e.mu.RUnlock()

	if offset >= len(e.archiveRecords) {
		return nil
	}
	end := offset + limit
	if end > len(e.archiveRecords) {
		end = len(e.archiveRecords)
	}
	return e.archiveRecords[offset:end]
}

// sortedRecordIndices returns indices sorted by creation time (which is the
// order they were added to the records slice).
func (e *engine) sortedRecordIndices() []int {
	e.mu.RLock()
	defer e.mu.RUnlock()

	indices := make([]int, len(e.records))
	for i := range indices {
		indices[i] = i
	}
	// Records are already in creation order
	return indices
}

// recordsInCreationOrder returns a copy of records in creation order.
func (e *engine) recordsInCreationOrder() []ContextRecord {
	e.mu.RLock()
	defer e.mu.RUnlock()

	records := make([]ContextRecord, len(e.records))
	copy(records, e.records)
	return records
}

// findDuplicateCandidates identifies records that might be duplicates based on
// content similarity. This is a future optimization hook; in pass-through mode,
// it returns empty results.
func (e *engine) findDuplicateCandidates() []ContextRecord {
	// In pass-through mode, no deduplication is performed
	return nil
}

// archiveLowPriorityRecords archives records below a priority threshold.
// This is a future optimization hook; in pass-through mode, it does nothing.
func (e *engine) archiveLowPriorityRecords(threshold Priority) []ContextRecord {
	// In pass-through mode, no archival is performed
	return nil
}

// differentialSnapshot returns records that have changed since a previous
// snapshot. This is a future optimization hook; in pass-through mode,
// it returns all records.
func (e *engine) differentialSnapshot(previous ContextSnapshot) []ContextRecord {
	// In pass-through mode, return all records as if all are new
	e.mu.RLock()
	defer e.mu.RUnlock()

	records := make([]ContextRecord, len(e.records))
	copy(records, e.records)
	return records
}

// suggestCompaction returns a suggested compaction strategy based on current
// context state. This is a future optimization hook; in pass-through mode,
// it returns nil (no compaction suggested).
func (e *engine) suggestCompaction(windowTokens int, compactionThreshold float64) *CompactionSuggestion {
	// In pass-through mode, no compaction suggestion is made
	return nil
}

// CompactionSuggestion describes a proposed compaction operation.
// This type is defined here for future use; in pass-through mode it is not used.
type CompactionSuggestion struct {
	// Strategy describes the compaction approach (e.g., "summarize", "prune", "archive").
	Strategy string
	// TargetRecords are the records to include in the compaction.
	TargetRecords []ContextRecord
	// KeepRecords are the records to preserve unchanged.
	KeepRecords []ContextRecord
	// EstimatedSavings is the estimated token savings from this compaction.
	EstimatedSavings int
}
