package sessions

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestLoadPageLargeHistoryAllocatesBoundedPage(t *testing.T) {
	root, work := t.TempDir(), t.TempDir()
	s := NewStore(root)
	m, e := s.Create(work)
	if e != nil {
		t.Fatal(e)
	}
	const n = 50050
	f, e := os.Create(filepath.Join(root, m.ID, "events.jsonl"))
	if e != nil {
		t.Fatal(e)
	}
	for i := 0; i < n; i++ {
		fmt.Fprintf(f, `{"id":"r%d","type":"user_message","content":"message-%d"}`+"\n", i, i)
	}
	f.Close()
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	p, e := s.LoadPage(m.ID, 50000, 50)
	runtime.ReadMemStats(&after)
	if e != nil {
		t.Fatal(e)
	}
	if len(p.Records) != 50 || p.Total != n || p.Records[0].Content != "message-50000" {
		t.Fatalf("unexpected page %#v", p)
	}
	if delta := after.TotalAlloc - before.TotalAlloc; !raceEnabled && delta > 8<<20 {
		t.Fatalf("page allocated %d bytes (>8MiB)", delta)
	}
	t.Logf("50k history page TotalAlloc delta: %d bytes", after.TotalAlloc-before.TotalAlloc)
}
