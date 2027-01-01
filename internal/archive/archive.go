// Package archive provides a persistent, session-scoped archive for FeatherAgent.
// It preserves original messages, historical file reads, commands, captured output,
// timestamps, exit statuses and tool results with stable identifiers, integrity
// verification, ownership enforcement, bounded memory usage, pagination and crash recovery.
//
// The archive supports existing v0.5.0 sessions without destructive migration and
// never fabricates unavailable historical data.
//
// The archive uses append-only JSONL storage with fsync for crash safety.
// Memory is bounded by bytes, not record count. Older records are retrieved
// directly from disk when not in the memory cache.
package archive

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
)

const (
	// MaxMemoryBytes bounds in-memory cache by bytes, not record count.
	MaxMemoryBytes = 10 * 1024 * 1024 // 10 MB
	// MaxRecordsInMemory is a safety cap on records held in memory.
	MaxRecordsInMemory = 10000
	// MaxRecordsPerSession is the hard limit for any single session.
	MaxRecordsPerSession = 1000000
	// FilePerms is the permission for archive files.
	FilePerms = 0600
	// DirPerms is the permission for archive directories.
	DirPerms = 0700
)

// Errors returned by archive operations.
var (
	// ErrRecordNotFound is returned when a record ID is not found.
	ErrRecordNotFound = errors.New("record not found")
	// ErrArchiveDisabled is returned when the archive is disabled.
	ErrArchiveDisabled = errors.New("archive is disabled")
	// ErrInvalidQuery is returned when a search query is empty.
	ErrInvalidQuery = errors.New("query is required")
)

// ArchiveRecord represents a persistent archive entry.
type ArchiveRecord struct {
	// ID is the stable, unique identifier for this archive record.
	ID string `json:"id"`
	// SessionID scopes the record to a specific session.
	SessionID string `json:"session_id"`
	// RecordType categorizes the archived content.
	RecordType string `json:"record_type"`
	// Content is the archived content.
	Content string `json:"content"`
	// Metadata is additional structured data.
	Metadata map[string]any `json:"metadata,omitempty"`
	// CreatedAt is when the record was archived.
	CreatedAt time.Time `json:"created_at"`
	// ContentHash is the SHA-256 hash of the content for integrity verification.
	ContentHash string `json:"content_hash"`
	// OriginalRecordID references the original session record ID.
	OriginalRecordID string `json:"original_record_id,omitempty"`
	// ExitStatus for command execution records.
	ExitStatus *int `json:"exit_status,omitempty"`
	// ReadRange for file read records.
	ReadRange string `json:"read_range,omitempty"`
	// FilePath for file read records.
	FilePath string `json:"file_path,omitempty"`
	// ToolName for tool-related records.
	ToolName string `json:"tool_name,omitempty"`
	// deleted is a soft-delete marker that is not serialized to disk.
	deleted bool
}

// ArchiveStore manages persistent archive storage for sessions.
type ArchiveStore struct {
	// Root is the root directory for archive storage.
	Root string
	// mu protects concurrent access to the store structure.
	mu sync.RWMutex
	// sessions holds the single authoritative archive instance per session.
	sessions map[string]*ArchiveSession
}

// NewArchiveStore creates a new archive store.
func NewArchiveStore(root string) *ArchiveStore {
	return &ArchiveStore{Root: root, sessions: make(map[string]*ArchiveSession)}
}

var (
	storeRegistryMu sync.Mutex
	storeRegistry   = make(map[string]*ArchiveStore)
)

// OpenArchiveStore returns the process-wide store for root. Multiple runtime
// construction and session restoration paths therefore share archive instances
// instead of opening independent copies of the same session file.
func OpenArchiveStore(root string) *ArchiveStore {
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	storeRegistryMu.Lock()
	defer storeRegistryMu.Unlock()
	if store, ok := storeRegistry[root]; ok {
		return store
	}
	store := NewArchiveStore(root)
	storeRegistry[root] = store
	return store
}

// OpenSession returns the single authoritative archive for a session under
// root, loading it exactly once. It is safe for concurrent callers: the second
// caller waits for the first initialization attempt to finish.
func OpenSession(root, sessionID string) *ArchiveSession {
	return OpenArchiveStore(root).Open(sessionID)
}

// Open returns the shared archive session for sessionID, creating and loading
// it on first use. Initialization failures leave the session disabled while the
// existing archive file is preserved.
func (s *ArchiveStore) Open(sessionID string) *ArchiveSession {
	key := sanitizeSessionID(sessionID)
	s.mu.Lock()
	if s.sessions == nil {
		s.sessions = make(map[string]*ArchiveSession)
	}
	if session, ok := s.sessions[key]; ok {
		s.mu.Unlock()
		session.ensureLoaded()
		return session
	}
	session := NewArchiveSession(sessionID, s)
	s.sessions[key] = session
	s.mu.Unlock()
	session.ensureLoaded()
	return session
}

// Ensure creates the archive directory if it doesn't exist.
func (s *ArchiveStore) Ensure() error {
	if s.Root == "" {
		return errors.New("archive root is required")
	}
	return os.MkdirAll(s.Root, DirPerms)
}

// SessionArchivePath returns the archive file path for a session.
func SessionArchivePath(store *ArchiveStore, sessionID string) string {
	// Prevent path traversal by sanitizing sessionID
	sanitized := sanitizeSessionID(sessionID)
	return filepath.Join(store.Root, sanitized+".archive.jsonl")
}

// sanitizeSessionID prevents path traversal and symlink attacks.
func sanitizeSessionID(sessionID string) string {
	// Remove any path separators and parent directory references
	sanitized := strings.ReplaceAll(sessionID, "../", "")
	sanitized = strings.ReplaceAll(sanitized, "..\\", "")
	sanitized = strings.ReplaceAll(sanitized, "/", "")
	sanitized = strings.ReplaceAll(sanitized, "\\", "")
	// Only allow alphanumeric, dash, underscore, dot
	var b strings.Builder
	for _, r := range sanitized {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "unknown"
	}
	return b.String()
}

// ArchiveSession manages the archive for a single session.
type ArchiveSession struct {
	// SessionID is the session identifier.
	SessionID string
	// Store is the underlying archive store.
	Store *ArchiveStore
	// records holds the loaded archive records (memory cache).
	records []ArchiveRecord
	// mu protects concurrent access to the session.
	mu sync.RWMutex
	// stateMu protects initialization/health state independently of record data.
	stateMu sync.RWMutex
	// loaded indicates if records have been loaded from disk.
	loaded bool
	// loadOnce makes shared-store initialization idempotent for concurrent
	// openers while still allowing an explicit Load after a restart.
	loadOnce sync.Once
	// memoryBytes tracks approximate memory usage of records in bytes.
	memoryBytes int64
	// evicted counts records persisted on disk but dropped from the cache, so
	// the session record limit stays O(1) without rescanning the whole file.
	evicted int
	// disabled indicates the archive is disabled because persistence or
	// initialization failed. Disabled archives are never used for optimizations.
	disabled bool
	// lastError records the most recent persistence/initialization failure.
	lastError error
	// sanitizeRecord, when set, redacts records before they are written to the
	// archive. It is configured by the owning runtime boundary so archived
	// tool arguments and outputs follow the same redaction policy as the
	// session event log.
	sanitizeRecord func(ArchiveRecord) ArchiveRecord
}

// SetRecordSanitizer installs the persisted-record sanitizer before writes.
func (a *ArchiveSession) SetRecordSanitizer(fn func(ArchiveRecord) ArchiveRecord) {
	a.mu.Lock()
	a.sanitizeRecord = fn
	a.mu.Unlock()
}

// IsDisabled returns true if the archive is disabled.
func (a *ArchiveSession) IsDisabled() bool {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	return a.disabled
}

// SetDisabled sets the disabled state of the archive.
func (a *ArchiveSession) SetDisabled(disabled bool) {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	a.disabled = disabled
	if !disabled {
		a.lastError = nil
	}
}

// LastError returns the most recent archive persistence or initialization error.
// It is nil while archive writes are succeeding.
func (a *ArchiveSession) LastError() error {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	return a.lastError
}

func (a *ArchiveSession) fail(err error) {
	if err == nil {
		return
	}
	a.stateMu.Lock()
	a.disabled = true
	a.lastError = err
	a.stateMu.Unlock()
}

func (a *ArchiveSession) ensureLoaded() {
	a.loadOnce.Do(func() {
		_ = a.Load()
	})
}

// EnsureLoaded loads the archive on first use; later calls are no-ops. It is
// safe for concurrent callers sharing one archive instance.
func (a *ArchiveSession) EnsureLoaded() {
	a.ensureLoaded()
}

// NewArchiveSession creates a new archive session.
func NewArchiveSession(sessionID string, store *ArchiveStore) *ArchiveSession {
	return &ArchiveSession{
		SessionID: sessionID,
		Store:     store,
		records:   make([]ArchiveRecord, 0, 128),
	}
}

// Load loads archive records from disk into memory cache.
// Initialization is always attempted: a disabled flag set by a constructor or a
// previous runtime must not prevent a fresh archive from opening. If loading
// fails due to corruption, the existing archive is preserved and the session is
// disabled so archive-dependent work can be skipped.
func (a *ArchiveSession) Load() error {
	a.mu.Lock()
	defer a.mu.Unlock()

	// Clear any construction-time disabled marker before attempting to read.
	a.stateMu.Lock()
	a.disabled = false
	a.lastError = nil
	a.stateMu.Unlock()

	path := SessionArchivePath(a.Store, a.SessionID)
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			a.records = make([]ArchiveRecord, 0, 128)
			a.loaded = true
			a.memoryBytes = 0
			a.evicted = 0
			return nil
		}
		// Preserve existing archive, disable on error.
		a.fail(err)
		return err
	}
	defer file.Close()

	records, memoryBytes, evicted, err := a.loadFromReaderBounded(file)
	if err != nil {
		// Preserve existing archive (don't wipe it), just disable loading.
		a.fail(err)
		return fmt.Errorf("archive load error: %w", err)
	}
	a.records = records
	a.loaded = true
	a.memoryBytes = memoryBytes
	a.evicted = evicted
	return nil
}

// loadFromReader loads a bounded memory-cache view from an io.Reader with
// integrity verification. Older records stay authoritative on disk and are
// counted in evicted rather than accumulated in memory.
func (a *ArchiveSession) loadFromReader(r io.Reader) ([]ArchiveRecord, int64, error) {
	records, memoryBytes, _, err := a.loadFromReaderBounded(r)
	return records, memoryBytes, err
}

// loadFromReaderBounded streams records from an io.Reader, keeping only the
// newest cache entries that fit within the existing memory budget. It returns
// the retained cache, its estimated byte size, the count of records available
// only on disk, and any corruption error (which leaves the archive disabled).
func (a *ArchiveSession) loadFromReaderBounded(r io.Reader) ([]ArchiveRecord, int64, int, error) {
	records := make([]ArchiveRecord, 0, 128)
	var memoryBytes int64
	evicted := 0
	decoder := json.NewDecoder(r)
	for {
		var record ArchiveRecord
		if err := decoder.Decode(&record); err != nil {
			if err == io.EOF {
				break
			}
			// Return error for corrupted records during load
			return nil, 0, 0, err
		}
		// Verify integrity - fail on corrupted records
		if record.ID == "" || record.SessionID == "" {
			return nil, 0, 0, fmt.Errorf("malformed record: missing id or session_id")
		}
		if record.SessionID != a.SessionID {
			// Skip records from other sessions (shouldn't happen)
			continue
		}
		// Verify content hash - fail on corruption
		if record.ContentHash != "" && record.Content != "" {
			expectedHash := hashContent(record.Content)
			if expectedHash != record.ContentHash {
				return nil, 0, 0, fmt.Errorf("corrupted record %s: content hash mismatch", record.ID)
			}
		}
		records = append(records, record)
		memoryBytes += recordMemoryBytes(record)
		// Keep only the newest records within the existing cache budget. This
		// matches addRecord's eviction policy while streaming the file, so
		// loading a large archive never holds every historical record at once.
		for (memoryBytes > MaxMemoryBytes || len(records) > MaxRecordsInMemory) && len(records) > 1 {
			memoryBytes -= recordMemoryBytes(records[0])
			records[0] = ArchiveRecord{}
			records = records[1:]
			evicted++
			if memoryBytes < 0 {
				memoryBytes = 0
			}
		}
	}
	return records, memoryBytes, evicted, nil
}

// appendToFile appends a JSONL record to the archive file with fsync for crash safety.
// The file is opened and closed for each append so Windows does not retain a
// handle that blocks archive removal, compaction or directory cleanup.
func (a *ArchiveSession) appendToFile(record ArchiveRecord) error {
	if a.IsDisabled() {
		if err := a.LastError(); err != nil {
			return fmt.Errorf("archive is disabled: %w", err)
		}
		return errors.New("archive is disabled")
	}

	if err := a.Store.Ensure(); err != nil {
		a.fail(err)
		return err
	}

	path := SessionArchivePath(a.Store, a.SessionID)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, FilePerms)
	if err != nil {
		a.fail(err)
		return err
	}

	encoder := json.NewEncoder(file)
	if err := encoder.Encode(record); err != nil {
		_ = file.Close()
		a.fail(err)
		return err
	}

	// fsync for crash safety
	if err := file.Sync(); err != nil {
		_ = file.Close()
		a.fail(err)
		return err
	}
	if err := file.Close(); err != nil {
		a.fail(err)
		return err
	}

	return nil
}

// AddRecord adds an archive record with append-only persistence and bounded memory.
func (a *ArchiveSession) AddRecord(recordType string, content string, metadata map[string]any, originalRecordID string) (*ArchiveRecord, error) {
	return a.addRecord(ArchiveRecord{
		RecordType:       recordType,
		Content:          content,
		Metadata:         metadata,
		OriginalRecordID: originalRecordID,
	})
}

// addRecord persists one fully-formed record before exposing it to the memory
// cache. Persistence never depends on cache contents, so evicted records remain
// available on disk.
func (a *ArchiveSession) addRecord(record ArchiveRecord) (*ArchiveRecord, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.sanitizeRecord != nil {
		record = a.sanitizeRecord(record)
	}
	if a.IsDisabled() {
		if err := a.LastError(); err != nil {
			return nil, fmt.Errorf("archive is disabled: %w", err)
		}
		return nil, errors.New("archive is disabled")
	}

	// Check session record limit. Cached plus evicted records cover every
	// persisted record without rescanning the archive on each append.
	if count := len(a.records) + a.evicted; count >= MaxRecordsPerSession {
		return nil, fmt.Errorf("session archive record limit exceeded (%d)", MaxRecordsPerSession)
	}

	if record.ID == "" {
		record.ID = generateArchiveID(a.SessionID)
	}
	record.SessionID = a.SessionID
	record.CreatedAt = time.Now().UTC()
	record.ContentHash = hashContent(record.Content)

	recordBytes := recordMemoryBytes(record)
	if recordBytes < 200 {
		recordBytes = 200
	}

	// Persist to disk BEFORE making eligible for memory eviction.
	if err := a.appendToFile(record); err != nil {
		return nil, err
	}

	// Add to in-memory cache.
	a.records = append(a.records, record)
	a.memoryBytes += recordBytes

	// Bounded memory: evict the oldest cached records when either the byte
	// budget or the safety cap is exceeded. The disk copy is authoritative and
	// is never rewritten as part of this eviction.
	for (a.memoryBytes > MaxMemoryBytes || len(a.records) > MaxRecordsInMemory) && len(a.records) > 1 {
		oldest := a.records[0]
		a.records[0] = ArchiveRecord{}
		a.records = a.records[1:]
		a.memoryBytes -= recordMemoryBytes(oldest)
		a.evicted++
		if a.memoryBytes < 0 {
			a.memoryBytes = 0
		}
	}

	return &record, nil
}

// recordMemoryBytes estimates the cache cost of one record.
func recordMemoryBytes(record ArchiveRecord) int64 {
	size := int64(len(record.ID) + len(record.SessionID) + len(record.RecordType) + len(record.Content) + len(record.ContentHash) + len(record.OriginalRecordID) + len(record.FilePath) + len(record.ReadRange) + len(record.ToolName))
	if record.ExitStatus != nil {
		size += 8
	}
	if record.Metadata != nil {
		size += int64(len(mustMarshal(record.Metadata)))
	}
	return size
}

// mustMarshal is a helper that panics on marshal failure (used for size estimation).
func mustMarshal(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return []byte(`null`)
	}
	return b
}

// GetDiskRecords retrieves records directly from disk, bypassing the memory cache.
// This is used when records have been evicted from memory.
func (a *ArchiveSession) GetDiskRecords(offset, limit int) ([]ArchiveRecord, int, error) {
	if a.IsDisabled() {
		return nil, 0, errors.New("archive is disabled")
	}

	path := SessionArchivePath(a.Store, a.SessionID)
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, 0, nil
		}
		return nil, 0, err
	}
	defer file.Close()

	if offset < 0 {
		offset = 0
	}
	if limit <= 0 || limit > 1000 {
		limit = 100
	}

	var page []ArchiveRecord
	total := 0
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 64*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			continue
		}
		var record ArchiveRecord
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			// The line scanner has already advanced past the malformed record,
			// so continuing is safe and cannot loop on a corrupted decoder.
			continue
		}
		// Skip deleted and other-session records
		if record.deleted || record.SessionID != a.SessionID {
			continue
		}
		// Stream only the requested page into memory; the rest of the archive
		// is decoded and counted without being retained.
		if total >= offset && len(page) < limit {
			page = append(page, record)
		}
		total++
	}
	if err := scanner.Err(); err != nil {
		return nil, 0, err
	}

	if offset >= total {
		return nil, total, nil
	}
	return page, total, nil
}

// AddFileRead archives a historical file read.
func (a *ArchiveSession) AddFileRead(filePath string, readRange string, content string, originalRecordID string) (*ArchiveRecord, error) {
	metadata := map[string]any{
		"file_path":  filePath,
		"read_range": readRange,
	}
	return a.addRecord(ArchiveRecord{
		RecordType:       "file_read",
		Content:          content,
		Metadata:         metadata,
		OriginalRecordID: originalRecordID,
		FilePath:         filePath,
		ReadRange:        readRange,
	})
}

// AddCommandExecution archives a command execution.
func (a *ArchiveSession) AddCommandExecution(command string, exitStatus int, output string, originalRecordID string) (*ArchiveRecord, error) {
	metadata := map[string]any{
		"command":     command,
		"exit_status": exitStatus,
	}
	status := exitStatus
	return a.addRecord(ArchiveRecord{
		RecordType:       "command_execution",
		Content:          output,
		Metadata:         metadata,
		OriginalRecordID: originalRecordID,
		ExitStatus:       &status,
		FilePath:         command,
	})
}

// AddDetailedRecord archives a record with explicit identity and structured
// fields. The context engine uses a deterministic ID so model-facing retrieval
// references and benchmark measurements are reproducible across equivalent
// sessions while preserving the existing append-only format.
func (a *ArchiveSession) AddDetailedRecord(recordID, recordType, content string, metadata map[string]any, originalRecordID, filePath, readRange, toolName string, exitStatus *int) (*ArchiveRecord, error) {
	if metadata == nil {
		metadata = map[string]any{}
	}
	return a.addRecord(ArchiveRecord{
		ID:               recordID,
		RecordType:       recordType,
		Content:          content,
		Metadata:         metadata,
		OriginalRecordID: originalRecordID,
		FilePath:         filePath,
		ReadRange:        readRange,
		ToolName:         toolName,
		ExitStatus:       exitStatus,
	})
}

// AddToolResult archives a tool result.
func (a *ArchiveSession) AddToolResult(toolName string, result string, originalRecordID string) (*ArchiveRecord, error) {
	metadata := map[string]any{
		"tool_name": toolName,
	}
	return a.addRecord(ArchiveRecord{
		RecordType:       "tool_result",
		Content:          result,
		Metadata:         metadata,
		OriginalRecordID: originalRecordID,
		ToolName:         toolName,
	})
}

// AddAssistantMessage archives an assistant message.
func (a *ArchiveSession) AddAssistantMessage(content string, toolCalls []agent.ToolCall, originalRecordID string) (*ArchiveRecord, error) {
	metadata := map[string]any{
		"tool_call_count": len(toolCalls),
	}
	if len(toolCalls) > 0 {
		var toolCallsArr []string
		for _, tc := range toolCalls {
			// Truncate tool call arguments for archive metadata
			args := string(tc.Arguments)
			if len(args) > 1000 {
				args = args[:1000] + "...[truncated]"
			}
			toolCallsArr = append(toolCallsArr, fmt.Sprintf("%s: %s", tc.Name, args))
		}
		b, _ := json.Marshal(toolCallsArr)
		metadata["tool_calls"] = string(b)
	}
	return a.AddRecord("assistant_message", content, metadata, originalRecordID)
}

// AddUserMessage archives a user message.
func (a *ArchiveSession) AddUserMessage(content string, originalRecordID string) (*ArchiveRecord, error) {
	return a.AddRecord("user_message", content, nil, originalRecordID)
}

// AddSystemPrompt archives a system prompt.
func (a *ArchiveSession) AddSystemPrompt(content string, originalRecordID string) (*ArchiveRecord, error) {
	return a.AddRecord("system_prompt", content, nil, originalRecordID)
}

// AddCompaction archives a compaction event.
func (a *ArchiveSession) AddCompaction(summary string, removedCount int, originalRecordID string) (*ArchiveRecord, error) {
	metadata := map[string]any{
		"removed_count": removedCount,
		"summary":       summary,
	}
	return a.AddRecord("compaction", summary, metadata, originalRecordID)
}

// PreserveCompactionOriginals ensures original messages removed from
// model-facing context remain available through the persistent archive and
// recall system. Already archived content is not duplicated. A disabled or
// failing archive returns an error so callers can refuse replacement.
func (a *ArchiveSession) PreserveCompactionOriginals(ctx context.Context, messages []agent.Message) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if a.IsDisabled() {
		if err := a.LastError(); err != nil {
			return fmt.Errorf("archive is disabled: %w", err)
		}
		return ErrArchiveDisabled
	}
	for _, message := range messages {
		if err := ctx.Err(); err != nil {
			return err
		}
		content := message.Content
		if content == "" && len(message.ToolCalls) == 0 && message.ToolCallID == "" {
			continue
		}
		if content != "" && a.hasArchivedContent(content) {
			continue
		}
		var err error
		switch message.Role {
		case "system":
			_, err = a.AddSystemPrompt(content, "")
		case "user":
			_, err = a.AddUserMessage(content, "")
		case "assistant":
			_, err = a.AddAssistantMessage(message.Content, message.ToolCalls, "")
		case "tool":
			toolName := message.ToolCallID
			if toolName == "" {
				toolName = "tool"
			}
			_, err = a.AddToolResult(toolName, content, "")
		default:
			_, err = a.AddRecord("message", content, map[string]any{"role": message.Role}, "")
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (a *ArchiveSession) hasArchivedContent(content string) bool {
	if content == "" {
		return false
	}
	a.mu.RLock()
	for i := range a.records {
		if !a.records[i].deleted && a.records[i].Content == content {
			a.mu.RUnlock()
			return true
		}
	}
	a.mu.RUnlock()
	path := SessionArchivePath(a.Store, a.SessionID)
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 64*1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var record ArchiveRecord
		if json.Unmarshal(line, &record) != nil {
			continue
		}
		if record.deleted || record.SessionID != a.SessionID {
			continue
		}
		if record.Content == content {
			return true
		}
	}
	return false
}

// GetRecords returns archived records with pagination. Disk is authoritative:
// the memory cache is a bounded view and may have evicted older records.
func (a *ArchiveSession) GetRecords(offset, limit int) ([]ArchiveRecord, int, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	if a.IsDisabled() {
		return nil, 0, false
	}

	// Validate offset and limit
	if offset < 0 {
		offset = 0
	}
	// Default limit is 100, max is 1000
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}

	records, total, err := a.GetDiskRecords(offset, limit)
	if err != nil {
		return nil, 0, false
	}
	return records, total, offset+len(records) < total
}

// countDiskRecords counts the total number of records on disk.
func (a *ArchiveSession) countDiskRecords() int {
	if a.IsDisabled() {
		return 0
	}

	path := SessionArchivePath(a.Store, a.SessionID)
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0
		}
		return 0
	}
	defer file.Close()

	count := 0
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 64*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			continue
		}
		var record ArchiveRecord
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			continue
		}
		// Only count records that are not deleted and belong to this session
		if !record.deleted && record.SessionID == a.SessionID {
			count++
		}
	}
	if err := scanner.Err(); err != nil {
		return 0
	}
	return count
}

// Search searches archived records for a query across content and command metadata.
func (a *ArchiveSession) Search(query string, limit int) ([]ArchiveRecord, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	if a.IsDisabled() {
		if err := a.LastError(); err != nil {
			return nil, fmt.Errorf("archive is disabled: %w", err)
		}
		return nil, errors.New("archive is disabled")
	}

	if query == "" {
		return nil, errors.New("query is required")
	}

	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}

	queryLower := strings.ToLower(query)
	var matches []ArchiveRecord

	path := SessionArchivePath(a.Store, a.SessionID)
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 64*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			continue
		}
		var record ArchiveRecord
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			// A line scanner advances past the malformed record, so this cannot
			// loop forever on a corrupted decoder state.
			continue
		}
		if record.deleted || record.SessionID != a.SessionID {
			continue
		}
		if a.matchesQuery(record, queryLower) {
			matches = append(matches, record)
			if len(matches) >= limit {
				break
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return matches, err
	}
	return matches, nil
}

// matchesQuery checks if a record matches the search query.
func (a *ArchiveSession) matchesQuery(record ArchiveRecord, query string) bool {
	if strings.Contains(strings.ToLower(record.Content), query) {
		return true
	}
	if strings.Contains(strings.ToLower(record.RecordType), query) {
		return true
	}
	// Search command metadata
	if record.Metadata != nil {
		if cmd, ok := record.Metadata["command"]; ok {
			if strings.Contains(strings.ToLower(fmt.Sprint(cmd)), query) {
				return true
			}
		}
		if toolName, ok := record.Metadata["tool_name"]; ok {
			if strings.Contains(strings.ToLower(fmt.Sprint(toolName)), query) {
				return true
			}
		}
		if filePath, ok := record.Metadata["file_path"]; ok {
			if strings.Contains(strings.ToLower(fmt.Sprint(filePath)), query) {
				return true
			}
		}
		if errText, ok := record.Metadata["error"]; ok {
			if strings.Contains(strings.ToLower(fmt.Sprint(errText)), query) {
				return true
			}
		}
	}
	// Search structured fields
	if strings.Contains(strings.ToLower(record.FilePath), query) {
		return true
	}
	if strings.Contains(strings.ToLower(record.ToolName), query) {
		return true
	}
	return false
}

// GetByID retrieves an archive record by its exact ID.
// Searches memory cache first, then scans disk records one at a time
// to avoid loading entire archive into memory.
func (a *ArchiveSession) GetByID(recordID string) (*ArchiveRecord, error) {
	if recordID == "" {
		return nil, errors.New("record ID is required")
	}

	a.mu.RLock()
	defer a.mu.RUnlock()

	if a.IsDisabled() {
		if err := a.LastError(); err != nil {
			return nil, fmt.Errorf("archive is disabled: %w", err)
		}
		return nil, errors.New("archive is disabled")
	}

	// Search in memory cache first
	for _, record := range a.records {
		if record.ID == recordID {
			// Return a copy to prevent mutation
			return a.copyRecord(record), nil
		}
	}

	// Scan disk one record at a time to avoid loading all into memory
	path := SessionArchivePath(a.Store, a.SessionID)
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrRecordNotFound
		}
		return nil, err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 64*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			continue
		}
		var record ArchiveRecord
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			// Corrupt record, skip it. The line scanner has advanced, so this
			// cannot repeat forever on the same decoder state.
			continue
		}
		if record.deleted || record.SessionID != a.SessionID {
			continue
		}
		if record.ID == recordID {
			return a.copyRecord(record), nil
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}

	return nil, ErrRecordNotFound
}

// copyRecord returns a deep copy of an archive record.
func (a *ArchiveSession) copyRecord(record ArchiveRecord) *ArchiveRecord {
	cpy := record
	if record.Metadata != nil {
		cpy.Metadata = make(map[string]any)
		for k, v := range record.Metadata {
			cpy.Metadata[k] = v
		}
	}
	return &cpy
}

// GetByOriginalRecordID returns an archive record by its original session record ID.
func (a *ArchiveSession) GetByOriginalRecordID(originalRecordID string) *ArchiveRecord {
	a.mu.RLock()
	defer a.mu.RUnlock()

	for _, record := range a.records {
		if record.OriginalRecordID == originalRecordID {
			return a.copyRecord(record)
		}
	}

	// Search the complete disk archive, not only the cache window.
	path := SessionArchivePath(a.Store, a.SessionID)
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 64*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			continue
		}
		var record ArchiveRecord
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			continue
		}
		if record.deleted || record.SessionID != a.SessionID {
			continue
		}
		if record.OriginalRecordID == originalRecordID {
			return a.copyRecord(record)
		}
	}
	return nil
}

// Delete removes an archive record by ID. The rewrite is a disk-to-disk
// compaction for this explicit mutation only; normal persistence stays
// append-only and never depends on the memory cache.
func (a *ArchiveSession) Delete(recordID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.IsDisabled() {
		if err := a.LastError(); err != nil {
			return fmt.Errorf("archive is disabled: %w", err)
		}
		return errors.New("archive is disabled")
	}

	found, owned, err := a.compactDiskFile(recordID)
	if err != nil {
		a.fail(err)
		return err
	}
	if !found {
		return fmt.Errorf("record %q not found", recordID)
	}
	if !owned {
		return errors.New("cannot delete record from another session")
	}

	inCache := false
	for i, record := range a.records {
		if record.ID == recordID {
			record.deleted = true
			a.memoryBytes -= recordMemoryBytes(record)
			if a.memoryBytes < 0 {
				a.memoryBytes = 0
			}
			a.records = append(a.records[:i], a.records[i+1:]...)
			inCache = true
			break
		}
	}
	if !inCache && a.evicted > 0 {
		a.evicted--
	}
	return nil
}

// compactDiskFile writes a copy of the disk archive without recordID. It reads
// the disk archive directly, so records evicted from the memory cache are never
// lost. A decode failure aborts the rewrite and leaves the original file intact.
func (a *ArchiveSession) compactDiskFile(recordID string) (found bool, owned bool, err error) {
	path := SessionArchivePath(a.Store, a.SessionID)
	diskFile, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, true, nil
		}
		return false, true, err
	}
	defer diskFile.Close()

	tmpPath := path + ".tmp"
	tmpFile, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, FilePerms)
	if err != nil {
		return false, true, err
	}
	committed := false
	defer func() {
		_ = tmpFile.Close()
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()

	encoder := json.NewEncoder(tmpFile)
	scanner := bufio.NewScanner(diskFile)
	scanner.Buffer(make([]byte, 64*1024), 64*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			continue
		}
		var record ArchiveRecord
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			// Stop immediately: never continue with an indeterminate decoder.
			return false, true, fmt.Errorf("archive compaction stopped on corrupt record: %w", err)
		}
		if record.ID == recordID {
			found = true
			owned = record.SessionID == a.SessionID
			continue
		}
		if err := encoder.Encode(record); err != nil {
			return false, true, err
		}
	}
	if err := scanner.Err(); err != nil {
		return false, true, err
	}
	if !found {
		return false, true, nil
	}
	if err := tmpFile.Sync(); err != nil {
		return false, true, err
	}
	if err := tmpFile.Close(); err != nil {
		return false, true, err
	}
	// Close the source archive before replacing it; Windows rejects rename over
	// a path that still has an open handle.
	if err := diskFile.Close(); err != nil {
		return false, true, err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return false, true, err
	}
	committed = true
	return found, owned, nil
}

// Count returns the number of archived records. Disk is authoritative because
// older records may have been evicted from the bounded memory cache.
func (a *ArchiveSession) Count() int {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.IsDisabled() {
		return len(a.records)
	}
	return a.countDiskRecords()
}

// Clear removes all archive records for this session.
func (a *ArchiveSession) Clear() error {
	a.mu.Lock()
	a.records = make([]ArchiveRecord, 0, 128)
	a.memoryBytes = 0
	a.evicted = 0
	a.mu.Unlock()

	// Truncate the archive file
	if err := a.truncateFile(); err != nil {
		return err
	}
	return nil
}

// evictCache drops the in-memory cache while leaving the disk archive intact.
// Production eviction happens automatically under memory pressure; this helper
// lets tests simulate the same state deterministically without truncating disk.
func (a *ArchiveSession) evictCache() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.evicted += len(a.records)
	a.records = make([]ArchiveRecord, 0, 128)
	a.memoryBytes = 0
}

// truncateFile truncates the archive file to zero length.
func (a *ArchiveSession) truncateFile() error {
	if a.IsDisabled() {
		return nil
	}
	path := SessionArchivePath(a.Store, a.SessionID)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, FilePerms)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer file.Close()
	return file.Sync()
}

// Save performs a durability check without replacing the archive. Every record
// is already appended and fsynced individually, so rewriting from memory could
// only drop records that were evicted from the cache. Save therefore never
// rewrites the file and fails loudly if the on-disk archive lost cached records.
func (a *ArchiveSession) Save() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.IsDisabled() {
		if err := a.LastError(); err != nil {
			return fmt.Errorf("%w: %v", ErrArchiveDisabled, err)
		}
		return ErrArchiveDisabled
	}

	if len(a.records) == 0 {
		return nil
	}
	path := SessionArchivePath(a.Store, a.SessionID)
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			err = fmt.Errorf("archive file is missing; %d cached records are not persisted", len(a.records))
		}
		a.fail(err)
		return err
	}
	diskCount := a.countDiskRecords()
	if diskCount < len(a.records) {
		err := fmt.Errorf("archive save verification failed: disk holds %d records but cache holds %d", diskCount, len(a.records))
		a.fail(err)
		return err
	}
	return nil
}

// IntegrityCheck verifies the integrity of the archive on disk.
func (a *ArchiveSession) IntegrityCheck() (valid, total int, err error) {
	if a.IsDisabled() {
		return 0, 0, nil
	}

	path := SessionArchivePath(a.Store, a.SessionID)
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, 0, nil
		}
		return 0, 0, err
	}
	defer file.Close()

	decoder := json.NewDecoder(file)
	for {
		var record ArchiveRecord
		if err := decoder.Decode(&record); err != nil {
			if err == io.EOF {
				break
			}
			// A json.Decoder can return the same error forever after a syntax
			// failure. Count the bad record and terminate the scan with an error
			// instead of spinning in this loop.
			total++
			return valid, total, fmt.Errorf("archive integrity check stopped at record %d: %w", total, err)
		}
		total++
		if record.ID == "" || record.SessionID == "" {
			continue // Malformed - count as total but not valid
		}
		if record.SessionID != a.SessionID {
			continue // Wrong session - count as total but not valid
		}
		// Record passes basic checks
		if record.ContentHash != "" && record.Content != "" {
			expectedHash := hashContent(record.Content)
			if expectedHash == record.ContentHash {
				valid++ // Valid with hash verification
			}
			// If hash mismatch, don't count as valid
		} else {
			valid++ // No hash to verify, count as valid
		}
	}
	return valid, total, nil
}

// generateArchiveID generates a stable archive record ID.
func generateArchiveID(sessionID string) string {
	timestamp := time.Now().UTC().UnixNano()
	// Add random component for uniqueness
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	random := int64(0)
	for i := 0; i < 8; i++ {
		random = (random << 8) | int64(b[i])
	}
	h := sha256.Sum256([]byte(fmt.Sprintf("%s:%d:%d", sessionID, timestamp, random)))
	return fmt.Sprintf("arc-%s", hex.EncodeToString(h[:])[:16])
}

// hashContent computes the SHA-256 hash of content.
func hashContent(content string) string {
	h := sha256.Sum256([]byte(content))
	return hex.EncodeToString(h[:])
}

// HashContent computes the SHA-256 hash of content (exported for external use).
func HashContent(content string) string {
	return hashContent(content)
}
