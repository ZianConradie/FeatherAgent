package permissions

import (
	"context"
	"errors"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
)

type scriptedProvider struct {
	text   string
	finish bool
	err    error
}

func (p scriptedProvider) Stream(context.Context, agent.Request) (<-chan agent.StreamEvent, <-chan error) {
	out := make(chan agent.StreamEvent, 2)
	errs := make(chan error, 1)
	if p.err != nil {
		errs <- p.err
	}
	if p.text != "" {
		out <- agent.StreamEvent{TextDelta: p.text}
	}
	out <- agent.StreamEvent{Finish: p.finish}
	close(out)
	close(errs)
	return out, errs
}

func TestModelClassifierVerdicts(t *testing.T) {
	for _, test := range []struct {
		answer string
		want   bool
		ok     bool
	}{
		{"ALLOW", true, true},
		{"deny", false, true},
		{"ALLOW\n", true, true},
		{"", false, false},
		{"maybe", false, false},
	} {
		classifier := &ModelClassifier{Provider: scriptedProvider{text: test.answer, finish: true}, Model: "mock"}
		safe, err := classifier.Safe(context.Background(), request("mystery", `{}`))
		if test.ok && (err != nil || safe != test.want) {
			t.Fatalf("answer %q = %v, %v; want %v", test.answer, safe, err, test.want)
		}
		if !test.ok && err == nil {
			t.Fatalf("answer %q did not fail closed", test.answer)
		}
	}
}

func TestModelClassifierFailsClosed(t *testing.T) {
	var nilClassifier *ModelClassifier
	if _, err := nilClassifier.Safe(context.Background(), request("mystery", `{}`)); err == nil {
		t.Fatal("nil classifier did not fail")
	}
	unconfigured := &ModelClassifier{}
	if _, err := unconfigured.Safe(context.Background(), request("mystery", `{}`)); err == nil {
		t.Fatal("classifier without provider did not fail")
	}
	providerError := &ModelClassifier{Provider: scriptedProvider{err: errors.New("network down"), finish: true}, Model: "mock"}
	if _, err := providerError.Safe(context.Background(), request("mystery", `{}`)); err == nil {
		t.Fatal("provider error did not fail the classification")
	}
	unfinished := &ModelClassifier{Provider: scriptedProvider{text: "ALLOW"}, Model: "mock"}
	if _, err := unfinished.Safe(context.Background(), request("mystery", `{}`)); err == nil {
		t.Fatal("unfinished stream was accepted")
	}
}
