package mcp

import (
	"fmt"
	"strings"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/config"
	"github.com/featheragent/featheragent/internal/tokens"
)

func TestMCPIntegrationTokenOverheadBaseline(t *testing.T) {
	var schemaTotals []int
	var totals []int
	for _, n := range []int{0, 10, 100} {
		defs := make(map[string]config.Integration, n)
		for i := 0; i < n; i++ {
			defs[fmt.Sprintf("int%d", i)] = config.Integration{Description: "integration"}
		}
		reg, err := agent.NewRegistry()
		if err != nil {
			t.Fatal(err)
		}
		m := NewManager(defs, reg, ManagerOptions{Registry: reg})
		index := m.Index()
		if len(index) != n {
			t.Fatalf("n=%d index length = %d", n, len(index))
		}
		specs := reg.Specs()
		if len(specs) != 1 {
			t.Fatalf("n=%d spec count = %d, want 1 (load_tool only)", n, len(specs))
		}
		counter := tokens.New()
		schemaTotal := counter.CountRequest("", nil, specs)
		system := strings.Join(index, "\n")
		total := counter.CountRequest(system, nil, specs)
		t.Logf("schema overhead for n=%d: %d; total context overhead: %d", n, schemaTotal, total)
		schemaTotals = append(schemaTotals, schemaTotal)
		totals = append(totals, total)
	}
	for i := 1; i < len(schemaTotals); i++ {
		if schemaTotals[i] != schemaTotals[0] {
			t.Fatalf("schema overhead differs: n=0 -> %d, n>0 -> %d", schemaTotals[0], schemaTotals[i])
		}
	}
	for i := 1; i < len(totals); i++ {
		if totals[i] <= totals[i-1] {
			t.Fatalf("total context overhead does not grow: n=%d -> %d, n=%d -> %d", i-1, totals[i-1], i, totals[i])
		}
	}
}
