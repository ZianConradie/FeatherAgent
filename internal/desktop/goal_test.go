package desktop

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/transport"
)

// goalTestTimeout bounds goal lifecycle waits. Persisted goal and session
// updates can take seconds on contended native CI runners.
const goalTestTimeout = 20 * time.Second

type desktopGoalProvider struct {
	text    string
	entered chan struct{}
	release chan struct{}
	calls   atomic.Int32
}

func (p *desktopGoalProvider) Stream(ctx context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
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

func awaitDesktopGoalAction(t *testing.T, sub *client.Subscription, action string) client.GoalUpdate {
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

func awaitDesktopAgentDone(t *testing.T, sub *client.Subscription) {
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

func TestDesktopGoalCommandsUseGatewayGoalMode(t *testing.T) {
	b, gw, done := setupBackend(t)
	defer done()
	s, err := b.NewSession(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rt, err := gw.Get(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	rt.Agent.Provider = &desktopGoalProvider{text: "draft report from main agent"}
	rt.Agent.JudgeProvider = &desktopGoalProvider{text: `{"completed":true,"feedback":"accepted by judge"}`}
	rt.Agent.JudgeModel = "judge-model"
	rt.Agent.JudgeTimeout = 2 * time.Second
	api := b.api.(*transport.NetworkClient)
	sub, err := api.Subscribe(context.Background(), s.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	// OpenSession attaches the GUI pump after the test subscriber so the
	// subscriber observes all goal lifecycle events from the start command.
	if _, err := b.OpenSession(s.ID); err != nil {
		t.Fatal(err)
	}
	if err := b.RunCommand("/goal   Build the feature  "); err != nil {
		t.Fatal(err)
	}
	awaitDesktopGoalAction(t, sub, "completed")
	status, err := b.GoalStatus()
	if err != nil {
		t.Fatal(err)
	}
	if status == nil || status.Objective != "Build the feature" || status.Status != "completed" || status.Rounds != 1 || status.JudgeModel != "judge-model" {
		t.Fatalf("goal status = %+v", status)
	}
	if len(status.Judging) != 1 || status.Judging[0].Verdict == nil || !status.Judging[0].Verdict.Completed || status.Judging[0].Verdict.Feedback != "accepted by judge" {
		t.Fatalf("goal judging = %+v", status.Judging)
	}
	// Status and stop commands are routed through the same active session.
	if err := b.RunCommand("/goal status"); err != nil {
		t.Fatal(err)
	}
	if err := b.RunCommand("  /goal   status  "); err != nil {
		t.Fatal(err)
	}
	if err := b.RunCommand("/goal stop"); err != nil {
		t.Fatal(err)
	}
}

func TestDesktopGoalStopCommandDoesNotCancelActiveTurnOrJudge(t *testing.T) {
	b, gw, done := setupBackend(t)
	defer done()
	s, err := b.NewSession(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rt, err := gw.Get(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	rt.Agent.Provider = &desktopGoalProvider{text: "finished detached", entered: started, release: release}
	judge := &desktopGoalProvider{text: `{"completed":true,"feedback":"should not run"}`}
	rt.Agent.JudgeProvider = judge
	rt.Agent.JudgeModel = "judge-model"
	rt.Agent.JudgeTimeout = 2 * time.Second
	api := b.api.(*transport.NetworkClient)
	sub, err := api.Subscribe(context.Background(), s.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if err := b.RunCommand("/goal Finish the active task"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(goalTestTimeout):
		t.Fatal("goal turn did not start")
	}
	if err := b.RunCommand("/goal stop"); err != nil {
		t.Fatal(err)
	}
	awaitDesktopGoalAction(t, sub, "stopped")
	status, err := b.GoalStatus()
	if err != nil {
		t.Fatal(err)
	}
	if status == nil || status.Status != "stopped" || !strings.Contains(status.Notice, "stopped") {
		t.Fatalf("goal status after stop = %+v", status)
	}
	close(release)
	awaitDesktopAgentDone(t, sub)
	waitHistoryText(t, b, s.ID, "finished detached")
	if got := judge.calls.Load(); got != 0 {
		t.Fatalf("judge was called %d times after stop", got)
	}
}

func TestDesktopManagedGoalSettingsPersistIndependently(t *testing.T) {
	b, _, done := setupBackend(t)
	defer done()
	project := t.TempDir()
	if err := os.MkdirAll(filepath.Join(project, ".featheragent"), 0700); err != nil {
		t.Fatal(err)
	}
	localConfig := "context:\n  window_tokens: 128000\nbudget:\n  max_tokens: 10\n"
	if err := os.WriteFile(filepath.Join(project, ".featheragent", "config.yaml"), []byte(localConfig), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := b.NewSession(project); err != nil {
		t.Fatal(err)
	}
	view, err := b.ManagedConfig(gateway.ConfigProject)
	if err != nil {
		t.Fatal(err)
	}
	if view.Layer.Goal.JudgeModel != "" || view.Layer.Goal.MaxRounds != 0 {
		t.Fatalf("goal defaults = %+v", view.Layer.Goal)
	}
	if err := b.UpdateManagedConfig(gateway.ConfigProject, config.ManagedPatch{Fields: map[string]any{"goal.judge_model": "judge-profile"}}); err != nil {
		t.Fatal(err)
	}
	view, err = b.ManagedConfig(gateway.ConfigProject)
	if err != nil {
		t.Fatal(err)
	}
	if view.Layer.Goal.JudgeModel != "judge-profile" || view.Layer.Goal.MaxRounds != 0 {
		t.Fatalf("judge-only managed goal config = %+v", view.Layer.Goal)
	}
	if err := b.UpdateManagedConfig(gateway.ConfigProject, config.ManagedPatch{Fields: map[string]any{"goal.max_rounds": 3}}); err != nil {
		t.Fatal(err)
	}
	view, err = b.ManagedConfig(gateway.ConfigProject)
	if err != nil {
		t.Fatal(err)
	}
	if view.Layer.Goal.JudgeModel != "judge-profile" || view.Layer.Goal.MaxRounds != 3 {
		t.Fatalf("rounds-only update overwrote judge model: %+v", view.Layer.Goal)
	}
	if err := b.UpdateManagedConfig(gateway.ConfigProject, config.ManagedPatch{Fields: map[string]any{"goal.max_rounds": -1}}); err == nil {
		t.Fatal("negative goal rounds were accepted")
	}
	view, err = b.ManagedConfig(gateway.ConfigProject)
	if err != nil {
		t.Fatal(err)
	}
	if view.Layer.Goal.JudgeModel != "judge-profile" || view.Layer.Goal.MaxRounds != 3 {
		t.Fatalf("invalid update changed goal config: %+v", view.Layer.Goal)
	}
	if err := b.UpdateManagedConfig(gateway.ConfigGlobal, config.ManagedPatch{Fields: map[string]any{"goal.max_rounds": 2}}); err != nil {
		t.Fatal(err)
	}
	global, err := b.ManagedConfig(gateway.ConfigGlobal)
	if err != nil {
		t.Fatal(err)
	}
	if global.Layer.Goal.MaxRounds != 2 || global.Layer.Goal.JudgeModel != "" {
		t.Fatalf("global goal config = %+v", global.Layer.Goal)
	}
	view, err = b.ManagedConfig(gateway.ConfigProject)
	if err != nil {
		t.Fatal(err)
	}
	if view.Layer.Goal.JudgeModel != "judge-profile" || view.Layer.Goal.MaxRounds != 3 {
		t.Fatalf("global update changed project goal config: %+v", view.Layer.Goal)
	}
	content, err := os.ReadFile(filepath.Join(project, ".featheragent", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "window_tokens: 128000") || !strings.Contains(string(content), "max_tokens: 10") {
		t.Fatalf("managed goal edits overwrote local config: %s", content)
	}
}
