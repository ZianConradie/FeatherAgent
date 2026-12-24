package transport

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/sessions"
)

// oversizedSnapshotAPI wraps a gateway adapter whose Subscribe returns a
// snapshot exceeding the WebSocket message limit, exercising the
// snapshot_too_large handshake. The concrete *client.GatewayAdapter is embedded
// (not the interface) so the paged-history method set is preserved: Go only
// promotes the methods declared on an embedded interface, not the dynamic
// value's full method set.
type oversizedSnapshotAPI struct {
	*client.GatewayAdapter
}

func (a *oversizedSnapshotAPI) Subscribe(ctx context.Context, id string, after uint64) (*client.Subscription, error) {
	sub, err := a.GatewayAdapter.Subscribe(ctx, id, after)
	if err != nil {
		return nil, err
	}
	// Inflate the snapshot messages beyond the frame limit. The server must
	// detect this before writing and respond with a structured error.
	big := strings.Repeat("x", MaxWebSocketMessageBytes)
	sub.Snapshot.Messages = append(sub.Snapshot.Messages, client.Message{Role: "assistant", Content: big})
	return sub, nil
}

// giantProvider emits an oversized transient activity event followed by
// a persistable response, isolating transport recovery from storage limits.
type giantProvider struct{}

func (giantProvider) Stream(_ context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out := make(chan agent.StreamEvent, 2)
	errs := make(chan error)
	out <- agent.StreamEvent{Activity: strings.Repeat("x", MaxWebSocketMessageBytes)}
	out <- agent.StreamEvent{TextDelta: "Persisted recovery response", Finish: true}
	close(out)
	close(errs)
	return out, errs
}

// TestWebSocketOversizedSnapshotReturnsStructuredRecovery verifies the server
// reports snapshot_too_large as a structured error when the initial snapshot
// exceeds the frame limit rather than performing a partial write, and that the
// transcript remains fully retrievable through the bounded paged API — no data
// loss from the failed snapshot attempt.
func TestWebSocketOversizedSnapshotReturnsStructuredRecovery(t *testing.T) {
	_, n, g, id, _ := fixture(t)

	rt, err := g.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Store.Append(id, sessions.Record{Type: "user_message", Content: "persisted prompt"}); err != nil {
		t.Fatal(err)
	}

	wrapped := &oversizedSnapshotAPI{GatewayAdapter: client.NewGatewayAdapter(g, rt.Store)}
	srv, err := NewServer(wrapped, n.Token)
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(srv)
	defer hs.Close()

	over := NewNetworkClient(hs.URL, n.Token)
	sub, err := over.Subscribe(context.Background(), id, 0)
	if err == nil {
		sub.Close()
		t.Fatal("oversized snapshot was accepted without a structured error")
	}
	if !strings.Contains(err.Error(), "snapshot_too_large") {
		t.Fatalf("expected snapshot_too_large error, got %v", err)
	}
	// The transcript itself must remain intact and retrievable through the
	// bounded paged API: no data loss from the oversized snapshot attempt.
	page, err := over.HistoryPage(context.Background(), id, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total == 0 {
		t.Fatal("transcript lost after oversized snapshot")
	}
}

// TestWebSocketOversizedEventSetsRecoveryRequiredAndStops verifies that when a
// live event exceeds the frame limit, the server sends recovery_required, the
// client subscription terminates with RecoveryRequired set, and the client
// never reconnects on its own — a detached subscription stays detached, so an
// oversized payload cannot cause an infinite reconnection loop.
func TestWebSocketOversizedEventSetsRecoveryRequiredAndStops(t *testing.T) {
	_, n, g, id, hs := fixture(t)

	rt, err := g.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	rt.Agent.Provider = giantProvider{}

	// Count every subscription dial (session=, not the turn operation's
	// watch= dials) to prove no reconnection storm occurs.
	dials := make(chan struct{}, 64)
	inner := hs.Config.Handler
	hs.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/events" && r.URL.Query().Get("session") != "" {
			select {
			case dials <- struct{}{}:
			default:
			}
		}
		inner.ServeHTTP(w, r)
	})

	sub, err := n.Subscribe(context.Background(), id, 0)
	if err != nil {
		t.Fatal(err)
	}

	// Drain the pre-turn dial so the counter reflects only later attempts.
	select {
	case <-dials:
	case <-time.After(2 * time.Second):
		t.Fatal("initial subscription never dialed /v1/events")
	}

	// Publish a turn whose assistant delta exceeds the frame limit. The server
	// must send recovery_required and close the stream.
	if _, err := n.Start(context.Background(), id, "trigger oversized event"); err != nil {
		t.Fatal(err)
	}

	deadline := time.After(30 * time.Second)
	for {
		select {
		case ev, ok := <-sub.Events:
			if ok {
				t.Logf("event=%s text_bytes=%d sequence=%d",
					ev.Event.Type, len(ev.Event.Text), ev.Sequence)
			}
			if !ok {
				if !sub.RecoveryRequired {
					t.Fatal("stream closed without recovery_required flag")
				}
				goto closed
			}
		case <-deadline:
			t.Fatal("oversized event did not terminate the stream")
		}
	}
closed:
	<-sub.Done()
	sub.Close()

	// The subscription goroutine has exited (Done is closed) before this
	// assertion, so there can be no later reconnect from this subscription.
	select {
	case <-dials:
		t.Fatal("client reconnected after recovery_required without being asked")
	default:
	}

	// The transcript (user message + turn records) is intact and reachable
	// through bounded pages: no data loss.
	page, err := n.HistoryPage(context.Background(), id, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total == 0 {
		t.Fatal("transcript lost after oversized event")
	}
	// A fresh subscribe with the current cursor re-establishes a healthy
	// stream: bounded recovery works end to end.
	recovered, err := n.Subscribe(context.Background(), id, sub.Snapshot.Sequence)
	if err != nil {
		t.Fatal(err)
	}
	defer recovered.Close()
	if recovered.Snapshot.Session.ID != id {
		t.Fatal("recovery attached to the wrong session")
	}
}
