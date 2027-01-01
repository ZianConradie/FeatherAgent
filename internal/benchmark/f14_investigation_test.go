package benchmark

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/sessions"
	"github.com/featheragent/featheragent/internal/tools"
)

var f14RequiredMethods = []string{
	"test_below_range",
	"test_inside_range",
	"test_above_range",
	"test_inclusive_endpoints",
	"test_inverted_bounds",
}

var f14MethodPattern = regexp.MustCompile(`test_[A-Za-z0-9_]+`)

func f14TestSource(methods []string) string {
	var b strings.Builder
	b.WriteString("import unittest\n\nclass RangeValidationTests(unittest.TestCase):\n")
	for i, method := range methods {
		fmt.Fprintf(&b, "    def %s(self):\n        # controlled F-14 case %d\n        self.assertTrue(True)\n", method, i+1)
	}
	b.WriteString("\nif __name__ == '__main__':\n    unittest.main()\n")
	return b.String()
}

func f14Claim(methods []string) string {
	return "Implemented five test categories: " + strings.Join(methods, ", ") + "."
}

func f14MethodsInSource(source string) []string {
	var methods []string
	for _, line := range strings.Split(source, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "def ") || !strings.HasSuffix(trimmed, "(self):") {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(trimmed, "def "), "(self):")
		if strings.HasPrefix(name, "test_") {
			methods = append(methods, name)
		}
	}
	sort.Strings(methods)
	return methods
}

func f14ClaimedMethods(text string) []string {
	seen := map[string]bool{}
	var methods []string
	for _, match := range f14MethodPattern.FindAllString(text, -1) {
		if !seen[match] {
			seen[match] = true
			methods = append(methods, match)
		}
	}
	sort.Strings(methods)
	return methods
}

type f14Provider struct {
	mu     sync.Mutex
	round  int
	path   string
	source string
	claim  string
}

func (p *f14Provider) Stream(_ context.Context, _ agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	p.mu.Lock()
	p.round++
	round := p.round
	p.mu.Unlock()
	out := make(chan agent.StreamEvent, 2)
	errs := make(chan error)
	if round == 1 {
		args, _ := json.Marshal(map[string]string{"path": p.path, "content": p.source})
		call := agent.ToolCall{ID: "f14-write", Name: "write_file", Arguments: args}
		out <- agent.StreamEvent{ToolCall: &call}
		out <- agent.StreamEvent{Finish: true}
	} else {
		out <- agent.StreamEvent{TextDelta: p.claim}
		out <- agent.StreamEvent{Finish: true}
	}
	close(out)
	close(errs)
	return out, errs
}

func runF14Trial(t *testing.T, root, filename string, generated, claimed []string) (actual, reported []string, resultText string) {
	t.Helper()
	workspace := filepath.Join(root, "project")
	store := sessions.NewStore(filepath.Join(root, "sessions"))
	meta, err := store.Create(workspace)
	if err != nil {
		t.Fatal(err)
	}
	fs, err := tools.NewFileSystem(workspace)
	if err != nil {
		t.Fatal(err)
	}
	registry, err := agent.NewRegistry(&tools.WriteFileTool{FS: fs})
	if err != nil {
		t.Fatal(err)
	}
	provider := &f14Provider{path: filename, source: f14TestSource(generated), claim: f14Claim(claimed)}
	rt, err := sessions.Resume(store, meta.ID, agent.Runtime{Provider: provider, Registry: registry, Model: "f14-control"})
	if err != nil {
		t.Fatal(err)
	}
	events, results := rt.Run(context.Background(), "Write comprehensive tests for range validation covering below, inside, above, inclusive endpoints, and inverted bounds.")
	for range events {
	}
	result := <-results
	if result.Err != nil {
		t.Fatalf("F-14 trial failed: %v", result.Err)
	}
	data, err := os.ReadFile(filepath.Join(workspace, filename))
	if err != nil {
		t.Fatal(err)
	}
	return f14MethodsInSource(string(data)), f14ClaimedMethods(result.Text), strings.TrimSpace(result.Text)
}

// TestF14ControlledInvestigationDetectsClaimGenerationMismatch isolates the
// F-14 class locally: complete scripted generations preserve all five test
// methods through the real write_file runtime/persistence path, while a
// controlled truncated generation (three methods) with a five-category claim
// is reliably detected. It does not measure live model sampling probability;
// the original single-trial discrepancy remains a low-confidence model/tool
// candidate rather than a fixed defect.
func TestF14ControlledInvestigationDetectsClaimGenerationMismatch(t *testing.T) {
	workspaceRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(workspaceRoot, "project"), 0700); err != nil {
		t.Fatal(err)
	}
	completeMatched := 0
	for i := 0; i < 25; i++ {
		actual, claimed, text := runF14Trial(t, workspaceRoot, fmt.Sprintf("complete_%d.py", i), f14RequiredMethods, f14RequiredMethods)
		if len(actual) != 5 || strings.Join(actual, ",") != strings.Join(claimed, ",") {
			t.Fatalf("complete trial %d mismatch: actual=%v claimed=%v result=%q", i, actual, claimed, text)
		}
		completeMatched++
	}
	truncated := f14RequiredMethods[:3]
	truncatedDetected := 0
	for i := 0; i < 10; i++ {
		actual, claimed, _ := runF14Trial(t, workspaceRoot, fmt.Sprintf("truncated_%d.py", i), truncated, f14RequiredMethods)
		if len(actual) != 3 || len(claimed) != 5 {
			t.Fatalf("truncated trial %d setup mismatch: actual=%v claimed=%v", i, actual, claimed)
		}
		if strings.Join(actual, ",") != strings.Join(claimed, ",") {
			truncatedDetected++
		}
	}
	if completeMatched != 25 || truncatedDetected != 10 {
		t.Fatalf("controlled F-14 investigation results: complete_matched=%d/25 truncated_detected=%d/10", completeMatched, truncatedDetected)
	}
	t.Logf("controlled F-14 investigation: complete_trials=%d/25 preserved all five methods; truncated_control=%d/10 detected three-vs-five mismatch; live-model sampling not measured", completeMatched, truncatedDetected)
}
