package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/goal"
)

func FuzzStateToClientView(f *testing.F) {
	f.Add("goal-1", "Apply minor repair")
	f.Add("goal-2", "")
	f.Fuzz(func(t *testing.T, id, objective string) {
		now := time.Now()
		goalState := goal.New(id, objective, "mock", 4, now)
		if goalState.ID != id {
			t.Fatalf("unexpected goal ID: %q", goalState.ID)
		}
		if goalState.Objective != objective {
			t.Fatalf("unexpected objective: %q", goalState.Objective)
		}
		if goalState.Effective != objective {
			t.Fatalf("unexpected effective objective: %q", goalState.Effective)
		}
		if goalState.Status != goal.StatusActive {
			t.Fatalf("unexpected status: %q", goalState.Status)
		}
		if !goalState.BlocksQueue() {
			t.Fatal("active goal should block queue")
		}
		if goalState.Terminal() {
			t.Fatal("active goal should not be terminal")
		}

		// Test amendment preserves the original objective and records the amendment.
		goalState.Amend("new objective", now)
		if !strings.Contains(goalState.Effective, objective) || !strings.Contains(goalState.Effective, "new objective") {
			t.Fatalf("amendment did not preserve original and update effective: %q", goalState.Effective)
		}
		if len(goalState.Amendments) != 1 {
			t.Fatalf("unexpected amendment count: %d", len(goalState.Amendments))
		}

		// Test terminal state
		goalState.Status = goal.StatusCompleted
		if !goalState.Terminal() {
			t.Fatal("completed goal should be terminal")
		}
		if goalState.BlocksQueue() {
			t.Fatal("completed goal should not block queue")
		}
	})
}
