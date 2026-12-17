package desktop

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

var (
	frontendBindingCall = regexp.MustCompile(`(?m)^export function ([A-Za-z0-9_]+)\([^)]*\)[^\n]*\n?[ \t]*(?:return )?\$Call\.ByID\((\d+)`)
	frontendDesktop     = regexp.MustCompile(`Desktop\.([A-Za-z0-9_]+)`)
)

func backendBindings(t *testing.T) *application.Bindings {
	t.Helper()
	application.New(application.Options{})
	bindings := application.NewBindings(nil, nil)
	if err := bindings.Add(application.NewService(&Backend{})); err != nil {
		t.Fatal(err)
	}
	return bindings
}

type frontendBinding struct {
	Name string
	ID   uint32
}

func readFrontendBindings(t *testing.T) map[string]frontendBinding {
	t.Helper()
	path := filepath.Join("..", "..", "frontend", "bindings", "github.com", "featheragent", "featheragent", "internal", "desktop", "backend.ts")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]frontendBinding{}
	for _, match := range frontendBindingCall.FindAllStringSubmatch(string(data), -1) {
		id, err := strconv.ParseUint(match[2], 10, 32)
		if err != nil {
			t.Fatalf("invalid binding id for %s: %v", match[1], err)
		}
		if previous, ok := found[match[1]]; ok {
			t.Fatalf("duplicate frontend binding %s (%d and %d)", match[1], previous.ID, id)
		}
		found[match[1]] = frontendBinding{Name: match[1], ID: uint32(id)}
	}
	if len(found) == 0 {
		t.Fatal("no frontend backend bindings found")
	}
	return found
}

func TestFrontendBindingIDsMatchBackendRegistration(t *testing.T) {
	bindings := backendBindings(t)
	for name, binding := range readFrontendBindings(t) {
		method := bindings.GetByID(binding.ID)
		if method == nil {
			t.Errorf("%s uses unregistered Wails method id %d", name, binding.ID)
			continue
		}
		if method.Name != name {
			t.Errorf("binding id %d is registered as %s, not %s", binding.ID, method.Name, name)
		}
		if want := "github.com/featheragent/featheragent/internal/desktop.Backend." + name; method.FQN != want {
			t.Errorf("binding %s resolves to %s, want %s", name, method.FQN, want)
		}
	}
}

func TestFrontendDesktopCallsHaveCurrentBindings(t *testing.T) {
	bindings := backendBindings(t)
	frontend := readFrontendBindings(t)
	path := filepath.Join("..", "..", "frontend", "src", "App.svelte")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, match := range frontendDesktop.FindAllStringSubmatch(string(data), -1) {
		name := match[1]
		if seen[name] {
			continue
		}
		seen[name] = true
		binding, ok := frontend[name]
		if !ok {
			t.Errorf("App.svelte calls Desktop.%s but the frontend binding file has no wrapper", name)
			continue
		}
		method := bindings.GetByID(binding.ID)
		if method == nil || method.Name != name {
			t.Errorf("App.svelte calls Desktop.%s but binding id %d does not resolve to it", name, binding.ID)
		}
	}
}
