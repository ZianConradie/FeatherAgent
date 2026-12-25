package permissions

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
)

type stubClassifier struct {
	safe  bool
	err   error
	calls int
}

func (c *stubClassifier) Safe(context.Context, agent.PermissionRequest) (bool, error) {
	c.calls++
	return c.safe, c.err
}

type stubPrompter struct {
	allow bool
	err   error
	calls int
	info  ApprovalInfo
}

func (p *stubPrompter) Approve(_ context.Context, info ApprovalInfo) (bool, error) {
	p.calls++
	p.info = info
	return p.allow, p.err
}

func request(tool, arguments string) agent.PermissionRequest {
	return agent.PermissionRequest{ToolName: tool, Arguments: json.RawMessage(arguments)}
}

func authorize(t *testing.T, manager *Manager, req agent.PermissionRequest) agent.PermissionDecision {
	t.Helper()
	decision, err := manager.Authorize(context.Background(), req)
	if err != nil {
		t.Fatalf("Authorize returned error: %v", err)
	}
	return decision
}

func TestBypassAllowsSideEffects(t *testing.T) {
	manager := New(ModeBypass)
	for _, req := range []agent.PermissionRequest{
		request("write_file", `{"path":"a","content":"b"}`),
		request("computer_use", `{"action":"click","x":10,"y":10}`),
		request("computer_use", `{"action":"screenshot"}`),
		request("terminal", `{"command":"rm -rf build"}`),
		request("unknown_tool", `{}`),
	} {
		if decision := authorize(t, manager, req); !decision.Allowed {
			t.Fatalf("bypass denied %s: %s", req.ToolName, decision.Reason)
		}
	}
}

func TestPlanModeAllowsReadsAndBlocksSideEffects(t *testing.T) {
	manager := New(ModePlan)

	allowed := []agent.PermissionRequest{
		request("read_file", `{"path":"README.md"}`),
		request("computer_use", `{"action":"displays"}`),
		request("session_search", `{"query":"needle","scope":"current"}`),
		request("process", `{"action":"list"}`),
		request("process", `{"action":"log","process_id":"p-1"}`),
		request("web_search", `{"query":"public docs"}`),
		request("web_extract", `{"url":"https://example.com"}`),
		request("web_fetch", `{"url":"https://example.com"}`),
		request("web_crawl", `{"action":"run","url":"https://example.com"}`),
		request("web_browse", `{"url":"https://example.com","actions":[{"type":"scroll"},{"type":"wait","value":"1s"}]}`),
		request("web_recall", `{"action":"search","query":"cached docs"}`),
		request("web_recall", `{"action":"recall","document_id":"d","revision":"r"}`),
		request("web_recall", `{"action":"revisions","document_id":"d"}`),
		request("web_recall", `{"action":"diff","document_id":"d","from":"a","to":"b"}`),
		request("web_recall", `{"action":"stats"}`),
		request("web_capabilities", `{}`),
		request("memory", `{"action":"read"}`),
		request("skill", `{"action":"read","name":"review"}`),
		request("todo", `{}`),
		request("ask_user", `{"questions":[{"question":"Continue?"}]}`),
	}
	for _, req := range allowed {
		if decision := authorize(t, manager, req); !decision.Allowed {
			t.Fatalf("plan denied read-only %s %s: %s", req.ToolName, req.Arguments, decision.Reason)
		}
	}

	denied := []agent.PermissionRequest{
		// Plan-mode terminal execution stays disabled until sandbox Unix
		// socket isolation is hardened; this includes harmless commands.
		request("terminal", `{"command":"ls -la"}`),
		request("terminal", `{"command":"git status --short"}`),
		request("write_file", `{"path":"a","content":"b"}`),
		request("edit_file", `{"path":"a","old_string":"x","new_string":"y"}`),
		request("process", `{"action":"kill","process_id":"p-1"}`),
		request("web_browse", `{"session":"s","actions":[{"type":"click","ref":"e1"}]}`),
		request("web_browse", `{"session":"s","actions":[{"type":"type","ref":"e2","value":"text"}]}`),
		request("web_browse", `{"session":"s","actions":[{"type":"select","ref":"e3","value":"v"}]}`),
		request("web_browse", `{"session":"s","actions":[{"type":"download"}]}`),
		request("web_recall", `{"action":"clear"}`),
		request("web_recall", `{"action":"unknown"}`),
		request("memory", `{"action":"write","content":"change"}`),
		request("memory", `{"action":"append","content":"change"}`),
		request("todo", `{"todos":[{"content":"change","status":"pending"}]}`),
		request("skill", `{"action":"create","name":"new-skill","content":"content"}`),
		request("skill", `{"action":"update","name":"review","content":"content"}`),
		request("skill", `{"action":"delete","name":"review"}`),
		// Shell composition and indirect access must not reach the shell.
		request("terminal", `{"command":"ls; touch escaped"}`),
		request("terminal", `{"command":"cat file > copy"}`),
		request("terminal", `{"command":"echo $(rm file)"}`),
		request("terminal", `{"command":"sh -c 'rm file'"}`),
		request("terminal", `{"command":"/bin/rm file"}`),
		request("terminal", `{"command":"find . -delete"}`),
		request("terminal", `{"command":"git branch new-branch"}`),
		request("terminal", `{"command":"git diff --output=leak.patch"}`),
		request("terminal", `{"command":"git log --ext-diff"}`),
		request("terminal", `{"command":"env FOO=bar"}`),
		request("unknown_tool", `{}`),
	}
	for _, req := range denied {
		if decision := authorize(t, manager, req); decision.Allowed {
			t.Fatalf("plan allowed side-effecting %s %s", req.ToolName, req.Arguments)
		}
	}
}

func TestPersistentComputerUseAuthorizationDoesNotBypassPermissionModes(t *testing.T) {
	manager := New(ModePlan)
	for _, args := range []string{`{"action":"authorization","authorization":"status"}`, `{"action":"authorization","authorization":"revoke"}`} {
		if decision := authorize(t, manager, request("computer_use", args)); !decision.Allowed {
			t.Fatalf("read/revoke authorization action denied in plan mode: %+v", decision)
		}
	}
	if decision := authorize(t, manager, request("computer_use", `{"action":"authorization","authorization":"grant"}`)); decision.Allowed {
		t.Fatal("persistent authorization grant bypassed the configured permission mode")
	}
}

func TestWebToolClassificationUsesDeterministicSafetyRules(t *testing.T) {
	// Malformed JSON is deterministically rejected rather than treated as
	// read-only or deferred.
	safe, _, known := Evaluate(request("web_browse", `{`))
	if safe || !known {
		t.Fatalf("malformed web_browse classification = safe=%v known=%v", safe, known)
	}
	safe, _, known = Evaluate(request("web_recall", `{`))
	if safe || !known {
		t.Fatalf("malformed web_recall classification = safe=%v known=%v", safe, known)
	}
	// State-changing actions stay deterministic side effects even though the
	// tool sets FeatherBrowser's Authorized flag only after this gate approves.
	for _, req := range []agent.PermissionRequest{
		request("web_browse", `{"actions":[{"type":"click","ref":"e"}]}`),
		request("web_browse", `{"actions":[{"type":"type","ref":"e","value":"x"}]}`),
		request("web_browse", `{"actions":[{"type":"select","ref":"e","value":"x"}]}`),
		request("web_recall", `{"action":"clear"}`),
	} {
		if safe, _, known := Evaluate(req); safe || !known {
			t.Fatalf("side effect %s %s classified safe=%v known=%v", req.ToolName, req.Arguments, safe, known)
		}
	}
}

func TestForkInheritsLiveRestrictionsAndCannotElevate(t *testing.T) {
	parent := New(ModeManual)
	child := parent.Fork()
	if err := child.SetMode(ModeAuto); !errors.Is(err, ErrCannotElevate) {
		t.Fatalf("forked manager elevated its mode: %v", err)
	}
	prompter := &stubPrompter{allow: true}
	child.SetPrompter(prompter)
	if decision := authorize(t, child, request("write_file", `{"path":"a","content":"b"}`)); !decision.Allowed || prompter.calls != 1 {
		t.Fatalf("forked approval did not use its own broker: allowed=%v calls=%d", decision.Allowed, prompter.calls)
	}
	if err := parent.SetMode(ModePlan); err != nil {
		t.Fatal(err)
	}
	if decision := authorize(t, child, request("write_file", `{"path":"a","content":"b"}`)); decision.Allowed {
		t.Fatal("parent restriction did not propagate to the active child")
	}
	if decision := authorize(t, child, request("read_file", `{"path":"README.md"}`)); !decision.Allowed {
		t.Fatalf("inherited plan mode denied a read: %s", decision.Reason)
	}
}

func TestPlanModeTerminalDisabledUntilSandboxHardened(t *testing.T) {
	manager := New(ModePlan)
	decision := authorize(t, manager, request("terminal", `{"command":"cat README.md"}`))
	if decision.Allowed || !strings.Contains(decision.Reason, "Unix socket") {
		t.Fatalf("terminal decision = %+v", decision)
	}
	if decision := authorize(t, manager, request("read_file", `{"path":"README.md"}`)); !decision.Allowed {
		t.Fatal("native read-only tools must remain available in plan mode")
	}
}

func TestManualModeRequiresApproval(t *testing.T) {
	manager := New(ModeManual)
	manager.SetPrompter(&stubPrompter{allow: true})
	manager.SetClassifier(&stubClassifier{safe: true})
	if decision := authorize(t, manager, request("read_file", `{"path":"a"}`)); !decision.Allowed {
		t.Fatalf("manual approved request was denied: %s", decision.Reason)
	}

	denying := &stubPrompter{allow: false}
	manager.SetPrompter(denying)
	if decision := authorize(t, manager, request("write_file", `{"path":"a"}`)); decision.Allowed {
		t.Fatal("manual mode allowed a denied request")
	}
	if denying.calls != 1 {
		t.Fatalf("manual prompter calls = %d, want 1", denying.calls)
	}

	// No approval surface must fail closed rather than proceeding.
	manager.SetPrompter(nil)
	if decision := authorize(t, manager, request("read_file", `{"path":"a"}`)); decision.Allowed {
		t.Fatal("manual mode without a prompter allowed the call")
	}
}

func TestEmergencyComputerUseStopNeedsNoApproval(t *testing.T) {
	for _, mode := range []Mode{ModeManual, ModeAuto, ModePlan} {
		manager := New(mode)
		decision, err := manager.Authorize(context.Background(), request("computer_use", `{"action":"stop"}`))
		if err != nil || !decision.Allowed {
			t.Fatalf("mode %s emergency stop decision=%+v err=%v", mode, decision, err)
		}
	}
	manager := New(ModeManual)
	decision, err := manager.Authorize(context.Background(), request("computer_use", `{"action":"click","x":4,"y":5}`))
	if err != nil || decision.Allowed {
		t.Fatalf("desktop action without approval decision=%+v err=%v", decision, err)
	}
}

func TestAutoModeUsesDeterministicChecksThenClassifier(t *testing.T) {
	manager := New(ModeAuto)
	classifier := &stubClassifier{safe: true}
	manager.SetClassifier(classifier)

	// Deterministic read-only operations need no model call.
	if decision := authorize(t, manager, request("read_file", `{"path":"a"}`)); !decision.Allowed {
		t.Fatalf("auto denied read-only call: %s", decision.Reason)
	}
	if classifier.calls != 0 {
		t.Fatalf("classifier called for a deterministic read: %d", classifier.calls)
	}

	prompter := &stubPrompter{allow: false}
	manager.SetPrompter(prompter)
	// Deterministic side effects go to the human, not the classifier.
	if decision := authorize(t, manager, request("write_file", `{"path":"a"}`)); decision.Allowed {
		t.Fatal("auto allowed a deterministic side effect without approval")
	}
	if classifier.calls != 0 || prompter.calls != 1 {
		t.Fatalf("auto routing: classifier=%d prompter=%d", classifier.calls, prompter.calls)
	}
	if decision := authorize(t, manager, request("computer_use", `{"action":"screenshot"}`)); decision.Allowed {
		t.Fatal("auto mode captured a screenshot without explicit approval")
	}
	if classifier.calls != 0 || prompter.calls != 2 {
		t.Fatalf("screenshot approval routing: classifier=%d prompter=%d", classifier.calls, prompter.calls)
	}

	// Unknown operations consult the classifier.
	if decision := authorize(t, manager, request("mystery", `{}`)); !decision.Allowed {
		t.Fatalf("classifier-approved operation was denied: %s", decision.Reason)
	}
	if classifier.calls != 1 {
		t.Fatalf("classifier calls = %d, want 1", classifier.calls)
	}
}

func TestAutoModeFailsClosedWhenClassificationFails(t *testing.T) {
	manager := New(ModeAuto)
	manager.SetClassifier(&stubClassifier{err: errors.New("model unavailable")})
	prompter := &stubPrompter{allow: false}
	manager.SetPrompter(prompter)

	decision := authorize(t, manager, request("mystery", `{}`))
	if decision.Allowed {
		t.Fatal("classification failure allowed the operation")
	}
	if prompter.calls != 1 {
		t.Fatalf("classification failure did not ask the user: %d", prompter.calls)
	}

	// With no human available, a failed classification is a denial.
	manager.SetPrompter(nil)
	if decision := authorize(t, manager, request("mystery", `{}`)); decision.Allowed {
		t.Fatal("classification failure without a prompter was allowed")
	}
}

func TestAutoModeWithoutClassifierAsksHuman(t *testing.T) {
	manager := New(ModeAuto)
	prompter := &stubPrompter{allow: true}
	manager.SetPrompter(prompter)
	if decision := authorize(t, manager, request("mystery", `{}`)); !decision.Allowed {
		t.Fatalf("human approval was ignored: %s", decision.Reason)
	}
	if prompter.calls != 1 {
		t.Fatalf("prompter calls = %d, want 1", prompter.calls)
	}
}

func TestInheritedManagerCannotElevate(t *testing.T) {
	parent := New(ModePlan)
	child := parent.Inherit()
	if child.Mode() != ModePlan {
		t.Fatalf("child mode = %s, want plan", child.Mode())
	}
	if err := child.SetMode(ModeBypass); !errors.Is(err, ErrCannotElevate) {
		t.Fatalf("child SetMode error = %v, want ErrCannotElevate", err)
	}
	if decision := authorize(t, child, request("write_file", `{"path":"a"}`)); decision.Allowed {
		t.Fatal("child exceeded its parent's plan permissions")
	}
	parent.SetMode(ModeBypass)
	if decision := authorize(t, child, request("write_file", `{"path":"a"}`)); !decision.Allowed {
		t.Fatal("child did not follow the parent's new mode")
	}
}

func TestParseMode(t *testing.T) {
	for _, want := range []Mode{ModePlan, ModeManual, ModeAuto, ModeBypass} {
		got, err := ParseMode(string(want))
		if err != nil || got != want {
			t.Fatalf("ParseMode(%q) = %q, %v", want, got, err)
		}
	}
	if _, err := ParseMode("yolo"); err == nil {
		t.Fatal("ParseMode accepted an unknown mode")
	}
}

func TestBrokerApprovalRoundTripAndCancellation(t *testing.T) {
	broker := NewBroker()
	decided := make(chan bool, 1)
	go func() {
		allowed, _ := broker.Approve(context.Background(), ApprovalInfo{ToolName: "terminal"})
		decided <- allowed
	}()
	approval := <-broker.Requests()
	if approval.Info.ToolName != "terminal" {
		t.Fatalf("approval info = %+v", approval.Info)
	}
	approval.Respond(true)
	if allowed := <-decided; !allowed {
		t.Fatal("broker did not return the approval")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if allowed, err := broker.Approve(ctx, ApprovalInfo{ToolName: "terminal"}); allowed || err == nil {
		t.Fatalf("cancelled approval = %v, %v", allowed, err)
	}
}
