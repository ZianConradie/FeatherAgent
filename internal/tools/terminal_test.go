package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
)

type fixedServiceDetector bool

func (d fixedServiceDetector) ClassifyService(context.Context, string, string) (bool, error) {
	return bool(d), nil
}

func TestTerminalRunsAndStreamsHarmlessCommand(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_SHELL", testShell(t))
	manager := NewProcessManager()
	t.Cleanup(func() { _ = manager.Close() })
	tool := &TerminalTool{WorkDir: root, Manager: manager, Enabled: true}
	var events []string
	out, err := tool.ExecuteWithEvents(context.Background(), commandJSON("[Console]::Out.WriteLine('hello'); [Console]::Error.Write('bad')", `printf 'hello\\n'; printf 'bad' >&2`), func(e agent.ToolEvent) bool { events = append(events, string(e.Type)+":"+e.Stream); return true })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "exit_code: 0") || !strings.Contains(out, "hello") || !strings.Contains(out, "bad") {
		t.Fatalf("terminal output = %q", out)
	}
	if !strings.Contains(out, "output_file:") {
		t.Fatalf("output spool path missing: %q", out)
	}
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
	if len(events) < 2 {
		t.Fatalf("events = %v", events)
	}
}

func TestTerminalFailurePreservesOutputAndExitStatus(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_SHELL", testShell(t))
	manager := NewProcessManager()
	defer manager.Close()
	tool := &TerminalTool{WorkDir: root, Manager: manager, Enabled: true}
	var events []agent.ToolEvent
	out, err := tool.ExecuteWithEvents(context.Background(), commandJSON("[Console]::Out.Write('stdout'); [Console]::Error.Write('stderr'); exit 7", "printf stdout; printf stderr >&2; exit 7"), func(e agent.ToolEvent) bool { events = append(events, e); return true })
	if err == nil || !strings.Contains(err.Error(), "code 7") {
		t.Fatalf("err=%v", err)
	}
	if !strings.Contains(out, "stdout") || !strings.Contains(out, "stderr") || !strings.Contains(out, "exit_code: 7") {
		t.Fatalf("response=%q", out)
	}
	found := false
	for _, e := range events {
		if e.Type == agent.EventProcessExitOutput && strings.Contains(e.Output, "stdout") && strings.Contains(e.Output, "stderr") {
			found = true
		}
	}
	if !found {
		t.Fatalf("terminal output event missing: %#v", events)
	}
}

func TestTerminalCancellationAndBackgroundProcessActions(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_SHELL", testShell(t))
	manager := NewProcessManager()
	t.Cleanup(func() { _ = manager.Close() })
	tool := &TerminalTool{WorkDir: root, Manager: manager, Enabled: true}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	_, err := tool.Execute(ctx, commandJSON("Start-Sleep -Seconds 5", `sleep 5`))
	if err == nil {
		t.Fatal("cancelled command succeeded")
	}
	tool.Enabled = true
	id, err := tool.startBackground(context.Background(), commandForOS(t,
		"[Console]::WriteLine('first'); Start-Sleep -Milliseconds 50; [Console]::WriteLine('last')",
		"printf 'first\\n'; sleep 0.05; printf 'last\\n'"), root)
	if err != nil {
		t.Fatal(err)
	}
	process := &ProcessTool{Manager: tool.Manager}
	t.Cleanup(func() {
		killArgs, _ := json.Marshal(map[string]any{"action": "kill", "process_id": id})
		_, _ = process.Execute(context.Background(), killArgs)
	})
	waitArgs, _ := json.Marshal(map[string]any{"action": "wait", "process_id": id, "timeout": 2})
	out, err := process.Execute(context.Background(), waitArgs)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "completed") {
		t.Fatalf("wait result = %q", out)
	}
	logArgs, _ := json.Marshal(map[string]any{"action": "log", "process_id": id, "offset": 0, "limit": 1})
	out, err = process.Execute(context.Background(), logArgs)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "first") || !strings.Contains(out, "truncated: true") {
		t.Fatalf("first log page = %q", out)
	}
	args, _ := json.Marshal(map[string]any{"action": "write", "process_id": id, "data": "x"})
	if _, err := process.Execute(context.Background(), args); err == nil {
		t.Fatal("write to closed process stdin succeeded")
	}
}

func TestConcurrentProcessStdinWriteAndClose(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_SHELL", testShell(t))
	manager := NewProcessManager()
	t.Cleanup(func() { _ = manager.Close() })
	terminal := &TerminalTool{WorkDir: root, Manager: manager, Enabled: true}
	id, err := terminal.startBackground(context.Background(), commandForOS(t, "$null = [Console]::ReadToEnd()", "cat >/dev/null"), root)
	if err != nil {
		t.Fatal(err)
	}
	tool := &ProcessTool{Manager: manager}
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, action := range []string{"write", "close"} {
		action := action
		go func() {
			<-start
			args, _ := json.Marshal(map[string]any{"action": action, "process_id": id, "data": "safe"})
			_, err := tool.Execute(context.Background(), args)
			results <- err
		}()
	}
	close(start)
	for i := 0; i < 2; i++ {
		<-results
	}
	waitArgs, _ := json.Marshal(map[string]any{"action": "wait", "process_id": id, "timeout": 2})
	if _, err := tool.Execute(context.Background(), waitArgs); err != nil {
		t.Fatal(err)
	}
}

func TestLongTerminalServiceDetection(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_SHELL", testShell(t))
	manager := NewProcessManager()
	t.Cleanup(func() { _ = manager.Close() })
	manager.Classifier = fixedServiceDetector(true)
	tool := &TerminalTool{WorkDir: root, Manager: manager, Enabled: true}
	out, err := tool.Execute(context.Background(), commandJSON("Start-Sleep -Seconds 5", `sleep 5`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "process_id:") {
		t.Fatalf("background result = %q", out)
	}
	id := strings.TrimSpace(strings.TrimPrefix(out, "status: running\nprocess_id: "))
	process := &ProcessTool{Manager: manager}
	t.Cleanup(func() {
		killArgs, _ := json.Marshal(map[string]any{"action": "kill", "process_id": id})
		_, _ = process.Execute(context.Background(), killArgs)
		waitArgs, _ := json.Marshal(map[string]any{"action": "wait", "process_id": id, "timeout": 2})
		_, _ = process.Execute(context.Background(), waitArgs)
	})
}
