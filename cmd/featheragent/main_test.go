package main

import (
	"bytes"
	"context"
	"os"

	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/demo"
	"github.com/featheragent/featheragent/internal/deployment"
	"github.com/featheragent/featheragent/internal/runtimebuild"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/subagents"
	"github.com/featheragent/featheragent/internal/transport"
)

type immediateProvider struct{}

func (immediateProvider) Stream(_ context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	events := make(chan agent.StreamEvent, 1)
	errCh := make(chan error)
	events <- agent.StreamEvent{TextDelta: "worker report", Finish: true}
	close(events)
	close(errCh)
	return events, errCh
}

func TestSubagentEventsPersistWithAgentID(t *testing.T) {
	root := t.TempDir()
	store := sessions.NewStore(filepath.Join(root, "sessions"))
	metadata, err := store.Create(root)
	if err != nil {
		t.Fatal(err)
	}
	manager := subagents.NewManager(subagents.Options{
		Profiles: map[string]subagents.Profile{"worker": {Description: "worker"}},
		Factory: func(subagents.Profile, string) (subagents.WorkerDeps, error) {
			return subagents.WorkerDeps{Runtime: agent.Runtime{Provider: immediateProvider{}}}, nil
		},
	})
	t.Cleanup(func() { _ = manager.Close() })
	runtimebuild.BindSubagentPersistence(manager, store, metadata.ID)
	worker, err := manager.Delegate("worker", "persist me", "")
	if err != nil {
		t.Fatal(err)
	}
	<-worker.DoneChan()
	data, err := os.ReadFile(filepath.Join(store.Root, metadata.ID, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"agent_id":"`+worker.ID+`"`) || !strings.Contains(string(data), "subagent_completed") {
		t.Fatalf("subagent persistence missing agent attribution: %s", data)
	}
}

func TestTUIFlagLaunchesWithoutPrompt(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "config"))
	workDir := filepath.Join(root, "project")
	if err := os.MkdirAll(workDir, 0700); err != nil {
		t.Fatal(err)
	}
	called := false
	previous := launchTUI
	launchTUI = func(runtime *sessions.Runtime) error {
		called = runtime != nil && samePath(runtime.Session.WorkingDir, workDir)
		return nil
	}
	t.Cleanup(func() { launchTUI = previous })
	if err := run([]string{"--mock", "--tui", workDir}, &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("--tui did not launch the session interface")
	}
}

func TestDemoRoutesToSafeTUIAndRejectsConflicts(t *testing.T) {
	root := t.TempDir()
	workDir := filepath.Join(root, "project")
	if err := os.MkdirAll(workDir, 0700); err != nil {
		t.Fatal(err)
	}
	original, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(workDir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(original)
	called := false
	previous := launchDemoTUI
	launchDemoTUI = func(runtime *sessions.Runtime, prompt string) error {
		called = runtime != nil && runtime.Agent.Model == "demo" && runtime.Store != nil && samePath(runtime.Session.WorkingDir, workDir) && prompt == demo.Prompt
		return nil
	}
	t.Cleanup(func() { launchDemoTUI = previous })
	if err := run([]string{"--demo"}, &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("--demo did not launch isolated demo TUI")
	}
	for _, args := range [][]string{{"--demo", "--mock"}, {"--demo", "--live"}, {"--demo", "--list-sessions"}, {"--demo", "--resume", "id"}, {"--demo", workDir}} {
		if err := run(args, &bytes.Buffer{}, &bytes.Buffer{}); err == nil {
			t.Errorf("run(%v) succeeded, want conflict error", args)
		}
	}
}

func TestMockCLIListAndResume(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "config"))
	workDir := filepath.Join(root, "project")
	if err := os.MkdirAll(workDir, 0700); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if err := run([]string{"--mock", workDir}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr.String(), "hello from mock tool") {
		t.Fatalf("mock tool output missing: stdout = %q, stderr = %q", stdout.String(), stderr.String())
	}
	id := ""
	for _, line := range strings.Split(stderr.String(), "\n") {
		if strings.HasPrefix(line, "[session ") {
			id = strings.TrimSuffix(strings.TrimPrefix(line, "[session "), "]")
		}
	}
	if len(id) != 32 {
		t.Fatalf("session id not reported: %q", stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"--list-sessions"}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), id) || !strings.Contains(stdout.String(), filepath.Base(workDir)) {
		t.Fatalf("session listing = %q", stdout.String())
	}
	originalDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	otherDir := t.TempDir()
	if err := os.Chdir(otherDir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(originalDir)
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"--mock", "--resume", id, "continue"}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	current, err := os.Getwd()
	if err != nil || !samePath(current, otherDir) {
		t.Fatalf("resume did not restore caller directory: %q, %v", current, err)
	}
	store, err := sessions.DefaultStore()
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load(id)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, message := range loaded.Messages {
		if message.Role == "user" && message.Content == "continue" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("resumed message was not persisted: %+v", loaded.Messages)
	}
}

func samePath(a, b string) bool {
	aa, ea := filepath.Abs(a)
	bb, eb := filepath.Abs(b)
	if ea != nil || eb != nil {
		return false
	}
	ra, ea := filepath.EvalSymlinks(aa)
	rb, eb := filepath.EvalSymlinks(bb)
	if ea == nil && eb == nil {
		aa, bb = ra, rb
	}
	return filepath.Clean(aa) == filepath.Clean(bb)
}

func TestVersionCommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := run([]string{"--version"}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if got := stdout.String(); got != "v0.9.0\n" {
		t.Fatalf("version output = %q", got)
	}
}

func TestGatewayAndDesktopEntryPointsLoadCredentials(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", root)
	const envName = "FEATHER_TEST_ENTRY_CREDENTIAL"
	os.Unsetenv(envName)
	t.Cleanup(func() { os.Unsetenv(envName) })
	credDir := filepath.Join(root, "featheragent")
	if err := os.MkdirAll(credDir, 0700); err != nil {
		t.Fatal(err)
	}
	credPath := filepath.Join(credDir, "credentials.sh")
	if err := os.WriteFile(credPath, []byte("export "+envName+"='entry-file-value'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := config.SecureCredentialFile(credPath); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"desktop"},
		{"gateway", "start"},
		{"gateway", "restart"},
		{"--gateway-service"},
		{"--gateway-internal", "--listen", "127.0.0.1:0", "--token", "test"},
	} {
		os.Unsetenv(envName)
		if err := loadEntryCredentials(args); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if got := os.Getenv(envName); got != "entry-file-value" {
			t.Fatalf("%v: loaded credential %q, want %q", args, got, "entry-file-value")
		}
	}
	for _, args := range [][]string{{"gateway", "status"}, {"gateway", "stop"}, {"--version"}} {
		os.Unsetenv(envName)
		if err := loadEntryCredentials(args); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if _, ok := os.LookupEnv(envName); ok {
			t.Fatalf("%v unexpectedly loaded credentials", args)
		}
	}
}

func TestGatewayCommandUsage(t *testing.T) {
	var out, errbuf bytes.Buffer
	if err := run([]string{"gateway"}, &out, &errbuf); err == nil {
		t.Fatal("expected usage error")
	}
}

func TestLiveTUIRoutesNetworkClient(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FEATHERAGENT_CONFIG_HOME", filepath.Join(root, "config"))
	built := filepath.Join(root, "featheragent-test")
	if runtime.GOOS == "windows" {
		built += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", built, "./cmd/featheragent")
	cmd.Dir = filepath.Join("..", "..")
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("build: %v %s", e, b)
	}
	m := &deployment.Manager{Dir: filepath.Join(root, "gateway"), Executable: built, StartTimeout: 10 * time.Second}
	defer m.Stop(context.Background())
	api, e := connectLocalGateway(m)
	if e != nil {
		t.Fatal(e)
	}
	if _, ok := api.(*transport.NetworkClient); !ok {
		t.Fatalf("api type %T", api)
	}
}
