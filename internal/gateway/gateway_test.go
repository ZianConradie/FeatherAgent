package gateway

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/usage"
)

func testGateway(t *testing.T) (*Gateway, string) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "project")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "config"))
	g, err := New(Options{Store: sessions.NewStore(filepath.Join(root, "sessions")), UsageStore: usage.NewStore(filepath.Join(root, "usage.jsonl"))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = g.Shutdown() })
	return g, dir
}
func await(t *testing.T, h Handle) agent.Result {
	t.Helper()
	for range h.Events {
	}
	select {
	case r := <-h.Result:
		return r
	case <-time.After(3 * time.Second):
		t.Fatal("turn timed out")
		return agent.Result{}
	}
}
func TestConcurrentSessionsAndSameProjectIsolation(t *testing.T) {
	g, dir := testGateway(t)
	a, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if a.Session.ID == b.Session.ID {
		t.Fatal("session ids not independent")
	}
	ha, err := g.Start(context.Background(), a.Session.ID, "alpha", nil)
	if err != nil {
		t.Fatal(err)
	}
	hb, err := g.Start(context.Background(), b.Session.ID, "beta", nil)
	if err != nil {
		t.Fatal(err)
	}
	if await(t, ha).Err != nil || await(t, hb).Err != nil {
		t.Fatal("independent mock turns failed")
	}
	sa, _ := g.store.Load(a.Session.ID)
	sb, _ := g.store.Load(b.Session.ID)
	if len(sa.Messages) == 0 || len(sb.Messages) == 0 || sa.Messages[0].Content == sb.Messages[0].Content {
		t.Fatal("session histories were not isolated")
	}
}
func TestCompetingTurnRejected(t *testing.T) {
	g, dir := testGateway(t)
	sess, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	hold := make(chan string)
	first, err := g.Start(context.Background(), sess.Session.ID, "first", hold)
	if err != nil {
		t.Fatal(err)
	}
	_, err = g.Start(context.Background(), sess.Session.ID, "second", nil)
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("second turn error = %v", err)
	}
	if err := g.Cancel(sess.Session.ID); err != nil {
		t.Fatal(err)
	}
	_ = await(t, first)
}
func TestCancelOneSessionDoesNotCancelAnother(t *testing.T) {
	g, dir := testGateway(t)
	a, _ := g.Create(context.Background(), dir)
	b, _ := g.Create(context.Background(), dir)
	block := make(chan string)
	ha, err := g.Start(context.Background(), a.Session.ID, "blocked", block)
	if err != nil {
		t.Fatal(err)
	}
	hb, err := g.Start(context.Background(), b.Session.ID, "unrelated", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Cancel(a.Session.ID); err != nil {
		t.Fatal(err)
	}
	ra := await(t, ha)
	rb := await(t, hb)
	if ra.Err == nil {
		t.Fatal("cancelled session completed successfully")
	}
	if rb.Err != nil {
		t.Fatalf("other session was cancelled: %v", rb.Err)
	}
}
func TestPersistenceAppendConcurrentRecords(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "project")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	store := sessions.NewStore(filepath.Join(root, "sessions"))
	meta, err := store.Create(dir)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := store.Append(meta.ID, sessions.Record{Type: "parallel", Content: "record"}); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	session, err := store.Load(meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(session.Records) != 24 {
		t.Fatalf("records=%d want 24", len(session.Records))
	}
}
func TestShutdownCancelsAndIsIdempotent(t *testing.T) {
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	block := make(chan string)
	h, err := g.Start(context.Background(), s.Session.ID, "hold", block)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if r := await(t, h); r.Err == nil {
		t.Fatal("shutdown did not cancel active turn")
	}
	if err := g.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Create(context.Background(), dir); !errors.Is(err, ErrClosed) {
		t.Fatalf("create after shutdown: %v", err)
	}
}
func TestConstructionRejectsCancellationBeforeSideEffects(t *testing.T) {
	g, dir := testGateway(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := g.Create(ctx, dir); !errors.Is(err, context.Canceled) {
		t.Fatalf("error=%v", err)
	}
}

func TestSessionWorkingDirectoriesDoNotChangeProcessCWD(t *testing.T) {
	g, dir := testGateway(t)
	before, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Create(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	after, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if before != after {
		t.Fatalf("working directory changed: %q -> %q", before, after)
	}
}

func TestTurnCompletesWithoutConnectedClient(t *testing.T) {
	g, dir := testGateway(t)
	s, err := g.Create(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	h, err := g.Start(context.Background(), s.Session.ID, "no consumer", nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-h.Result:
		if r.Err != nil {
			t.Fatal(r.Err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("turn blocked without client event consumer")
	}
	snap, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer snap.Close()
	if snap.Snapshot.Sequence == 0 {
		t.Fatal("gateway did not own events")
	}
	if len(snap.Snapshot.Messages) == 0 {
		t.Fatal("authoritative state missing messages")
	}
}
func TestMultipleSubscribersReceiveSameOrderedEvents(t *testing.T) {
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	a, _ := g.Subscribe(s.Session.ID, 0)
	defer a.Close()
	b, _ := g.Subscribe(s.Session.ID, 0)
	defer b.Close()
	h, err := g.Start(context.Background(), s.Session.ID, "fanout", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = await(t, h)
	var aa, bb []Event
	for len(a.Events) > 0 {
		aa = append(aa, <-a.Events)
	}
	for len(b.Events) > 0 {
		bb = append(bb, <-b.Events)
	}
	if len(aa) == 0 || len(aa) != len(bb) {
		t.Fatalf("subscriber event counts %d and %d", len(aa), len(bb))
	}
	for i := range aa {
		if aa[i].Sequence != bb[i].Sequence || aa[i].Sequence != uint64(i+1) || aa[i].SessionID != s.Session.ID || aa[i].TurnID == "" {
			t.Fatalf("event mismatch at %d: %#v %#v", i, aa[i], bb[i])
		}
	}
}
func TestSlowSubscriberIsEvictedAndAgentContinues(t *testing.T) {
	g, dir := testGateway(t)
	g.subscriberBuffer = 1
	s, _ := g.Create(context.Background(), dir)
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	h, err := g.Start(context.Background(), s.Session.ID, "slow", nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-h.Result:
		if r.Err != nil {
			t.Fatal(r.Err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("slow subscriber blocked turn")
	}
	if _, ok := <-sub.Events; !ok {
		t.Fatal("expected buffered event before disconnect")
	}
	if _, ok := <-sub.Events; ok {
		t.Fatal("slow subscriber should have been disconnected")
	}
	sub.Close()
}
func TestReplaySnapshotAndGapRecovery(t *testing.T) {
	g, dir := testGateway(t)
	g.replayLimit = 12
	s, _ := g.Create(context.Background(), dir)
	h, err := g.Start(context.Background(), s.Session.ID, "first", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = await(t, h)
	first, err := g.Subscribe(s.Session.ID, 6)
	if err != nil {
		t.Fatal(err)
	}
	if first.RecoveryRequired || len(first.Replay) == 0 {
		t.Fatalf("expected available replay: %#v", first)
	}
	cursor := first.Snapshot.Sequence
	first.Close()
	h, err = g.Start(context.Background(), s.Session.ID, "second", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = await(t, h)
	sub, err := g.Subscribe(s.Session.ID, cursor)
	if err != nil {
		t.Fatal(err)
	}
	if len(sub.Replay) == 0 || sub.Replay[0].Sequence != cursor+1 {
		t.Fatalf("replay cursor mismatch: %#v", sub.Replay)
	}
	sub.Close()
	h, err = g.Start(context.Background(), s.Session.ID, "third", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = await(t, h)
	recovery, err := g.Subscribe(s.Session.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer recovery.Close()
	if !recovery.RecoveryRequired || recovery.Snapshot.Sequence == 0 || len(recovery.Replay) != 0 {
		t.Fatalf("expected snapshot recovery, got %#v", recovery)
	}
}
func TestSubscriptionCloseAndShutdownAreSafe(t *testing.T) {
	g, dir := testGateway(t)
	s, _ := g.Create(context.Background(), dir)
	sub, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { sub.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("subscription close blocked")
	}
	sub2, err := g.Subscribe(s.Session.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Shutdown(); err != nil {
		t.Fatal(err)
	}
	select {
	case _, ok := <-sub2.Events:
		if ok {
			t.Fatal("subscriber channel remained open after shutdown")
		}
	case <-time.After(time.Second):
		t.Fatal("shutdown did not clean subscription")
	}
	sub2.Close()
}
