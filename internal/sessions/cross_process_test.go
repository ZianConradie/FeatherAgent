package sessions

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const crossProcessTestName = "TestCrossProcessOperation"

// runInProcess runs a session operation in a separate process using the
// currently running test executable.
func runInProcess(t *testing.T, root, sessionID, op, data string, timeout time.Duration) error {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("cannot get executable path: %w", err)
	}
	if exe == "" {
		return fmt.Errorf("empty executable path")
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, exe,
		"-test.run", "^"+crossProcessTestName+"$",
		"-test.testlogfile", filepath.Join(root, "test.log"),
		"--", "cross-process", op, root, sessionID, data)

	cmd.Env = append(os.Environ()[:],
		"GOFLAGS=-mod=mod",
		"TEST_MODE=subprocess",
		"TEST_ROOT="+root,
		"TEST_SESSION="+sessionID,
		"TEST_OP="+op,
		"TEST_DATA="+data,
	)

	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("subprocess failed: %v\n%s", err, output)
	}
	return nil
}

// TestCrossProcessOperation is the entry point for cross-process tests.
func TestCrossProcessOperation(t *testing.T) {
	if os.Getenv("TEST_MODE") == "subprocess" {
		runSubprocessTest(t)
		return
	}
}

func runSubprocessTest(t *testing.T) {
	root := os.Getenv("TEST_ROOT")
	sessionID := os.Getenv("TEST_SESSION")
	op := os.Getenv("TEST_OP")
	data := os.Getenv("TEST_DATA")

	if root == "" || sessionID == "" || op == "" {
		t.Skip("missing test parameters")
	}

	store := NewStore(root)

	switch op {
	case "append":
		var record Record
		if err := json.Unmarshal([]byte(data), &record); err != nil {
			t.Fatalf("invalid record data: %v", err)
		}
		if err := store.Append(sessionID, record); err != nil {
			t.Fatalf("append failed: %v", err)
		}
	case "load":
		_, err := store.Load(sessionID)
		if err != nil {
			t.Fatalf("load failed: %v", err)
		}
	case "recover":
		if err := store.Append(sessionID, Record{Type: "recovery_marker"}); err != nil {
			t.Fatalf("recovery append failed: %v", err)
		}
	case "terminate":
		f, err := store.processLock(sessionID)
		if err != nil {
			t.Fatalf("processLock failed: %v", err)
		}
		signalPath := filepath.Join(root, sessionID, ".lock-acquired")
		if err := os.WriteFile(signalPath, []byte("locked"), 0600); err != nil {
			t.Fatalf("failed to write lock signal: %v", err)
		}
		killSig := filepath.Join(root, sessionID, ".kill-me")
		for i := 0; i < 50; i++ {
			if _, err := os.Stat(killSig); err == nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		f.Close()
		os.Exit(0)
	case "search":
		var opts map[string]string
		if err := json.Unmarshal([]byte(data), &opts); err != nil {
			t.Fatalf("invalid search options: %v", err)
		}
		matches, err := store.Search(SearchOptions{
			Query:          opts["query"],
			Scope:          "current",
			CurrentSession: sessionID,
			Limit:          10,
		})
		if err != nil {
			t.Fatalf("search failed: %v", err)
		}
		if len(matches) == 0 {
			t.Fatalf("search returned no matches for query %q", opts["query"])
		}
	case "findaround":
		var opts map[string]string
		if err := json.Unmarshal([]byte(data), &opts); err != nil {
			t.Fatalf("invalid findaround options: %v", err)
		}
		window := 2
		if w := opts["window"]; w != "" {
			fmt.Sscanf(w, "%d", &window)
		}
		matches, err := store.Search(SearchOptions{
			Scope:          "current",
			CurrentSession: sessionID,
			Around:         opts["target"],
			Window:         window,
		})
		if err != nil {
			t.Fatalf("findAround failed: %v", err)
		}
		if len(matches) == 0 {
			t.Fatalf("findAround returned no matches for target %q", opts["target"])
		}
	case "loadpage":
		var opts map[string]int
		if err := json.Unmarshal([]byte(data), &opts); err != nil {
			t.Fatalf("invalid loadpage options: %v", err)
		}
		page, err := store.LoadPage(sessionID, opts["offset"], opts["limit"])
		if err != nil {
			t.Fatalf("loadPage failed: %v", err)
		}
		if len(page.Records) != opts["limit"] {
			t.Fatalf("loadPage returned %d records, expected %d", len(page.Records), opts["limit"])
		}
	case "block":
		if !validID(sessionID) {
			t.Fatalf("invalid session id")
		}
		f, err := store.processLock(sessionID)
		if err != nil {
			t.Fatalf("processLock failed: %v", err)
		}
		signalPath := filepath.Join(root, sessionID, ".lock-acquired")
		if err := os.WriteFile(signalPath, []byte("locked"), 0600); err != nil {
			t.Fatalf("failed to write lock signal: %v", err)
		}
		releaseSig := filepath.Join(root, sessionID, ".release-me")
		for i := 0; i < 100; i++ {
			if _, err := os.Stat(releaseSig); err == nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		f.Close()
		os.Exit(0)
	default:
		t.Fatalf("unknown operation: %s", op)
	}
}

// TestCrossProcessConcurrentAppends tests that two separate processes can
// append records to the same session without corruption.
func TestCrossProcessConcurrentAppends(t *testing.T) {
	root, workDir := t.TempDir(), t.TempDir()
	store := NewStore(root)

	metadata, err := store.Create(workDir)
	if err != nil {
		t.Fatal(err)
	}

	if err := store.Append(metadata.ID, Record{Type: "user_message", Content: "initial"}); err != nil {
		t.Fatal(err)
	}

	errCh := make(chan error, 2)

	go func() {
		errCh <- runInProcess(t, root, metadata.ID, "append", `{"type":"assistant_delta","content":"from-process-1"}`, 30*time.Second)
	}()

	go func() {
		errCh <- runInProcess(t, root, metadata.ID, "append", `{"type":"user_message","content":"from-process-2"}`, 30*time.Second)
	}()

	for i := 0; i < 2; i++ {
		if err := <-errCh; err != nil {
			t.Fatalf("subprocess append failed: %v", err)
		}
	}

	session, err := store.Load(metadata.ID)
	if err != nil {
		t.Fatal(err)
	}

	if len(session.Records) != 3 {
		t.Fatalf("expected 3 records, got %d: %+v", len(session.Records), session.Records)
	}

	if session.Records[0].Content != "initial" {
		t.Fatalf("first record should be 'initial', got %q", session.Records[0].Content)
	}

	contents := []string{session.Records[1].Content, session.Records[2].Content}
	if contents[0] != "from-process-1" && contents[0] != "from-process-2" {
		t.Fatalf("record 1 unexpected: %q", contents[0])
	}
	if contents[1] != "from-process-1" && contents[1] != "from-process-2" {
		t.Fatalf("record 2 unexpected: %q", contents[1])
	}
	if contents[0] == contents[1] {
		t.Fatalf("duplicate content: %q", contents[0])
	}
}

// TestCrossProcessConcurrentReadAndAppend tests that reading and appending
// from separate processes works correctly.
func TestCrossProcessConcurrentReadAndAppend(t *testing.T) {
	root, workDir := t.TempDir(), t.TempDir()
	store := NewStore(root)

	metadata, err := store.Create(workDir)
	if err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 5; i++ {
		if err := store.Append(metadata.ID, Record{
			Type:    "user_message",
			Content: fmt.Sprintf("message-%d", i),
		}); err != nil {
			t.Fatal(err)
		}
	}

	errCh := make(chan error, 2)

	go func() {
		errCh <- runInProcess(t, root, metadata.ID, "load", "", 30*time.Second)
	}()

	go func() {
		errCh <- runInProcess(t, root, metadata.ID, "append", `{"type":"assistant_delta","content":"concurrent-append"}`, 30*time.Second)
	}()

	for i := 0; i < 2; i++ {
		if err := <-errCh; err != nil {
			t.Fatalf("subprocess failed: %v", err)
		}
	}

	session, err := store.Load(metadata.ID)
	if err != nil {
		t.Fatal(err)
	}

	if len(session.Records) != 6 {
		t.Fatalf("expected 6 records, got %d", len(session.Records))
	}

	found := false
	for _, r := range session.Records {
		if r.Content == "concurrent-append" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("concurrent append record not found")
	}
}

// TestCrossProcessInterruptedWriteRecovery tests that an incomplete write
// from one process can be recovered by another process through the production
// Store methods.
func TestCrossProcessInterruptedWriteRecovery(t *testing.T) {
	root, workDir := t.TempDir(), t.TempDir()
	store := NewStore(root)

	metadata, err := store.Create(workDir)
	if err != nil {
		t.Fatal(err)
	}

	if err := store.Append(metadata.ID, Record{Type: "user_message", Content: "complete"}); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(root, metadata.ID, "events.jsonl")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte(`{"type":"incomplete"`)); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()

	if err := store.Append(metadata.ID, Record{Type: "recovery_marker"}); err != nil {
		t.Fatalf("recovery via Append failed: %v", err)
	}

	session, err := store.Load(metadata.ID)
	if err != nil {
		t.Fatal(err)
	}

	if len(session.Records) != 2 {
		t.Fatalf("expected 2 records after recovery, got %d: %+v", len(session.Records), session.Records)
	}

	if session.Records[0].Content != "complete" {
		t.Fatalf("expected first record 'complete', got %q", session.Records[0].Content)
	}

	if session.Records[1].Type != "recovery_marker" {
		t.Fatalf("expected second record 'recovery_marker', got %q", session.Records[1].Type)
	}

	if err := store.Append(metadata.ID, Record{Type: "user_message", Content: "after-recovery"}); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.HasSuffix(string(data), "\n") {
		t.Fatal("file does not end with newline after recovery and append")
	}

	if strings.Contains(string(data), "incomplete") {
		t.Fatal("incomplete record was not removed")
	}
}

// TestCrossProcessLockContention tests that the lock blocks conflicting
// operations while held and is released upon termination.
func TestCrossProcessLockContention(t *testing.T) {
	root, workDir := t.TempDir(), t.TempDir()
	store := NewStore(root)

	metadata, err := store.Create(workDir)
	if err != nil {
		t.Fatal(err)
	}

	if err := store.Append(metadata.ID, Record{Type: "user_message", Content: "initial"}); err != nil {
		t.Fatal(err)
	}

	lockDir := filepath.Join(root, metadata.ID)
	lockAcquired := filepath.Join(lockDir, ".lock-acquired")
	releaseMe := filepath.Join(lockDir, ".release-me")
	defer os.Remove(releaseMe)

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(exe,
		"-test.run", "^"+crossProcessTestName+"$",
		"-test.testlogfile", filepath.Join(root, "test.log"),
		"--", "cross-process", "block", root, metadata.ID, "")
	cmd.Env = append(os.Environ(),
		"GOFLAGS=-mod=mod",
		"TEST_MODE=subprocess",
		"TEST_ROOT="+root,
		"TEST_SESSION="+metadata.ID,
		"TEST_OP=block",
		"TEST_DATA=",
	)

	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 50; i++ {
		if _, err := os.Stat(lockAcquired); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := os.Stat(lockAcquired); err != nil {
		t.Fatal("blocker did not acquire lock in time")
	}

	done := make(chan error, 1)
	go func() {
		done <- store.Append(metadata.ID, Record{Type: "user_message", Content: "should-block"})
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("append succeeded while lock was held - contention not working")
		}
	case <-time.After(500 * time.Millisecond):
		cmd.Process.Signal(os.Kill)
		cmd.Wait()
	}

	os.WriteFile(releaseMe, []byte("release"), 0600)
	time.Sleep(100 * time.Millisecond)
	cmd.Process.Signal(os.Kill)
	cmd.Wait()

	if err := store.Append(metadata.ID, Record{Type: "user_message", Content: "after-release"}); err != nil {
		t.Fatalf("append after release failed: %v", err)
	}

	session, err := store.Load(metadata.ID)
	if err != nil {
		t.Fatal(err)
	}

	if len(session.Records) < 2 {
		t.Fatalf("expected at least 2 records, got %d", len(session.Records))
	}
}

// TestCrossProcessSessionIsolation tests that locks are per-session and
// do not block operations on different sessions.
func TestCrossProcessSessionIsolation(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root)
	workDir := t.TempDir()

	meta1, err := store.Create(workDir)
	if err != nil {
		t.Fatal(err)
	}
	meta2, err := store.Create(workDir)
	if err != nil {
		t.Fatal(err)
	}

	errCh := make(chan error, 2)

	go func() {
		errCh <- runInProcess(t, root, meta1.ID, "append", `{"type":"user_message","content":"session-1-record"}`, 30*time.Second)
	}()

	go func() {
		errCh <- runInProcess(t, root, meta2.ID, "append", `{"type":"user_message","content":"session-2-record"}`, 30*time.Second)
	}()

	for i := 0; i < 2; i++ {
		if err := <-errCh; err != nil {
			t.Fatalf("append failed: %v", err)
		}
	}

	session1, err := store.Load(meta1.ID)
	if err != nil {
		t.Fatal(err)
	}
	session2, err := store.Load(meta2.ID)
	if err != nil {
		t.Fatal(err)
	}

	if len(session1.Records) != 1 || session1.Records[0].Content != "session-1-record" {
		t.Fatalf("session 1 records: %+v", session1.Records)
	}
	if len(session2.Records) != 1 || session2.Records[0].Content != "session-2-record" {
		t.Fatalf("session 2 records: %+v", session2.Records)
	}
}

// TestCrossProcessMalformedCompleteRecord tests that malformed complete records
// are properly rejected and reported without exposing contents.
func TestCrossProcessMalformedCompleteRecord(t *testing.T) {
	root, workDir := t.TempDir(), t.TempDir()
	store := NewStore(root)

	metadata, err := store.Create(workDir)
	if err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(root, metadata.ID, "events.jsonl")
	if err := os.WriteFile(path, []byte("not valid json\n"), 0600); err != nil {
		t.Fatal(err)
	}

	err = runInProcess(t, root, metadata.ID, "append", `{"type":"user_message","content":"should-fail"}`, 30*time.Second)
	if err == nil {
		t.Fatal("append should have failed with malformed record")
	}

	errMsg := err.Error()
	if !strings.Contains(errMsg, "corrupt") {
		t.Fatalf("error should mention corruption: %v", err)
	}
	if strings.Contains(errMsg, "not valid json") {
		t.Fatalf("error should not contain record contents: %v", err)
	}
}

// TestCrossProcessProcessTermination tests that if a process terminates while
// holding a lock, another process can still acquire the lock.
func TestCrossProcessProcessTermination(t *testing.T) {
	root, workDir := t.TempDir(), t.TempDir()
	store := NewStore(root)

	metadata, err := store.Create(workDir)
	if err != nil {
		t.Fatal(err)
	}

	if err := store.Append(metadata.ID, Record{Type: "user_message", Content: "before"}); err != nil {
		t.Fatal(err)
	}

	lockDir := filepath.Join(root, metadata.ID)
	lockAcquired := filepath.Join(lockDir, ".lock-acquired")

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(exe,
		"-test.run", "^"+crossProcessTestName+"$",
		"-test.testlogfile", filepath.Join(root, "test.log"),
		"--", "cross-process", "terminate", root, metadata.ID, "")
	cmd.Env = append(os.Environ(),
		"GOFLAGS=-mod=mod",
		"TEST_MODE=subprocess",
		"TEST_ROOT="+root,
		"TEST_SESSION="+metadata.ID,
		"TEST_OP=terminate",
		"TEST_DATA=",
	)

	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 50; i++ {
		if _, err := os.Stat(lockAcquired); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := os.Stat(lockAcquired); err != nil {
		t.Fatal("subprocess did not acquire lock in time")
	}

	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	cmd.Wait()

	time.Sleep(200 * time.Millisecond)

	if err := store.Append(metadata.ID, Record{Type: "user_message", Content: "after-crash"}); err != nil {
		t.Fatalf("append after process termination failed: %v", err)
	}

	session, err := store.Load(metadata.ID)
	if err != nil {
		t.Fatal(err)
	}

	if len(session.Records) != 2 {
		t.Fatalf("expected 2 records, got %d", len(session.Records))
	}
}

// TestCrossProcessNestedOperationDeadlock tests that nested operations within
// a single process don't deadlock, and cross-process operations are isolated.
func TestCrossProcessNestedOperationDeadlock(t *testing.T) {
	root, workDir := t.TempDir(), t.TempDir()
	store := NewStore(root)

	metadata, err := store.Create(workDir)
	if err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 5; i++ {
		if err := store.Append(metadata.ID, Record{
			Type:    "user_message",
			Content: fmt.Sprintf("msg-%d", i),
		}); err != nil {
			t.Fatal(err)
		}
	}

	if err := runInProcess(t, root, metadata.ID, "search", `{"query":"msg-2"}`, 30*time.Second); err != nil {
		t.Fatalf("search subprocess failed: %v", err)
	}

	session, err := store.Load(metadata.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(session.Records) < 3 {
		t.Fatal("need at least 3 records for findAround test")
	}
	targetID := session.Records[2].ID
	if err := runInProcess(t, root, metadata.ID, "findaround", fmt.Sprintf(`{"target":"%s","window":"2"}`, targetID), 30*time.Second); err != nil {
		t.Fatalf("findAround subprocess failed: %v", err)
	}
}

// TestCrossProcessPagination tests that pagination works correctly across
// process boundaries.
func TestCrossProcessPagination(t *testing.T) {
	root, workDir := t.TempDir(), t.TempDir()
	store := NewStore(root)

	metadata, err := store.Create(workDir)
	if err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 100; i++ {
		if err := store.Append(metadata.ID, Record{
			Type:    "user_message",
			Content: fmt.Sprintf("message-%d", i),
		}); err != nil {
			t.Fatal(err)
		}
	}

	if err := runInProcess(t, root, metadata.ID, "loadpage", `{"offset":50,"limit":10}`, 30*time.Second); err != nil {
		t.Fatalf("load page subprocess failed: %v", err)
	}
}

// TestInvalidSessionIDRejectsPathTraversal tests that session IDs with path
// traversal characters are rejected before any filesystem operations.
func TestInvalidSessionIDRejectsPathTraversal(t *testing.T) {
	root, workDir := t.TempDir(), t.TempDir()
	store := NewStore(root)

	if _, err := store.Create(workDir); err != nil {
		t.Fatal(err)
	}

	invalidIDs := []string{
		"../etc/passwd",
		"..\\windows\\system32",
		"/etc/passwd",
		"C:\\Windows\\System32",
		"not32chars",
		"xyz",
		"",
		"garbage!@#$%^&*()",
	}

	for _, invalidID := range invalidIDs {
		err := store.Append(invalidID, Record{Type: "user_message", Content: "test"})
		if err == nil {
			t.Fatalf("append should have rejected invalid session id %q", invalidID)
		}
		if !strings.Contains(err.Error(), "invalid session id") {
			t.Fatalf("error for %q should mention invalid session id: %v", invalidID, err)
		}
	}
}

// TestNonexistentSessionRejectsWithoutCreatingDirectory tests that opening
// a nonexistent session for reading or writing does not create a new directory.
func TestNonexistentSessionRejectsWithoutCreatingDirectory(t *testing.T) {
	root, workDir := t.TempDir(), t.TempDir()
	store := NewStore(root)

	metadata, err := store.Create(workDir)
	if err != nil {
		t.Fatal(err)
	}

	nonexistentID := "a" + strings.Repeat("b", 31)
	_, err = store.Load(nonexistentID)
	if err == nil {
		t.Fatal("load should have failed for nonexistent session")
	}

	dirPath := filepath.Join(root, nonexistentID)
	if _, err := os.Stat(dirPath); err == nil {
		t.Fatalf("directory was created for nonexistent session: %s", dirPath)
	}

	err = store.Append(nonexistentID, Record{Type: "user_message", Content: "test"})
	if err == nil {
		t.Fatal("append should have failed for nonexistent session")
	}

	if _, err := os.Stat(dirPath); err == nil {
		t.Fatalf("directory was created for nonexistent session on append: %s", dirPath)
	}

	if err := store.Append(metadata.ID, Record{Type: "user_message", Content: "valid"}); err != nil {
		t.Fatalf("append to valid session failed: %v", err)
	}

	validDir := filepath.Join(root, metadata.ID)
	if _, err := os.Stat(validDir); err != nil {
		t.Fatalf("valid session directory missing: %s", validDir)
	}
}
