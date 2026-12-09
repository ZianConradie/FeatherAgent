package permissions

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestBrokerCancelledApprovalCannotAuthorize(t *testing.T) {
	broker := NewBroker()
	ctx, cancel := context.WithCancel(context.Background())
	type result struct {
		allowed bool
		err     error
	}
	results := make(chan result, 1)
	go func() {
		allowed, err := broker.Approve(ctx, ApprovalInfo{ToolName: "load_tool"})
		results <- result{allowed: allowed, err: err}
	}()

	var approval *Approval
	select {
	case approval = <-broker.Requests():
	case <-time.After(2 * time.Second):
		t.Fatal("approval request was not delivered")
	}
	cancel()
	// The answer races with cancellation; cancellation must win.
	approval.Respond(true)

	select {
	case got := <-results:
		if got.allowed || !errors.Is(got.err, context.Canceled) {
			t.Fatalf("cancelled approval result = %+v, want denied with context canceled", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Approve did not return after cancellation")
	}
}
