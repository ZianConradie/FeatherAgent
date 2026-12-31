package benchmark

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/sessions"
)

type enduranceProvider struct {
	mu    sync.Mutex
	round int
}

func (p *enduranceProvider) Stream(_ context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.mu.Lock()
	p.round++
	round := p.round
	p.mu.Unlock()
	out := make(chan agent.StreamEvent, 2)
	errs := make(chan error)
	out <- agent.StreamEvent{TextDelta: fmt.Sprintf("endurance reply %d: %s", round, strings.Repeat("steady-state ", 8))}
	out <- agent.StreamEvent{Finish: true}
	close(out)
	close(errs)
	return out, errs
}

func enduranceTreeBytes(t *testing.T, root string) (int64, int64) {
	t.Helper()
	var sessionBytes, archiveBytes int64
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if strings.HasPrefix(filepath.ToSlash(rel), "archives/") {
			archiveBytes += info.Size()
		} else if strings.HasPrefix(filepath.ToSlash(rel), "sessions/") {
			sessionBytes += info.Size()
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return sessionBytes, archiveBytes
}

// TestEnduranceHarness runs a bounded, deterministic multi-turn session
// workload through the real runtime, archive, and session event log. It logs
// duration, incremental allocations, disk growth, and steady-state goroutine
// counts; set FEATHERAGENT_ENDURANCE_TURNS (or use tools/run-endurance.sh) for
// longer local runs. It is a bounded endurance harness, not a multi-hour claim.
func TestEnduranceHarness(t *testing.T) {
	turns := 20
	if raw := strings.TrimSpace(os.Getenv("FEATHERAGENT_ENDURANCE_TURNS")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 {
			t.Fatalf("FEATHERAGENT_ENDURANCE_TURNS=%q must be a positive integer", raw)
		}
		turns = parsed
	}
	root := t.TempDir()
	workspace := filepath.Join(root, "project")
	if err := os.MkdirAll(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	store := sessions.NewStore(filepath.Join(root, "sessions"))
	meta, err := store.Create(workspace)
	if err != nil {
		t.Fatal(err)
	}
	provider := &enduranceProvider{}
	rt, err := sessions.Resume(store, meta.ID, agent.Runtime{Provider: provider, Model: "endurance-mock"})
	if err != nil {
		t.Fatal(err)
	}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	start := time.Now()
	half := turns / 2
	var halfBytes, halfSessionBytes, halfArchiveBytes, halfGoroutines int64
	for i := 0; i < turns; i++ {
		events, results := rt.Run(context.Background(), fmt.Sprintf("endurance turn %d", i+1))
		for range events {
		}
		result := <-results
		if result.Err != nil {
			t.Fatalf("endurance turn %d failed: %v", i+1, result.Err)
		}
		if half > 0 && i+1 == half {
			halfSessionBytes, halfArchiveBytes = enduranceTreeBytes(t, root)
			halfBytes = halfSessionBytes + halfArchiveBytes
			halfGoroutines = int64(runtime.NumGoroutine())
		}
	}
	elapsed := time.Since(start)
	runtime.GC()
	runtime.ReadMemStats(&after)
	time.Sleep(20 * time.Millisecond)
	finalGoroutines := runtime.NumGoroutine()
	sessionBytes, archiveBytes := enduranceTreeBytes(t, root)
	loaded, err := store.Load(meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantRecords := turns * 3 // user_message + assistant_delta + turn_completed
	if len(loaded.Records) != wantRecords {
		t.Fatalf("persisted records = %d, want %d", len(loaded.Records), wantRecords)
	}
	if len(loaded.Messages) != turns*2 {
		t.Fatalf("replayed messages = %d, want %d", len(loaded.Messages), turns*2)
	}
	if sessionBytes <= 0 || archiveBytes <= 0 {
		t.Fatalf("unexpected persistence growth: session=%d archive=%d", sessionBytes, archiveBytes)
	}
	if half > 0 && turns >= 4 {
		if sessionBytes+archiveBytes > halfBytes*4+4096 {
			t.Fatalf("persistence grew superlinearly: half=%d (session=%d archive=%d) full=%d (session=%d archive=%d)", halfBytes, halfSessionBytes, halfArchiveBytes, sessionBytes+archiveBytes, sessionBytes, archiveBytes)
		}
		if int64(finalGoroutines) > halfGoroutines+4 {
			t.Fatalf("goroutines grew across steady-state turns: half=%d final=%d", halfGoroutines, finalGoroutines)
		}
	}
	t.Logf("endurance harness: turns=%d duration=%s incremental_alloc=%d half_bytes=%d half_session=%d half_archive=%d session_bytes=%d archive_bytes=%d goroutines=%d->%d",
		turns, elapsed, after.TotalAlloc-before.TotalAlloc, halfBytes, halfSessionBytes, halfArchiveBytes, sessionBytes, archiveBytes, halfGoroutines, finalGoroutines)
}
