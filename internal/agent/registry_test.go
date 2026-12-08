package agent

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

type staticTestTool struct {
	name string
}

func (t staticTestTool) Spec() ToolSpec {
	return ToolSpec{Name: t.name, Description: "test", Parameters: json.RawMessage(`{"type":"object"}`)}
}

func (t staticTestTool) Execute(context.Context, json.RawMessage) (string, error) {
	return "", nil
}

func TestRegisterDynamicRegistersAndUnregisters(t *testing.T) {
	reg, err := NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	cleanups := make(chan struct{}, 2)
	tools := []Tool{staticTestTool{"a"}, staticTestTool{"b"}}
	if err := reg.RegisterDynamic(tools, func() error {
		cleanups <- struct{}{}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b"} {
		if _, ok := reg.Get(name); !ok {
			t.Fatalf("dynamic tool %s missing", name)
		}
		if !reg.HasDynamic(name) {
			t.Fatalf("dynamic tool %s not tracked", name)
		}
	}
	if err := reg.UnregisterDynamic("a"); err != nil {
		t.Fatal(err)
	}
	if _, ok := reg.Get("a"); ok {
		t.Fatal("a still registered")
	}
	if _, ok := reg.Get("b"); !ok {
		t.Fatal("b should remain")
	}
	select {
	case <-cleanups:
	default:
		t.Fatal("cleanup for a not run")
	}
}

func TestRegisterDynamicRejectsCollisions(t *testing.T) {
	reg, err := NewRegistry(staticTestTool{"base"})
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.RegisterDynamic([]Tool{staticTestTool{"base"}}, nil); err == nil {
		t.Fatal("collision accepted")
	}
}

func TestClearDynamicRunsCleanupOnce(t *testing.T) {
	reg, err := NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	cleanups := make(chan struct{}, 1)
	if err := reg.RegisterDynamic([]Tool{staticTestTool{"a"}}, func() error {
		cleanups <- struct{}{}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	reg.ClearDynamic()
	if _, ok := reg.Get("a"); ok {
		t.Fatal("a still registered after ClearDynamic")
	}
	select {
	case <-cleanups:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("cleanup not run")
	}
}
