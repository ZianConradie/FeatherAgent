package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/featheragent/featheragent/internal/demo"
	"github.com/featheragent/featheragent/internal/sessions"
)

func TestTUIFlagLaunchesWithoutPrompt(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	workDir := filepath.Join(root, "project")
	if err := os.MkdirAll(workDir, 0700); err != nil {
		t.Fatal(err)
	}
	called := false
	previous := launchTUI
	launchTUI = func(runtime *sessions.Runtime) error {
		called = runtime != nil && runtime.Session.WorkingDir == workDir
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
		called = runtime != nil && runtime.Agent.Model == "demo" && runtime.Store != nil && runtime.Session.WorkingDir == workDir && prompt == demo.Prompt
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
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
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
	if !strings.Contains(stdout.String(), id) || !strings.Contains(stdout.String(), workDir) {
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
	if err != nil || current != otherDir {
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
