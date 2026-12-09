package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/featheragent/featheragent/internal/tui/layout"
)

func benchmarkChatPane(messages int) *Pane {
	p := &Pane{ID: ChatPaneID, Tool: "chat", Title: "Chat", Kind: "chat", Scroll: -1}
	for i := 0; i < messages; i++ {
		role := "assistant"
		if i%2 == 0 {
			role = "user"
		}
		p.Blocks = append(p.Blocks, ChatBlock{
			Kind:    "message",
			Role:    role,
			Content: fmt.Sprintf("## Message %d\n\nThis is **deterministic** text with `code`, a list:\n\n- one\n- two\n\n```go\nfunc f%d() int { return %d }\n```\n", i, i, i),
		})
	}
	return p
}

func benchmarkModel(width, height, messages, tools int) *Model {
	model := New(nil)
	model.width, model.height = width, height
	model.panes.Resize(width, max(1, height-7))
	model.panes.Panes[ChatPaneID] = benchmarkChatPane(messages)
	for i := 0; i < tools; i++ {
		model.panes.Add(Pane{
			ID: layoutID(i), Tool: "terminal", Kind: "terminal", Status: PaneRunning,
			Content: strings.Repeat(fmt.Sprintf("tool %d output line\n", i), 200),
		})
	}
	return model
}

func layoutID(i int) layout.ID { return layout.ID(fmt.Sprintf("tool-%d", i)) }

func BenchmarkRenderChatShort(b *testing.B) {
	p := benchmarkChatPane(8)
	_ = renderPaneAt(p, 80, 24, false, time.Unix(1, 0), 0)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = renderPaneAt(p, 80, 24, false, time.Unix(1, 0), 0)
	}
}

func BenchmarkRenderChatLongHistory(b *testing.B) {
	p := benchmarkChatPane(1000)
	_ = renderPaneAt(p, 100, 40, false, time.Unix(1, 0), 0)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = renderPaneAt(p, 100, 40, false, time.Unix(1, 0), 0)
	}
}

func BenchmarkRenderChatScrolledLongHistory(b *testing.B) {
	p := benchmarkChatPane(1000)
	p.Scroll = 200
	_ = renderPaneAt(p, 100, 40, false, time.Unix(1, 0), 0)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = renderPaneAt(p, 100, 40, false, time.Unix(1, 0), 0)
	}
}

func BenchmarkRenderStreamingText(b *testing.B) {
	p := benchmarkChatPane(50)
	_ = renderPaneAt(p, 100, 40, false, time.Unix(1, 0), 0)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p.Blocks[len(p.Blocks)-1].Content = fmt.Sprintf("streaming response chunk %d with **markdown** and `code`\n", i)
		_ = renderPaneAt(p, 100, 40, false, time.Unix(1, 0), 0)
	}
}

func BenchmarkRenderStreamingReasoning(b *testing.B) {
	p := benchmarkChatPane(20)
	p.Blocks = append(p.Blocks, ChatBlock{Kind: "reasoning", Content: "reasoning", Expanded: true})
	_ = renderPaneAt(p, 100, 40, false, time.Unix(1, 0), 0)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p.Blocks[len(p.Blocks)-1].Content = fmt.Sprintf("thinking step %d with more detail about the current task\n", i)
		_ = renderPaneAt(p, 100, 40, false, time.Unix(1, 0), 0)
	}
}

func BenchmarkRenderLargeTerminalPane(b *testing.B) {
	p := &Pane{Tool: "terminal", Kind: "terminal", Content: strings.Repeat("large terminal output line with several words and data\n", 20000), Scroll: -1}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = renderPaneAt(p, 120, 40, false, time.Unix(1, 0), 0)
	}
}

func BenchmarkRenderLargeTerminalScrolled(b *testing.B) {
	p := &Pane{Tool: "terminal", Kind: "terminal", Content: strings.Repeat("large terminal output line with several words and data\n", 20000), Scroll: 10000}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = renderPaneAt(p, 120, 40, false, time.Unix(1, 0), 0)
	}
}

func BenchmarkModelViewEightPanes(b *testing.B) {
	model := benchmarkModel(160, 50, 100, 7)
	_ = model.View()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = model.View()
	}
}

func BenchmarkModelViewResize(b *testing.B) {
	model := benchmarkModel(160, 50, 200, 7)
	sizes := [][2]int{{160, 50}, {120, 30}, {200, 60}, {80, 24}}
	for _, size := range sizes {
		model.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		_ = model.View()
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		size := sizes[i%len(sizes)]
		model.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		_ = model.View()
	}
}

func BenchmarkModelChatLongPaneView(b *testing.B) {
	p := benchmarkChatPane(1000)
	m := &Model{}
	m.width, m.height = 120, 40
	m.panes = NewPaneManager(120, 40)
	m.panes.Resize(120, max(1, 40-7))
	m.panes.Panes[ChatPaneID] = p
	m.width, m.height = 120, 40
	m.input = textarea.New()
	m.input.Placeholder = "Ask FeatherAgent…"
	m.input.ShowLineNumbers = false
	m.input.SetHeight(3)
	m.input.Focus()
	m.input.SetWidth(max(1, 120-4))
	_ = m.View()
	_ = m.View()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = m.View()
	}
}

func BenchmarkIdleTick(b *testing.B) {
	model := benchmarkModel(160, 50, 100, 0)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = model.Update(tickMsg(time.Unix(int64(i), 0)))
	}
}

func BenchmarkNestedClientView(b *testing.B) {
	parent := benchmarkModel(160, 50, 50, 1)
	child := benchmarkModel(80, 20, 300, 6)
	parent.nested["child"] = child
	parent.nestedPane["child"] = "subagent-child"
	parent.nestedIDs["subagent-child"] = "child"
	parent.panes.Add(Pane{ID: "subagent-child", Tool: "subagent", Kind: "subagent", Status: PaneRunning})
	_ = parent.View()
	_ = child.View()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = parent.View()
	}
}
