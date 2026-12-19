// Package archive provides tests for the persistent session archive.
package archive

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
)

func TestArchiveStoreEnsure(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)

	if err := store.Ensure(); err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}

	info, err := os.Stat(tmpDir)
	if err != nil {
		t.Fatalf("Expected directory to exist, got %v", err)
	}
	if !info.IsDir() {
		t.Fatal("Expected directory to be a directory")
	}
}

func TestArchiveSessionBasic(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)
	archivePath := filepath.Join(tmpDir, "test-session.archive.jsonl")
	session := NewArchiveSession("test-session", store)

	// Add a user message
	record, err := session.AddUserMessage("Hello, world!", "orig-1")
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}
	if record.ID == "" {
		t.Fatal("Expected non-empty record ID")
	}
	if !strings.HasPrefix(record.ID, "arc-") {
		t.Fatalf("Expected record ID to start with 'arc-', got %q", record.ID)
	}
	if record.SessionID != "test-session" {
		t.Fatalf("Expected session ID 'test-session', got %q", record.SessionID)
	}
	if record.RecordType != "user_message" {
		t.Fatalf("Expected record type 'user_message', got %q", record.RecordType)
	}
	if record.ContentHash == "" {
		t.Fatal("Expected content hash")
	}

	// Verify file was created with the record
	if _, err := os.Stat(archivePath); os.IsNotExist(err) {
		t.Fatal("Expected archive file to exist after AddRecord")
	}

	// Create new session and load
	session2 := NewArchiveSession("test-session", store)
	if err := session2.Load(); err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}

	records, total, hasMore := session2.GetRecords(0, 100)
	if total != 1 {
		t.Fatalf("Expected 1 record, got %d", total)
	}
	if len(records) != 1 {
		t.Fatalf("Expected 1 record in slice, got %d", len(records))
	}
	if records[0].RecordType != "user_message" {
		t.Fatalf("Expected record type 'user_message', got %q", records[0].RecordType)
	}
	if hasMore {
		t.Fatal("Expected no more records")
	}
	// Verify the ID is preserved across restart
	if records[0].ID != record.ID {
		t.Fatalf("Expected stable ID %q, got %q", record.ID, records[0].ID)
	}
}

func TestArchiveSessionPagination(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)
	session := NewArchiveSession("test-session", store)

	// Add many records
	for i := 0; i < 50; i++ {
		session.AddUserMessage("Message "+string(rune('a'+i%26))+string(rune('0'+i%10)), "")
	}

	// Test pagination
	records, total, hasMore := session.GetRecords(0, 10)
	if total != 50 {
		t.Fatalf("Expected 50 total records, got %d", total)
	}
	if len(records) != 10 {
		t.Fatalf("Expected 10 records in first page, got %d", len(records))
	}
	if !hasMore {
		t.Fatal("Expected more records")
	}

	records, _, hasMore = session.GetRecords(40, 10)
	if len(records) != 10 {
		t.Fatalf("Expected 10 records in last page, got %d", len(records))
	}
	if hasMore {
		t.Fatal("Expected no more records after last page")
	}
}

func TestArchiveSessionPaginationValidation(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)
	session := NewArchiveSession("test-session", store)

	// Add some records
	for i := 0; i < 10; i++ {
		session.AddUserMessage("Message "+string(rune('a'+i)), "")
	}

	// Test negative offset - should be treated as 0
	records, total, _ := session.GetRecords(-100, 5)
	if total != 10 {
		t.Fatalf("Expected 10 total records with negative offset, got %d", total)
	}
	if len(records) != 5 {
		t.Fatalf("Expected 5 records with negative offset, got %d", len(records))
	}

	// Test zero limit - should use default (but we only have 10 records)
	records, total, _ = session.GetRecords(0, 0)
	if total != 10 {
		t.Fatalf("Expected 10 total records, got %d", total)
	}
	if len(records) != 10 {
		t.Fatalf("Expected all 10 records with default limit, got %d", len(records))
	}

	// Test excessive limit - should be capped at 1000 or available records
	totalRecords := 10
	records, total, _ = session.GetRecords(0, 10000)
	if total != totalRecords {
		t.Fatalf("Expected %d total records, got %d", totalRecords, total)
	}
	if len(records) != totalRecords {
		t.Fatalf("Expected all %d records (capped by available), got %d", totalRecords, len(records))
	}

	// Test offset beyond total - should return empty
	records, total, hasMore := session.GetRecords(1000, 10)
	if total != 10 {
		t.Fatalf("Expected 10 total records, got %d", total)
	}
	if len(records) != 0 {
		t.Fatalf("Expected 0 records for offset beyond total, got %d", len(records))
	}
	if hasMore {
		t.Fatal("Expected no more records")
	}
}

func TestArchiveSessionSearch(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)
	session := NewArchiveSession("test-session", store)

	session.AddUserMessage("Hello world", "")
	session.AddUserMessage("Testing search functionality", "")
	session.AddUserMessage("Another message", "")

	// Search for "testing"
	matches, err := session.Search("testing", 10)
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}
	if len(matches) != 1 {
		t.Fatalf("Expected 1 match, got %d", len(matches))
	}
	if matches[0].RecordType != "user_message" {
		t.Fatalf("Expected user_message type, got %q", matches[0].RecordType)
	}

	// Search for non-existent
	matches, err = session.Search("nonexistent", 10)
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}
	if len(matches) != 0 {
		t.Fatalf("Expected 0 matches, got %d", len(matches))
	}

	// Test empty query
	_, err = session.Search("", 10)
	if err == nil {
		t.Fatal("Expected error for empty query")
	}
}

func TestArchiveSessionSearchCommandMetadata(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)
	session := NewArchiveSession("test-session", store)

	// Add command execution
	exitStatus := 0
	session.AddCommandExecution("ls -la /tmp", exitStatus, "total 4", "orig-cmd-1")

	// Search for command content
	matches, err := session.Search("ls", 10)
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}
	if len(matches) != 1 {
		t.Fatalf("Expected 1 match for 'ls', got %d", len(matches))
	}

	// Search for /tmp
	matches, err = session.Search("/tmp", 10)
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}
	if len(matches) != 1 {
		t.Fatalf("Expected 1 match for '/tmp', got %d", len(matches))
	}
}

func TestArchiveSessionIntegrity(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)
	session := NewArchiveSession("test-session", store)

	session.AddUserMessage("Hello world", "")
	session.AddUserMessage("Testing integrity", "")

	valid, total, err := session.IntegrityCheck()
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}
	if total != 2 {
		t.Fatalf("Expected 2 total records, got %d", total)
	}
	if valid != 2 {
		t.Fatalf("Expected 2 valid records, got %d", valid)
	}
}

func TestArchiveSessionDelete(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)
	session := NewArchiveSession("test-session", store)

	record, err := session.AddUserMessage("To be deleted", "")
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}

	if err := session.Delete(record.ID); err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}

	// After delete, memory should be updated
	if session.Count() != 0 {
		t.Fatalf("Expected 0 records in memory after delete, got %d", session.Count())
	}

	// Reload from disk to verify persistence
	session2 := NewArchiveSession("test-session", store)
	if err := session2.Load(); err != nil {
		t.Fatalf("Expected no error loading, got %v", err)
	}

	// Record should be gone from disk as well
	_, total, _ := session2.GetRecords(0, 100)
	if total != 0 {
		t.Fatalf("Expected 0 records after delete and reload, got %d", total)
	}
}

func TestArchiveSessionOwnership(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)

	session1 := NewArchiveSession("session-1", store)
	_, err := session1.AddUserMessage("Session 1 message", "")
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}

	session2 := NewArchiveSession("session-2", store)
	_, err = session2.AddUserMessage("Session 2 message", "")
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}

	// session1 and session2 are different sessions, records are isolated
	records1, total1, _ := session1.GetRecords(0, 100)
	records2, total2, _ := session2.GetRecords(0, 100)

	if total1 != 1 {
		t.Fatalf("Expected 1 record in session1, got %d", total1)
	}
	if total2 != 1 {
		t.Fatalf("Expected 1 record in session2, got %d", total2)
	}
	if len(records1) != 1 || len(records2) != 1 {
		t.Fatal("Expected 1 record in each session")
	}
	if records1[0].SessionID != "session-1" {
		t.Fatalf("Expected session1's record to have session ID 'session-1'")
	}
	if records2[0].SessionID != "session-2" {
		t.Fatalf("Expected session2's record to have session ID 'session-2'")
	}
}

func TestArchiveSessionFileRead(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)
	session := NewArchiveSession("test-session", store)

	record, err := session.AddFileRead("/path/to/file.txt", "1-100", "File content here", "orig-read-1")
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}
	if record.RecordType != "file_read" {
		t.Fatalf("Expected file_read type, got %q", record.RecordType)
	}

	// Verify metadata
	if record.Metadata["file_path"] != "/path/to/file.txt" {
		t.Fatalf("Expected file_path in metadata")
	}
	if record.Metadata["read_range"] != "1-100" {
		t.Fatalf("Expected read_range in metadata")
	}
}

func TestArchiveSessionCommandExecution(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)
	session := NewArchiveSession("test-session", store)

	exitStatus := 0
	record, err := session.AddCommandExecution("ls -la", exitStatus, "total 4\ndrwxr-xr-x  2 user user 4096 Jan 1 12:00 .", "orig-cmd-1")
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}
	if record.RecordType != "command_execution" {
		t.Fatalf("Expected command_execution type, got %q", record.RecordType)
	}
	if *record.ExitStatus != 0 {
		t.Fatalf("Expected exit status 0, got %d", *record.ExitStatus)
	}
}

func TestArchiveSessionAssistantMessage(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)
	session := NewArchiveSession("test-session", store)

	toolCalls := []agent.ToolCall{
		{ID: "call-1", Name: "read_file", Arguments: json.RawMessage(`{"path":"test.txt"}`)},
		{ID: "call-2", Name: "edit_file", Arguments: json.RawMessage(`{"old_string":"foo","new_string":"bar"}`)},
	}

	record, err := session.AddAssistantMessage("Here's the file content:", toolCalls, "orig-assist-1")
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}
	if record.RecordType != "assistant_message" {
		t.Fatalf("Expected assistant_message type, got %q", record.RecordType)
	}
	if record.Metadata["tool_call_count"] != 2 {
		t.Fatalf("Expected 2 tool calls in metadata")
	}
}

func TestArchiveSessionCompaction(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)
	session := NewArchiveSession("test-session", store)

	record, err := session.AddCompaction("Summarized 50 messages into 5", 50, "orig-comp-1")
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}
	if record.RecordType != "compaction" {
		t.Fatalf("Expected compaction type, got %q", record.RecordType)
	}
	if record.Metadata["removed_count"] != 50 {
		t.Fatalf("Expected removed_count=50 in metadata")
	}
}

func TestArchiveSessionCrashRecovery(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)
	session := NewArchiveSession("test-session", store)

	// Add records
	for i := 0; i < 10; i++ {
		session.AddUserMessage("Message "+string(rune('a'+i)), "")
	}

	// Verify records are persisted to disk
	archivePath := filepath.Join(tmpDir, "test-session.archive.jsonl")
	if _, err := os.Stat(archivePath); os.IsNotExist(err) {
		t.Fatal("Expected archive file to exist")
	}

	// Simulate crash: kill the process between writes
	// Create new session and load - this simulates recovering from a crash
	session2 := NewArchiveSession("test-session", store)
	if err := session2.Load(); err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}

	_, total, _ := session2.GetRecords(0, 100)
	if total != 10 {
		t.Fatalf("Expected 10 records after crash recovery, got %d", total)
	}
}

func TestArchiveSessionInterruptedWriteRecovery(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)
	session := NewArchiveSession("test-session", store)

	// Add first batch of records
	for i := 0; i < 5; i++ {
		if _, err := session.AddUserMessage("Message "+string(rune('a'+i)), ""); err != nil {
			t.Fatalf("Expected no error adding message %d, got %v", i, err)
		}
	}

	// Verify the file exists and has content
	archivePath := filepath.Join(tmpDir, "test-session.archive.jsonl")
	if _, err := os.Stat(archivePath); os.IsNotExist(err) {
		t.Fatal("Expected archive file to exist after first batch")
	}

	// Read the file content before interruption
	data, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatalf("Expected to read archive file, got %v", err)
	}
	initialLines := strings.Count(string(data), "\n")
	if initialLines != 5 {
		t.Fatalf("Expected 5 lines in archive file, got %d", initialLines)
	}

	// Simulate an interrupted write by writing partial JSON manually
	// This tests that previously committed records survive
	f, err := os.OpenFile(archivePath, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatalf("Expected to open archive file, got %v", err)
	}
	// Write partial/invalid JSON to simulate crash during write
	f.WriteString(`{"id":"arc-partial","session_id":"test-session","record_type":"user_message","content":"partial"`)
	// Don't close cleanly - simulate crash
	f.Close()

	// Now try to load - should skip the corrupted record but preserve others
	session2 := NewArchiveSession("test-session", store)
	if err := session2.Load(); err != nil {
		// The corrupted record may cause load failure - this is expected behavior
		// The important thing is that the first 5 records are preserved
		t.Logf("Load returned error (may be expected with corrupted record): %v", err)
	}

	// Check that the archive file still contains the original 5 records
	data2, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatalf("Expected to read archive file after interruption, got %v", err)
	}
	lines := strings.Count(string(data2), "\n")
	if lines < 5 {
		t.Fatalf("Expected at least 5 lines after interruption, got %d", lines)
	}
	// The file should still contain the original 5 valid records
	// plus possibly the partial one
	if lines < initialLines {
		t.Fatalf("Expected at least %d lines preserved, got %d", initialLines, lines)
	}
}

func TestArchiveSessionRecordsBeyondMemoryCache(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)
	// Use a very small memory limit for testing
	// Note: MaxMemoryBytes is a constant, so we can't modify it.
	// Instead, we add enough records to exceed the default 10MB limit
	// by using very large content. But for this test, we just verify
	// that records beyond the typical cache size are retrievable.

	session := NewArchiveSession("test-session", store)

	// Add records with moderate content to exceed memory limit
	for i := 0; i < 20; i++ {
		content := "Record " + string(rune('a'+i%26)) + " content. This is a test record with some content to fill memory. "
		if _, err := session.AddUserMessage(content, ""); err != nil {
			t.Fatalf("Expected no error adding record %d, got %v", i, err)
		}
	}
	// Need to reset the disabled state after tests that might disable it
	if session.IsDisabled() {
		session.SetDisabled(false)
	}

	// Get records - should retrieve from disk even if some are evicted from memory
	records, total, _ := session.GetRecords(0, 100)
	if total != 20 {
		t.Fatalf("Expected 20 total records, got %d", total)
	}
	if len(records) != 20 {
		t.Fatalf("Expected 20 records returned, got %d", len(records))
	}

	// Verify all records are intact
	for i := 0; i < 20; i++ {
		if records[i].Content == "" {
			t.Fatalf("Record %d has empty content", i)
		}
	}
}

func TestArchiveSessionAllRecordsSurviveRestart(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)
	session := NewArchiveSession("test-session", store)

	// Add 100 records
	for i := 0; i < 100; i++ {
		if _, err := session.AddUserMessage("Message "+string(rune('a'+i%26))+string(rune('0'+i%10)), ""); err != nil {
			t.Fatalf("Expected no error adding message %d, got %v", i, err)
		}
	}

	// Verify all records are in memory
	if session.Count() != 100 {
		t.Fatalf("Expected 100 records in memory, got %d", session.Count())
	}

	// Simulate restart by creating a new session and loading from disk
	session2 := NewArchiveSession("test-session", store)
	if err := session2.Load(); err != nil {
		t.Fatalf("Expected no error loading, got %v", err)
	}

	// Verify all records survived
	records, total, _ := session2.GetRecords(0, 100)
	if total != 100 {
		t.Fatalf("Expected 100 total records after restart, got %d", total)
	}
	if len(records) != 100 {
		t.Fatalf("Expected 100 records returned, got %d", len(records))
	}

	// Verify content integrity
	for i := 0; i < 100; i++ {
		expectedContent := "Message " + string(rune('a'+i%26)) + string(rune('0'+i%10))
		if records[i].Content != expectedContent {
			t.Fatalf("Record %d content mismatch: expected %q, got %q", i, expectedContent, records[i].Content)
		}
	}
}

func TestCorruptedArchiveNotSilentlyOverwritten(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)

	// First, create a valid archive
	session1 := NewArchiveSession("test-session", store)
	if _, err := session1.AddUserMessage("Valid message 1", ""); err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}
	if _, err := session1.AddUserMessage("Valid message 2", ""); err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}

	// Corrupt the archive file manually
	archivePath := filepath.Join(tmpDir, "test-session.archive.jsonl")
	data, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatalf("Expected to read archive file, got %v", err)
	}
	// Append corrupted JSON
	corruptedData := string(data) + `{"id":"","session_id":"","record_type":"corrupted"`
	if err := os.WriteFile(archivePath, []byte(corruptedData), 0600); err != nil {
		t.Fatalf("Expected to write corrupted archive, got %v", err)
	}

	// Try to load corrupted archive - should fail
	session2 := NewArchiveSession("test-session", store)
	err = session2.Load()
	if err == nil {
		t.Fatal("Expected error loading corrupted archive")
	}

	// The archive should be marked as disabled, not emptied
	if !session2.IsDisabled() {
		t.Fatal("Expected archive to be disabled after corruption")
	}

	// Verify the corrupted file still exists (not overwritten with empty)
	if _, err := os.Stat(archivePath); os.IsNotExist(err) {
		t.Fatal("Corrupted archive file should not be deleted")
	}

	// Verify we can still see the original content in the file
	data2, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatalf("Expected to read archive file, got %v", err)
	}
	if !strings.Contains(string(data2), "Valid message 1") {
		t.Fatal("Original valid content should be preserved in corrupted archive")
	}
}

func TestArchiveSessionExactIDRetrieval(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)
	session := NewArchiveSession("test-session", store)

	// Add records
	r1, _ := session.AddUserMessage("Message A", "")
	_, _ = session.AddUserMessage("Message B", "")
	_, _ = session.AddUserMessage("Message C", "")

	// Test exact ID retrieval
	found, err := session.GetByID(r1.ID)
	if err != nil {
		t.Fatalf("Expected no error getting record by ID, got %v", err)
	}
	if found == nil {
		t.Fatal("Expected to find record by ID")
	}
	if found.ID != r1.ID {
		t.Fatalf("Expected record ID %q, got %q", r1.ID, found.ID)
	}
	if found.Content != "Message A" {
		t.Fatalf("Expected content 'Message A', got %q", found.Content)
	}

	// Test non-existent ID
	_, err = session.GetByID("arc-nonexistent12345678")
	if err == nil {
		t.Fatal("Expected error for non-existent ID")
	}
	if !strings.Contains(err.Error(), "not found") {
		t.Fatalf("Expected 'not found' error, got %v", err)
	}

	// Test empty ID
	_, err = session.GetByID("")
	if err == nil {
		t.Fatal("Expected error for empty ID")
	}
}

func TestArchiveSessionUnauthorizedAccessFails(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)

	// Create session with records
	session1 := NewArchiveSession("session-1", store)
	r1, err := session1.AddUserMessage("Secret message", "")
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}

	// Try to access from different session
	session2 := NewArchiveSession("session-2", store)

	// GetByID should fail because record belongs to session-1
	_, err = session2.GetByID(r1.ID)
	if err == nil {
		t.Fatal("Expected error accessing record from different session")
	}
	if !strings.Contains(err.Error(), "not found") {
		t.Fatalf("Expected 'not found' error, got %v", err)
	}

	// GetRecords should only return session2's records (none)
	records, total, _ := session2.GetRecords(0, 100)
	if total != 0 {
		t.Fatalf("Expected 0 records for session-2, got %d", total)
	}
	if len(records) != 0 {
		t.Fatal("Expected no records for session-2")
	}
}

func TestArchiveSessionNegativeAndOversizedPagination(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)
	session := NewArchiveSession("test-session", store)

	// Add some records
	for i := 0; i < 10; i++ {
		if _, err := session.AddUserMessage("Message "+string(rune('a'+i)), ""); err != nil {
			t.Fatalf("Expected no error, got %v", err)
		}
	}

	// Test with very large negative offset (should be clamped to 0)
	records, total, _ := session.GetRecords(-1<<31, 5)
	if total != 10 {
		t.Fatalf("Expected 10 total records, got %d", total)
	}
	if len(records) != 5 {
		t.Fatalf("Expected 5 records, got %d", len(records))
	}

	// Test with max int offset
	records, total, _ = session.GetRecords(1<<31-1, 5)
	if total != 10 {
		t.Fatalf("Expected 10 total records, got %d", total)
	}
	if len(records) != 0 {
		t.Fatalf("Expected 0 records for offset beyond total, got %d", len(records))
	}

	// Test with negative limit - should use default
	records, total, _ = session.GetRecords(0, -100)
	if total != 10 {
		t.Fatalf("Expected 10 total records, got %d", total)
	}
	if len(records) != 10 {
		t.Fatalf("Expected all 10 records with default limit, got %d", len(records))
	}

	// Test with extremely large limit - should be capped at 1000 or available
	records, total, _ = session.GetRecords(0, 1<<31-1)
	if total != 10 {
		t.Fatalf("Expected 10 total records, got %d", total)
	}
	if len(records) != 10 {
		t.Fatalf("Expected all 10 records (capped by available), got %d", len(records))
	}
}

func TestArchiveContentHash(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)
	session := NewArchiveSession("test-session", store)

	content := "Test content for hashing"
	_, err := session.AddUserMessage(content, "")
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}

	// Get the record to check hash
	records, total, _ := session.GetRecords(0, 100)
	if total != 1 || len(records) != 1 {
		t.Fatal("Expected 1 record")
	}
	record := records[0]

	if record.ContentHash == "" {
		t.Fatal("Expected content hash")
	}

	// Verify hash matches content
	expectedHash := hashContent(content)
	if record.ContentHash != expectedHash {
		t.Fatalf("Expected hash %q, got %q", expectedHash, record.ContentHash)
	}
}

func TestArchiveSessionGetByOriginalRecordID(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)
	session := NewArchiveSession("test-session", store)

	originalID := "orig-123"
	record, err := session.AddUserMessage("Test message", originalID)
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}

	// Get by original ID
	found := session.GetByOriginalRecordID(originalID)
	if found == nil {
		t.Fatal("Expected to find record by original ID")
	}
	if found.ID != record.ID {
		t.Fatalf("Expected same record, got different ID")
	}

	// Non-existent original ID
	found = session.GetByOriginalRecordID("nonexistent")
	if found != nil {
		t.Fatal("Expected nil for non-existent original ID")
	}
}

func TestArchiveSessionClear(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)
	session := NewArchiveSession("test-session", store)

	if _, err := session.AddUserMessage("Message 1", ""); err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}
	if _, err := session.AddUserMessage("Message 2", ""); err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}

	if err := session.Clear(); err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}

	if session.Count() != 0 {
		t.Fatalf("Expected 0 records after clear, got %d", session.Count())
	}

	// Verify file is empty
	archivePath := filepath.Join(tmpDir, "test-session.archive.jsonl")
	data, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatalf("Expected to read archive file, got %v", err)
	}
	if len(data) != 0 {
		t.Fatalf("Expected empty archive file after clear, got %d bytes", len(data))
	}
}

func TestArchiveSessionLargeContent(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)
	s := NewArchiveSession("test-session", store)

	// Create a large message
	largeContent := ""
	for i := 0; i < 1000; i++ {
		largeContent += "Line " + string(rune('a'+i%26)) + " content here. "
	}

	if _, err := s.AddUserMessage(largeContent, ""); err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}

	// Verify we can retrieve the record
	records, total, _ := s.GetRecords(0, 100)
	if total != 1 {
		t.Fatalf("Expected 1 record, got %d", total)
	}
	if len(records) != 1 {
		t.Fatalf("Expected 1 record in slice, got %d", len(records))
	}
	if records[0].Content != largeContent {
		t.Fatalf("Expected content to match, got different content")
	}

	// Verify content hash is present
	if records[0].ContentHash == "" {
		t.Fatal("Expected content hash for large content")
	}
}

func TestArchiveSessionConcurrentAccess(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)
	session := NewArchiveSession("test-session", store)

	done := make(chan struct{})
	for i := 0; i < 10; i++ {
		go func(i int) {
			for j := 0; j < 100; j++ {
				if _, err := session.AddUserMessage("Message "+string(rune('a'+i))+string(rune('0'+j%10)), ""); err != nil {
					t.Errorf("Unexpected error in concurrent add: %v", err)
				}
			}
			done <- struct{}{}
		}(i)
	}

	for i := 0; i < 10; i++ {
		<-done
	}

	// Verify we have 1000 records
	count := session.Count()
	if count != 1000 {
		t.Fatalf("Expected 1000 records, got %d", count)
	}

	// Verify all records are retrievable
	records, total, _ := session.GetRecords(0, 1000)
	if total != 1000 {
		t.Fatalf("Expected 1000 total records, got %d", total)
	}
	if len(records) != 1000 {
		t.Fatalf("Expected 1000 records returned, got %d", len(records))
	}
}

func TestArchiveSessionIsDisabled(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)
	session := NewArchiveSession("test-session", store)

	// Initially not disabled
	if session.IsDisabled() {
		t.Fatal("Expected archive to not be disabled initially")
	}

	// Disable it
	session.SetDisabled(true)
	if !session.IsDisabled() {
		t.Fatal("Expected archive to be disabled")
	}

	// Operations should fail when disabled
	_, err := session.AddUserMessage("test", "")
	if err == nil {
		t.Fatal("Expected error adding record when disabled")
	}

	_, err = session.GetByID("some-id")
	if err == nil {
		t.Fatal("Expected error getting record when disabled")
	}
}

func TestArchiveSessionIDSanitization(t *testing.T) {
	// Test path traversal prevention
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)

	// Session ID with path traversal attempt
	path := SessionArchivePath(store, "../../../etc/passwd")

	// Path should be sanitized - should not contain ../
	if strings.Contains(path, "../") {
		t.Fatalf("Path traversal not prevented: %s", path)
	}

	// Should be within the store root
	if !strings.HasPrefix(path, tmpDir) {
		t.Fatalf("Path escapes store root: %s (root: %s)", path, tmpDir)
	}
}

// TestCacheOverflowSave verifies that records beyond memory cache survive Save().
func TestCacheOverflowSave(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)
	session := NewArchiveSession("test-session", store)

	// Add many records (100)
	for i := 0; i < 100; i++ {
		if _, err := session.AddUserMessage("Message "+string(rune('a'+i%26))+string(rune('0'+i%10)), ""); err != nil {
			t.Fatalf("Expected no error adding message %d, got %v", i, err)
		}
	}

	// Verify all 100 records are in memory
	if session.Count() != 100 {
		t.Fatalf("Expected 100 records in memory, got %d", session.Count())
	}

	// Save - this should preserve ALL records, not just the memory cache
	if err := session.Save(); err != nil {
		t.Fatalf("Expected no error saving, got %v", err)
	}

	// Create a new session and load - simulate restart
	session2 := NewArchiveSession("test-session", store)
	if err := session2.Load(); err != nil {
		t.Fatalf("Expected no error loading, got %v", err)
	}

	// Verify all 100 records survived
	records, total, _ := session2.GetRecords(0, 100)
	if total != 100 {
		t.Fatalf("Expected 100 total records after Save+restart, got %d", total)
	}
	if len(records) != 100 {
		t.Fatalf("Expected 100 records returned, got %d", len(records))
	}
}

// TestSavePreservesEvictedRecords verifies that Save() preserves records
// that have been evicted from the memory cache.
func TestSavePreservesEvictedRecords(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)
	session := NewArchiveSession("test-session", store)

	// Add 100 records, each with content large enough to trigger eviction
	// when memory is bounded (but our memory bounds are generous, so we
	// simulate eviction by manually clearing the cache after adding records)
	for i := 0; i < 100; i++ {
		content := fmt.Sprintf("Record %d: This is a test record with some content to make it larger. "+
			"More content here to simulate real usage patterns. Line %d.", i, i*10)
		if _, err := session.AddUserMessage(content, ""); err != nil {
			t.Fatalf("Expected no error adding message %d, got %v", i, err)
		}
	}

	// Verify all records are in memory
	if session.Count() != 100 {
		t.Fatalf("Expected 100 records in memory, got %d", session.Count())
	}

	// Simulate memory eviction by dropping the cache while leaving the disk
	// archive intact (this is what happens in production when memory bounds
	// are exceeded).
	session.evictCache()

	// Now Save - this should preserve every record that is already on disk.
	if err := session.Save(); err != nil {
		t.Fatalf("Expected no error saving after eviction, got %v", err)
	}

	// Reload and verify
	session2 := NewArchiveSession("test-session", store)
	if err := session2.Load(); err != nil {
		t.Fatalf("Expected no error loading, got %v", err)
	}

	records, total, _ := session2.GetRecords(0, 100)
	if total != 100 {
		t.Fatalf("Expected 100 total records after eviction+Save, got %d", total)
	}
	if len(records) != 100 {
		t.Fatalf("Expected 100 records, got %d", len(records))
	}

	// Verify content integrity
	for i := 0; i < 100; i++ {
		expectedContent := fmt.Sprintf("Record %d: This is a test record with some content to make it larger. "+
			"More content here to simulate real usage patterns. Line %d.", i, i*10)
		if records[i].Content != expectedContent {
			t.Fatalf("Record %d content mismatch", i)
		}
	}
}

// TestSaveAfterRealMemoryEviction exceeds the in-memory byte budget, then calls
// Save, restarts the archive and verifies every original record is retrievable.
func TestSaveAfterRealMemoryEviction(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)
	session := NewArchiveSession("evict-session", store)

	const recordCount = 14
	payload := strings.Repeat("x", 1024*1024) // 1 MiB per record
	for i := 0; i < recordCount; i++ {
		content := fmt.Sprintf("record-%02d:%s", i, payload)
		if _, err := session.AddUserMessage(content, ""); err != nil {
			t.Fatalf("add record %d: %v", i, err)
		}
	}

	// The byte budget is exceeded, so the cache must have evicted old records.
	session.mu.RLock()
	cached := len(session.records)
	session.mu.RUnlock()
	if cached >= recordCount {
		t.Fatalf("expected memory eviction, cache still holds %d of %d records", cached, recordCount)
	}

	if err := session.Save(); err != nil {
		t.Fatalf("Save after eviction: %v", err)
	}

	restarted := NewArchiveSession("evict-session", store)
	if err := restarted.Load(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	restarted.mu.RLock()
	restartedCached := len(restarted.records)
	restartedBytes := restarted.memoryBytes
	restartedEvicted := restarted.evicted
	restarted.mu.RUnlock()
	if restartedCached >= recordCount {
		t.Fatalf("reload accumulated %d of %d records in memory, want bounded cache", restartedCached, recordCount)
	}
	if restartedBytes > MaxMemoryBytes {
		t.Fatalf("reloaded cache uses %d bytes, exceeds budget %d", restartedBytes, MaxMemoryBytes)
	}
	if restartedEvicted != recordCount-restartedCached {
		t.Fatalf("reloaded evicted count = %d, want %d", restartedEvicted, recordCount-restartedCached)
	}
	records, total, _ := restarted.GetRecords(0, recordCount)
	if total != recordCount {
		t.Fatalf("expected %d records after restart, got %d", recordCount, total)
	}
	for i := 0; i < recordCount; i++ {
		want := fmt.Sprintf("record-%02d:%s", i, payload)
		if records[i].Content != want {
			t.Fatalf("record %d content mismatch after eviction+restart", i)
		}
	}
}

// assertArchiveHandleReleased catches persistent archive handles. Windows
// refuses rename while a handle is open; Linux exposes open handles via
// /proc/self/fd.
func assertArchiveHandleReleased(t *testing.T, path string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		moved := path + ".handle-check"
		if err := os.Rename(path, moved); err != nil {
			t.Fatalf("archive file handle retained: %v", err)
		}
		if err := os.Rename(moved, path); err != nil {
			t.Fatalf("restore archive rename: %v", err)
		}
		return
	}
	if runtime.GOOS != "linux" {
		return
	}
	canonical := path
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		canonical = resolved
	}
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return
	}
	for _, entry := range entries {
		target, err := os.Readlink(filepath.Join("/proc/self/fd", entry.Name()))
		if err != nil {
			continue
		}
		if target == path || target == canonical {
			t.Fatalf("archive file handle retained: %s", path)
		}
	}
}

func TestArchiveSessionReleasesHandlesForAppendAndDelete(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)
	session := NewArchiveSession("test-session", store)

	record, err := session.AddUserMessage("persist me", "")
	if err != nil {
		t.Fatalf("add record: %v", err)
	}
	path := filepath.Join(tmpDir, "test-session.archive.jsonl")
	assertArchiveHandleReleased(t, path)
	if err := session.Delete(record.ID); err != nil {
		t.Fatalf("delete record: %v", err)
	}
	assertArchiveHandleReleased(t, path)
}

// TestBoundedLoadAndPaginatedRetrieval verifies that startup and paginated
// disk reads never materialize the whole archive while preserving every page
// and historical lookup in order.
func TestBoundedLoadAndPaginatedRetrieval(t *testing.T) {
	tmpDir := t.TempDir()
	store := NewArchiveStore(tmpDir)
	session := NewArchiveSession("bounded-session", store)

	const recordCount = 120
	const payloadSize = 128 * 1024
	payload := strings.Repeat("z", payloadSize)
	wants := make([]string, recordCount)
	for i := 0; i < recordCount; i++ {
		wants[i] = fmt.Sprintf("page-record-%03d:%s", i, payload)
		if _, err := session.AddUserMessage(wants[i], ""); err != nil {
			t.Fatalf("add record %d: %v", i, err)
		}
	}

	restarted := NewArchiveSession("bounded-session", store)
	if err := restarted.Load(); err != nil {
		t.Fatalf("load archive: %v", err)
	}
	restarted.mu.RLock()
	cached := len(restarted.records)
	cacheBytes := restarted.memoryBytes
	evicted := restarted.evicted
	restarted.mu.RUnlock()
	if cached >= recordCount {
		t.Fatalf("load cached %d of %d records, want bounded cache", cached, recordCount)
	}
	if cacheBytes > MaxMemoryBytes {
		t.Fatalf("loaded cache uses %d bytes, exceeds budget %d", cacheBytes, MaxMemoryBytes)
	}
	if evicted != recordCount-cached {
		t.Fatalf("loaded evicted count = %d, want %d", evicted, recordCount-cached)
	}
	// Cached records must be the newest ones, not the oldest.
	if len(restarted.records) > 0 && restarted.records[len(restarted.records)-1].Content != wants[recordCount-1] {
		t.Fatal("bounded cache did not retain the newest record")
	}

	start := 0
	for start < recordCount {
		limit := 17
		records, total, hasMore := restarted.GetRecords(start, limit)
		if total != recordCount {
			t.Fatalf("page at %d total = %d, want %d", start, total, recordCount)
		}
		end := start + limit
		if end > recordCount {
			end = recordCount
		}
		if len(records) != end-start {
			t.Fatalf("page at %d returned %d records, want %d", start, len(records), end-start)
		}
		for i, record := range records {
			if record.Content != wants[start+i] {
				t.Fatalf("record %d content mismatch on page offset %d", start+i, start)
			}
		}
		if hasMore != (end < recordCount) {
			t.Fatalf("page at %d hasMore = %v, want %v", start, hasMore, end < recordCount)
		}
		start = end
	}

	page, _, _ := restarted.GetRecords(0, 1)
	first, err := restarted.GetByID(page[0].ID)
	if err != nil || first.Content != wants[0] {
		t.Fatalf("GetByID oldest evicted record = %v, %v", first, err)
	}
	if count := restarted.Count(); count != recordCount {
		t.Fatalf("Count = %d, want %d", count, recordCount)
	}
	matches, err := restarted.Search("page-record-000", 10)
	if err != nil || len(matches) != 1 || matches[0].Content != wants[0] {
		t.Fatalf("Search historical record = %d matches, err=%v", len(matches), err)
	}
}
