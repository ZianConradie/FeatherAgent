package service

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

func TestServiceClassifier(t *testing.T) {
	for _, test := range []struct {
		answer string
		want   bool
	}{
		{"SERVICE", true},
		{"COMMAND", false},
		{"command\n", false},
	} {
		classifier := &ModelClassifier{Provider: scriptedProvider{text: test.answer, finish: true}, Model: "mock"}
		got, err := classifier.ClassifyService(context.Background(), "npm run dev", "/tmp")
		if err != nil || got != test.want {
			t.Fatalf("answer %q = %v, %v; want %v", test.answer, got, err, test.want)
		}
	}
}

func TestServiceClassifierFailsClosed(t *testing.T) {
	var nilClassifier *ModelClassifier
	if _, err := nilClassifier.ClassifyService(context.Background(), "serve", "/tmp"); err == nil {
		t.Fatal("nil classifier did not fail")
	}
	if _, err := (&ModelClassifier{}).ClassifyService(context.Background(), "serve", "/tmp"); err == nil {
		t.Fatal("unconfigured classifier did not fail")
	}
	providerError := &ModelClassifier{Provider: scriptedProvider{err: errors.New("offline"), finish: true}, Model: "mock"}
	if _, err := providerError.ClassifyService(context.Background(), "serve", "/tmp"); err == nil {
		t.Fatal("provider error was ignored")
	}
	unclear := &ModelClassifier{Provider: scriptedProvider{text: "maybe", finish: true}, Model: "mock"}
	if _, err := unclear.ClassifyService(context.Background(), "serve", "/tmp"); err == nil {
		t.Fatal("unclear answer was accepted")
	}
}
