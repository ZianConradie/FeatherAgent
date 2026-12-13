package tui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/client"
	"github.com/featheragent/featheragent/internal/gateway"
	"github.com/featheragent/featheragent/internal/tokens"
	"github.com/featheragent/featheragent/internal/usage"
)

type controlledSideProvider struct {
	mu      sync.Mutex
	started chan string
	release map[string]chan struct{}
	failure map[string]error
}

func (p *controlledSideProvider) Stream(ctx context.Context, req agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	question := req.Messages[len(req.Messages)-1].Content
	p.started <- question
	out := make(chan agent.StreamEvent, 1)
	errs := make(chan error, 1)
	go func() {
		defer close(out)
		defer close(errs)
		select {
		case <-p.release[question]:
		case <-ctx.Done():
			errs <- ctx.Err()
			return
		}
		if err := p.failure[question]; err != nil {
			errs <- err
			return
		}
		out <- agent.StreamEvent{TextDelta: "answer:" + question, Finish: true}
	}()
	return out, errs
}
func sideQuestionModel(t *testing.T, answerProvider agent.Provider) (*Model, client.API, *gateway.Gateway, string) {
	t.Helper()
	m, api, g, id := clientModelFixture(t)
	rt, err := g.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	rt.SideProvider = answerProvider
	return m, api, g, id
}
func TestClientSideQuestionHistoryIsolationAndRestore(t *testing.T) {
	p := &controlledSideProvider{started: make(chan string, 2), release: map[string]chan struct{}{"q": make(chan struct{})}, failure: map[string]error{}}
	m, api, _, id := sideQuestionModel(t, p)
	peer, err := NewClientModel(api, id)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.CloseClient()
	cmd := m.handleInput("/btw q")
	done := make(chan btwMsg, 1)
	go func() { done <- cmd().(btwMsg) }()
	if got := <-p.started; got != "q" {
		t.Fatal(got)
	}
	for _, model := range []*Model{m, peer} {
		for len(model.clientSideQuestions) == 0 {
			select {
			case ev := <-model.attachment.Events:
				model.consumeClientEvent(ev)
			case <-time.After(time.Second):
				t.Fatal("start event timeout")
			}
		}
	}
	close(p.release["q"])
	result := <-done
	if result.err != nil {
		t.Fatal(result.err)
	}
	for _, model := range []*Model{m, peer} {
		for !model.clientSideQuestions[0].Completed {
			select {
			case ev := <-model.attachment.Events:
				model.consumeClientEvent(ev)
			case <-time.After(time.Second):
				t.Fatal("complete event timeout")
			}
		}
		if !strings.Contains(model.overlay, "answer:q") {
			t.Fatalf("presentation %q", model.overlay)
		}
	}
	sub, err := api.Subscribe(context.Background(), id, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(sub.Snapshot.Messages) != 0 {
		t.Fatalf("main context changed %+v", sub.Snapshot.Messages)
	}
	if len(sub.Snapshot.SideQuestions) != 1 || sub.Snapshot.SideQuestions[0].Answer != "answer:q" {
		t.Fatalf("snapshot %+v", sub.Snapshot.SideQuestions)
	}
	sub.Close()
	restored, err := NewClientModel(api, id)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.CloseClient()
	if len(restored.clientSideQuestions) != 1 || restored.clientSideQuestions[0].Question != "q" {
		t.Fatalf("restore %+v", restored.clientSideQuestions)
	}
}
func TestConcurrentClientSideQuestionsIndependentAndUsageOnce(t *testing.T) {
	p := &controlledSideProvider{started: make(chan string, 2), release: map[string]chan struct{}{"one": make(chan struct{}), "two": make(chan struct{})}, failure: map[string]error{}}
	m, api, g, id := sideQuestionModel(t, p)
	peer, err := NewClientModel(api, id)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.CloseClient()
	rt, _ := g.Get(id)
	rt.SideProvider = &usage.Provider{Inner: p, Tracker: rt.Usage, Counter: tokens.New(), Category: "btw"}
	cmds := []tea.Cmd{m.askSideQuestion("one"), m.askSideQuestion("two")}
	results := make(chan btwMsg, 2)
	for _, cmd := range cmds {
		go func(c tea.Cmd) { results <- c().(btwMsg) }(cmd)
	}
	seen := map[string]bool{}
	for i := 0; i < 2; i++ {
		seen[<-p.started] = true
	}
	if !seen["one"] || !seen["two"] {
		t.Fatal(seen)
	}
	close(p.release["two"])
	r2 := <-results
	if r2.err != nil || r2.text != "answer:two" {
		t.Fatalf("two %+v", r2)
	}
	close(p.release["one"])
	r1 := <-results
	if r1.err != nil || r1.text != "answer:one" {
		t.Fatalf("one %+v", r1)
	}
	sub, err := api.Subscribe(context.Background(), id, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if len(sub.Snapshot.SideQuestions) != 2 {
		t.Fatalf("history %+v", sub.Snapshot.SideQuestions)
	}
	answers := map[string]string{}
	for _, q := range sub.Snapshot.SideQuestions {
		answers[q.Question] = q.Answer
	}
	if answers["one"] != "answer:one" || answers["two"] != "answer:two" {
		t.Fatalf("misattributed %+v", answers)
	}
	records, err := api.Usage(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, r := range records {
		if r.Category == "btw" {
			count++
		}
	}
	if count != 2 {
		t.Fatalf("btw usage records=%d %+v", count, records)
	}
	// Snapshot replacement and duplicate replay are idempotent.
	m.applyClientSnapshot(sub.Snapshot)
	before := len(m.clientSideQuestions)
	for _, ev := range sub.Replay {
		m.consumeClientEvent(ev)
	}
	if len(m.clientSideQuestions) != before {
		t.Fatalf("duplicate rendering: before=%d after=%d", before, len(m.clientSideQuestions))
	}
}
func TestClientSideQuestionProviderErrorsPersistAndPresent(t *testing.T) {
	p := &controlledSideProvider{started: make(chan string, 1), release: map[string]chan struct{}{"bad": make(chan struct{})}, failure: map[string]error{"bad": errors.New("provider exploded")}}
	m, api, _, id := sideQuestionModel(t, p)
	peer, err := NewClientModel(api, id)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.CloseClient()
	cmd := m.askSideQuestion("bad")
	done := make(chan btwMsg, 1)
	go func() { done <- cmd().(btwMsg) }()
	<-p.started
	close(p.release["bad"])
	got := <-done
	if got.err == nil || !strings.Contains(got.err.Error(), "provider exploded") {
		t.Fatalf("error=%v", got.err)
	}
	for len(peer.clientSideQuestions) == 0 || !peer.clientSideQuestions[0].Completed {
		select {
		case ev := <-peer.attachment.Events:
			peer.consumeClientEvent(ev)
		case <-time.After(time.Second):
			t.Fatal("error event timeout")
		}
	}
	if !strings.Contains(peer.clientSideQuestions[0].Error, "provider exploded") {
		t.Fatalf("history %+v", peer.clientSideQuestions)
	}
	_, _ = m.Update(got)
	if !strings.Contains(m.overlay, "provider exploded") {
		t.Fatalf("error presentation=%q", m.overlay)
	}
}
