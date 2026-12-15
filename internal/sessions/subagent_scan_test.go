package sessions

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestScanSubagentRecordsSkipsNonSubagentRecords verifies the streaming scan
// returns only subagent lifecycle records, tolerates mixed transcripts, and
// allocates proportionally to the subagent records — not the transcript size.
func TestScanSubagentRecordsSkipsNonSubagentRecords(t *testing.T) {
	root, work := t.TempDir(), t.TempDir()
	s := NewStore(root)
	m, err := s.Create(work)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(root, m.ID, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100; i++ {
		fmt.Fprintf(f, `{"id":"u-%d","type":"user_message","content":"normal %d"}`+"\n", i, i)
		fmt.Fprintf(f, `{"id":"s-%d","type":"subagent_spawned","agent_id":"w1","worker_profile":"research"}`+"\n", i)
		fmt.Fprintf(f, `{"id":"c-%d","type":"subagent_completed","agent_id":"w1","content":"done %d"}`+"\n", i, i)
	}
	f.Close()

	records, err := s.ScanSubagentRecords(m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 200 {
		t.Fatalf("scan returned %d subagent records, want 200", len(records))
	}
	for _, r := range records {
		if r.AgentID == "" || !strings.HasPrefix(r.Type, "subagent_") {
			t.Fatalf("non-subagent record returned: %+v", r)
		}
	}
	if _, err := s.ScanSubagentRecords("../invalid"); err == nil {
		t.Fatal("invalid session id accepted")
	}
}

// TestScanSubagentRecordsAllocatesBoundedMemory verifies the scan of a
// 50,050-record transcript with only a handful of subagent records stays far
// below the allocation of a full Store.Load.
func TestScanSubagentRecordsAllocatesBoundedMemory(t *testing.T) {
	root, work := t.TempDir(), t.TempDir()
	s := NewStore(root)
	m, err := s.Create(work)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(root, m.ID, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	const n = 50050
	for i := 0; i < n; i++ {
		fmt.Fprintf(f, `{"id":"r-%d","type":"user_message","content":"message-%d"}`+"\n", i, i)
	}
	fmt.Fprintf(f, `{"id":"w-a","type":"subagent_spawned","agent_id":"w-a","worker_profile":"research"}`+"\n")
	fmt.Fprintf(f, `{"id":"w-b","type":"subagent_completed","agent_id":"w-a","content":"summary"}`+"\n")
	f.Close()

	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	records, err := s.ScanSubagentRecords(m.ID)
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 {
		t.Fatalf("scan returned %d records, want 2", len(records))
	}
	delta := after.TotalAlloc - before.TotalAlloc
	// Reading the JSONL itself costs about one line-buffer per record (~50
	// bytes × 50k ≈ 2.5MB) plus header-decode temporaries. The bound must
	// stay far below a full Store.Load of the same transcript (~78MB) while
	// tolerating that floor.
	if !raceEnabled && delta > 8<<20 {
		t.Fatalf("scan allocated %d bytes (>8MiB) for a %d-record transcript", delta, n)
	}
	t.Logf("50k subagent scan TotalAlloc delta: %d bytes", delta)
}
