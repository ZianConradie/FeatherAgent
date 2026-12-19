package transport

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/goal"
)

// goalTestTimeout bounds goal lifecycle waits. Persisted goal and session
// updates can take seconds on contended native CI runners.
const goalTestTimeout = 20 * time.Second

type transportGoalProvider struct {
	text    string
	entered chan struct{}
	release chan struct{}
	calls   atomic.Int32
}

func (p *transportGoalProvider) Stream(ctx context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out := make(chan agent.StreamEvent, 2)
	errs := make(chan error, 1)
	go func() {
		defer close(out)
		defer close(errs)
		p.calls.Add(1)
		if p.entered != nil {
			select {
			case p.entered <- struct{}{}:
			default:
			}
		}
		if p.release != nil {
			select {
			case <-p.release:
			case <-ctx.Done():
				errs <- ctx.Err()
				return
			}
		}
		if p.text != "" {
			out <- agent.StreamEvent{TextDelta: p.text}
			out <- agent.StreamEvent{Finish: true}
		}
	}()
	return out, errs
}

func awaitNetworkGoalAction(t *testing.T, sub *client.Subscription, action string) client.GoalUpdate {
	t.Helper()
	deadline := time.After(goalTestTimeout)
	for {
		select {
		case ev, ok := <-sub.Events:
			if !ok {
				t.Fatalf("subscription closed while waiting for goal %s", action)
			}
			if ev.Goal != nil && ev.Goal.Action == action {
				return *ev.Goal
			}
		case <-deadline:
			t.Fatalf("goal did not reach %s", action)
		}
	}
}

func awaitNetworkAgentDone(t *testing.T, sub *client.Subscription) {
	t.Helper()
	deadline := time.After(goalTestTimeout)
	for {
		select {
		case ev, ok := <-sub.Events:
			if !ok {
				t.Fatal("subscription closed while waiting for turn completion")
			}
			if ev.Event.Type == "agent.completed" || ev.Event.Type == "agent.failed" || ev.Event.Type == "agent.cancelled" {
				return
			}
		case <-deadline:
			t.Fatal("turn did not finish")
		}
	}
}

func awaitReconnectedGoalCompleted(t *testing.T, sub *client.Subscription) client.GoalUpdate {
	t.Helper()
	if sub.Snapshot.Goal != nil && string(sub.Snapshot.Goal.Status) == "completed" {
		return client.GoalUpdate{Action: "completed", Goal: *sub.Snapshot.Goal}
	}
	return awaitNetworkGoalAction(t, sub, "completed")
}

func awaitNetworkHistoryText(t *testing.T, n *NetworkClient, id, want string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), goalTestTimeout)
	defer cancel()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		records, err := n.History(ctx, id)
		if err == nil {
			for _, record := range records {
				if strings.Contains(record.Content, want) {
					return
				}
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("history did not persist %q", want)
		case <-tick.C:
		}
	}
}

func TestNetworkGoalMultipleClientsStatusAndSessionIsolation(t *testing.T) {
	_, n, g, id, _ := fixture(t)
	rt, err := g.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	rt.Agent.Provider = &transportGoalProvider{text: "network goal report"}
	rt.Agent.JudgeProvider = &transportGoalProvider{text: `{"completed":true,"feedback":"remote accepted"}`}
	rt.Agent.JudgeModel = "judge-model"
	rt.Agent.JudgeTimeout = 2 * time.Second
	peer := NewNetworkClient(n.BaseURL, n.Token)
	a, err := n.Subscribe(context.Background(), id, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := peer.Subscribe(context.Background(), id, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := n.StartGoal(context.Background(), id, "Remote objective"); err != nil {
		t.Fatal(err)
	}
	updateA := awaitNetworkGoalAction(t, a, "completed")
	updateB := awaitNetworkGoalAction(t, b, "completed")
	if updateA.Goal.ID == "" || updateA.Goal.ID != updateB.Goal.ID {
		t.Fatalf("goal ids differ: %+v %+v", updateA.Goal, updateB.Goal)
	}
	if updateA.Goal.Objective != "Remote objective" || updateA.Goal.Status != goal.StatusCompleted || updateA.Goal.Rounds != 1 {
		t.Fatalf("goal event = %+v", updateA.Goal)
	}
	if updateA.Verdict == nil || !updateA.Verdict.Completed || updateA.Verdict.Feedback != "remote accepted" {
		t.Fatalf("goal verdict update = %+v", updateA)
	}
	statusA, err := n.GoalStatus(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	statusB, err := peer.GoalStatus(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if statusA == nil || statusB == nil || statusA.ID != statusB.ID || statusA.Status != statusB.Status || statusA.Objective != statusB.Objective || statusA.Rounds != statusB.Rounds {
		t.Fatalf("clients disagree: %+v vs %+v", statusA, statusB)
	}
	other, err := peer.Create(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	otherSub, err := peer.Subscribe(context.Background(), other.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer otherSub.Close()
	if otherSub.Snapshot.Goal != nil {
		t.Fatalf("other session inherited goal: %+v", otherSub.Snapshot.Goal)
	}
	otherStatus, err := n.GoalStatus(context.Background(), other.ID)
	if err != nil {
		t.Fatal(err)
	}
	if otherStatus != nil {
		t.Fatalf("other session goal status = %+v", otherStatus)
	}
	select {
	case ev := <-otherSub.Events:
		t.Fatalf("other session observed goal event: %+v", ev)
	default:
	}
}

func TestNetworkGoalStopDisablesJudgingWithoutCancellingTurn(t *testing.T) {
	_, n, g, id, _ := fixture(t)
	rt, err := g.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	rt.Agent.Provider = &transportGoalProvider{text: "active network report", entered: started, release: release}
	judge := &transportGoalProvider{text: `{"completed":true,"feedback":"should not be called"}`}
	rt.Agent.JudgeProvider = judge
	rt.Agent.JudgeModel = "judge-model"
	rt.Agent.JudgeTimeout = 2 * time.Second
	peer := NewNetworkClient(n.BaseURL, n.Token)
	a, err := n.Subscribe(context.Background(), id, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := peer.Subscribe(context.Background(), id, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := n.StartGoal(context.Background(), id, "Stop across clients"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(goalTestTimeout):
		t.Fatal("goal turn did not start")
	}
	if status, err := n.GoalStatus(context.Background(), id); err != nil || status == nil || status.Status != goal.StatusActive {
		t.Fatalf("active status via first client = %+v, %v", status, err)
	}
	if status, err := peer.GoalStatus(context.Background(), id); err != nil || status == nil || status.Status != goal.StatusActive {
		t.Fatalf("active status via peer = %+v, %v", status, err)
	}
	if err := peer.StopGoal(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	awaitNetworkGoalAction(t, a, "stopped")
	awaitNetworkGoalAction(t, b, "stopped")
	status, err := n.GoalStatus(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if status == nil || status.Status != goal.StatusStopped {
		t.Fatalf("status after stop = %+v", status)
	}
	close(release)
	awaitNetworkAgentDone(t, a)
	awaitNetworkHistoryText(t, n, id, "active network report")
	if got := judge.calls.Load(); got != 0 {
		t.Fatalf("judge called %d times after remote stop", got)
	}
}

func TestNetworkGoalDisconnectReconnectRestoresStateAndHistory(t *testing.T) {
	_, n, g, id, _ := fixture(t)
	rt, err := g.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	rt.Agent.Provider = &transportGoalProvider{text: "reconnected report", entered: started, release: release}
	rt.Agent.JudgeProvider = &transportGoalProvider{text: `{"completed":true,"feedback":"continued while detached"}`}
	rt.Agent.JudgeModel = "judge-model"
	rt.Agent.JudgeTimeout = 2 * time.Second
	if err := n.StartGoal(context.Background(), id, "Survive disconnect"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(goalTestTimeout):
		t.Fatal("goal turn did not start")
	}
	sub, err := n.Subscribe(context.Background(), id, 0)
	if err != nil {
		t.Fatal(err)
	}
	if sub.Snapshot.Goal == nil || string(sub.Snapshot.Goal.Status) != "active" {
		t.Fatalf("active snapshot goal = %+v", sub.Snapshot.Goal)
	}
	goalID := sub.Snapshot.Goal.ID
	sub.Close()
	close(release)
	reconnected, err := n.Subscribe(context.Background(), id, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer reconnected.Close()
	update := awaitReconnectedGoalCompleted(t, reconnected)
	if update.Goal.ID != goalID || update.Goal.Status != goal.StatusCompleted || update.Goal.Rounds != 1 || len(update.Goal.Judging) != 1 || update.Goal.Judging[0].Verdict == nil || !update.Goal.Judging[0].Verdict.Completed {
		t.Fatalf("reconnected goal = %+v", update)
	}
	status, err := n.GoalStatus(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if status == nil || status.ID != goalID || status.Status != goal.StatusCompleted || status.Rounds != 1 {
		t.Fatalf("reconnected status = %+v", status)
	}
	records, err := n.History(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	sawReport, sawVerdict := false, false
	for _, record := range records {
		switch record.Type {
		case "assistant_delta":
			if strings.Contains(record.Content, "reconnected report") {
				sawReport = true
			}
		case "goal_verdict":
			var payload struct {
				GoalID  string `json:"goal_id"`
				Round   int    `json:"round"`
				Report  string `json:"report"`
				Verdict *struct {
					Completed bool   `json:"completed"`
					Feedback  string `json:"feedback"`
				} `json:"verdict"`
				Accepted bool `json:"accepted"`
			}
			if err := json.Unmarshal([]byte(record.Content), &payload); err != nil {
				t.Fatalf("goal verdict history record: %v", err)
			}
			if payload.GoalID != goalID || payload.Round != 1 || payload.Report != "reconnected report" || payload.Verdict == nil || !payload.Verdict.Completed || !payload.Accepted {
				t.Fatalf("goal verdict history payload = %+v", payload)
			}
			sawVerdict = true
		}
	}
	if !sawReport || !sawVerdict {
		t.Fatalf("reconnected history missing report=%v verdict=%v: %+v", sawReport, sawVerdict, records)
	}
}

func TestNetworkGoalRejectsWrongTokenAndUnknownSession(t *testing.T) {
	_, n, _, id, httpSrv := fixture(t)
	post := func(token, body string) int {
		t.Helper()
		req, err := http.NewRequest("POST", httpSrv.URL+"/v1/rpc", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}
	for _, body := range []string{
		`{"version":"v1","id":"1","op":"goal_start","session":"` + id + `","input":"objective"}`,
		`{"version":"v1","id":"2","op":"goal_status","session":"` + id + `"}`,
		`{"version":"v1","id":"3","op":"goal_stop","session":"` + id + `"}`,
	} {
		if status := post("wrong-token", body); status != http.StatusUnauthorized {
			t.Fatalf("goal RPC with wrong token returned %d", status)
		}
	}
	bad := NewNetworkClient(n.BaseURL, "wrong-token")
	if err := bad.StartGoal(context.Background(), id, "objective"); err == nil {
		t.Fatal("wrong token started a goal")
	}
	if _, err := bad.GoalStatus(context.Background(), id); err == nil {
		t.Fatal("wrong token read goal status")
	}
	if err := bad.StopGoal(context.Background(), id); err == nil {
		t.Fatal("wrong token stopped a goal")
	}
	missing := "missing-session"
	if err := n.StartGoal(context.Background(), missing, "objective"); err == nil {
		t.Fatal("goal started in missing session")
	}
	if _, err := n.GoalStatus(context.Background(), missing); err == nil {
		t.Fatal("goal status succeeded for missing session")
	}
	if err := n.StopGoal(context.Background(), missing); err == nil {
		t.Fatal("goal stop succeeded for missing session")
	}
}
