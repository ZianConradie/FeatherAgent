package tui

import (
	"strings"
	"testing"

	"github.com/featheragent/featheragent/internal/goal"
)

func TestDistinctGoalIDsWithSameReportStayDistinct(t *testing.T) {
	m := New(nil)
	m.appendGoalRecord("g1", 1, "same report", &goal.Verdict{Feedback: "first"}, "")
	m.appendGoalRecord("g2", 1, "same report", &goal.Verdict{Feedback: "second"}, "")
	p := m.panes.Panes[ChatPaneID]
	if len(p.Blocks) != 4 {
		t.Fatalf("blocks = %#v", p.Blocks)
	}
	if p.Blocks[0].Content != "same report" || p.Blocks[2].Content != "same report" {
		t.Fatalf("reports = %#v", p.Blocks)
	}
	if !strings.Contains(p.Blocks[1].Content, "first") || !strings.Contains(p.Blocks[3].Content, "second") {
		t.Fatalf("verdicts = %#v", p.Blocks)
	}
}
