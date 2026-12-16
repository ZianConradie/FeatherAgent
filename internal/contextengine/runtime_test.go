// Package contextengine provides a centralized context management foundation
// for FeatherAgent.
//
// This file contains tests for the runtime wrapper.
package contextengine

import (
	"context"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
)

func TestNewRuntimeWrapper(t *testing.T) {
	runtime := &agent.Runtime{
		Model: "test-model",
	}
	wrapper := NewRuntimeWrapper(runtime, "test-session")

	if wrapper.Engine() == nil {
		t.Errorf("expected non-nil engine")
	}
	if wrapper.Engine().SessionID() != "test-session" {
		t.Errorf("expected session ID %q, got %q", "test-session", wrapper.Engine().SessionID())
	}

	// Verify we can access the underlying runtime
	if wrapper.Model() != "test-model" {
		t.Errorf("expected model %q, got %q", "test-model", wrapper.Model())
	}
}

func TestRuntimeWrapperProviderRequestContext(t *testing.T) {
	runtime := &agent.Runtime{
		Model:           "test-model",
		Effort:          "medium",
		MaxOutputTokens: 1024,
		SystemPrompt:    "You are a helpful assistant.",
	}
	wrapper := NewRuntimeWrapper(runtime, "test-session")
	wrapper.Start(context.Background())
	defer wrapper.Stop()

	// Set up some history
	wrapper.SetHistory([]agent.Message{
		{Role: "user", Content: "Hello"},
		{Role: "assistant", Content: "Hi there!"},
	})

	// Get provider request context
	ctx := context.Background()
	req, err := wrapper.Engine().ProviderRequestContext(ctx, wrapper.Model(), wrapper.Effort(), wrapper.History(), nil, wrapper.MaxOutputTokens())

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	// Verify pass-through behavior
	if req.Model != wrapper.Model() {
		t.Errorf("expected model %q, got %q", wrapper.Model(), req.Model)
	}
	if len(req.Messages) != len(wrapper.History()) {
		t.Errorf("expected %d messages, got %d", len(wrapper.History()), len(req.Messages))
	}
	if req.Messages[0].Content != "Hello" {
		t.Errorf("expected first message content %q, got %q", "Hello", req.Messages[0].Content)
	}

	// Verify snapshot is attached
	if req.ContextSnapshot.SessionID != "test-session" {
		t.Errorf("expected snapshot session ID %q, got %q", "test-session", req.ContextSnapshot.SessionID)
	}
}

func TestRuntimeWrapperSessionIsolation(t *testing.T) {
	runtime1 := &agent.Runtime{Model: "model-1"}
	runtime2 := &agent.Runtime{Model: "model-2"}

	wrapper1 := NewRuntimeWrapper(runtime1, "session-1")
	wrapper2 := NewRuntimeWrapper(runtime2, "session-2")

	// Record messages in each session
	wrapper1.Engine().RecordMessage("user", "Message for session 1", "", "session-1")
	wrapper2.Engine().RecordMessage("user", "Message for session 2", "", "session-2")

	// Verify isolation
	if wrapper1.Engine().RecordCount() != 1 {
		t.Errorf("expected 1 record in session 1, got %d", wrapper1.Engine().RecordCount())
	}
	if wrapper2.Engine().RecordCount() != 1 {
		t.Errorf("expected 1 record in session 2, got %d", wrapper2.Engine().RecordCount())
	}

	// Verify session IDs are different
	if wrapper1.Engine().SessionID() == wrapper2.Engine().SessionID() {
		t.Errorf("expected different session IDs")
	}
}

func TestRuntimeWrapperStartStop(t *testing.T) {
	runtime := &agent.Runtime{}
	wrapper := NewRuntimeWrapper(runtime, "test-session")

	if wrapper.started {
		t.Errorf("expected wrapper to not be started")
	}

	wrapper.Start(context.Background())

	if !wrapper.started {
		t.Errorf("expected wrapper to be started")
	}

	wrapper.Stop()

	if wrapper.started {
		t.Errorf("expected wrapper to be stopped")
	}

	// Start again should work
	wrapper.Start(context.Background())
	if !wrapper.started {
		t.Errorf("expected wrapper to be started after restart")
	}
}

func TestRuntimeWrapperDoubleStart(t *testing.T) {
	runtime := &agent.Runtime{}
	wrapper := NewRuntimeWrapper(runtime, "test-session")

	wrapper.Start(context.Background())
	// Second start should be a no-op
	wrapper.Start(context.Background())

	if !wrapper.started {
		t.Errorf("expected wrapper to be started")
	}
}

func TestRuntimeWrapperProxyMethods(t *testing.T) {
	runtime := &agent.Runtime{
		Model:           "test-model",
		Effort:          "high",
		MaxOutputTokens: 2048,
		SystemPrompt:    "System prompt",
		ContextWindow:   8192,
		CompactAt:       0.8,
		KeepRecent:      5,
		RetryBase:       100 * time.Millisecond,
	}

	wrapper := NewRuntimeWrapper(runtime, "test-session")

	// Test getter methods
	if wrapper.Model() != "test-model" {
		t.Errorf("expected model %q, got %q", "test-model", wrapper.Model())
	}
	if wrapper.Effort() != "high" {
		t.Errorf("expected effort %q, got %q", "high", wrapper.Effort())
	}
	if wrapper.MaxOutputTokens() != 2048 {
		t.Errorf("expected max output tokens %d, got %d", 2048, wrapper.MaxOutputTokens())
	}
	if wrapper.SystemPrompt() != "System prompt" {
		t.Errorf("expected system prompt %q, got %q", "System prompt", wrapper.SystemPrompt())
	}
	if wrapper.ContextWindow() != 8192 {
		t.Errorf("expected context window %d, got %d", 8192, wrapper.ContextWindow())
	}
	if wrapper.CompactAt() != 0.8 {
		t.Errorf("expected compact at %f, got %f", 0.8, wrapper.CompactAt())
	}
	if wrapper.KeepRecent() != 5 {
		t.Errorf("expected keep recent %d, got %d", 5, wrapper.KeepRecent())
	}
	if wrapper.RetryBase() != 100*time.Millisecond {
		t.Errorf("expected retry base %v, got %v", 100*time.Millisecond, wrapper.RetryBase())
	}

	// Test setter methods
	wrapper.SetModel("new-model")
	wrapper.SetEffort("low")
	wrapper.SetMaxOutputTokens(4096)
	wrapper.SetSystemPrompt("New system prompt")
	wrapper.SetContextWindow(16384)
	wrapper.SetCompactAt(0.9)
	wrapper.SetKeepRecent(10)
	wrapper.SetRetryBase(200 * time.Millisecond)

	if wrapper.Model() != "new-model" {
		t.Errorf("expected model %q, got %q", "new-model", wrapper.Model())
	}
	if wrapper.Effort() != "low" {
		t.Errorf("expected effort %q, got %q", "low", wrapper.Effort())
	}
	if wrapper.MaxOutputTokens() != 4096 {
		t.Errorf("expected max output tokens %d, got %d", 4096, wrapper.MaxOutputTokens())
	}
	if wrapper.SystemPrompt() != "New system prompt" {
		t.Errorf("expected system prompt %q, got %q", "New system prompt", wrapper.SystemPrompt())
	}
	if wrapper.ContextWindow() != 16384 {
		t.Errorf("expected context window %d, got %d", 16384, wrapper.ContextWindow())
	}
	if wrapper.CompactAt() != 0.9 {
		t.Errorf("expected compact at %f, got %f", 0.9, wrapper.CompactAt())
	}
	if wrapper.KeepRecent() != 10 {
		t.Errorf("expected keep recent %d, got %d", 10, wrapper.KeepRecent())
	}
	if wrapper.RetryBase() != 200*time.Millisecond {
		t.Errorf("expected retry base %v, got %v", 200*time.Millisecond, wrapper.RetryBase())
	}

	// Verify system prompt was recorded in context engine
	if wrapper.Engine().RecordCount() == 0 {
		t.Errorf("expected system prompt to be recorded in context engine")
	}

	systemRecords := wrapper.Engine().RecordsByType(TypeSystemPrompt)
	if len(systemRecords) == 0 {
		t.Errorf("expected at least one system prompt record")
	}
	if systemRecords[0].Content != "New system prompt" {
		t.Errorf("expected system prompt content %q, got %q", "New system prompt", systemRecords[0].Content)
	}
}

func TestRuntimeWrapperHistoryRecording(t *testing.T) {
	runtime := &agent.Runtime{}
	wrapper := NewRuntimeWrapper(runtime, "test-session")
	wrapper.Start(context.Background())
	defer wrapper.Stop()

	history := []agent.Message{
		{Role: "system", Content: "System prompt"},
		{Role: "user", Content: "User message"},
		{Role: "assistant", Content: "Assistant response"},
		{Role: "tool", Content: "Tool result", ToolCallID: "tool-123"},
	}

	wrapper.SetHistory(history)

	// Verify all messages were recorded
	if wrapper.Engine().RecordCount() != 4 {
		t.Errorf("expected 4 records, got %d", wrapper.Engine().RecordCount())
	}

	// Verify record types
	systemRecords := wrapper.Engine().RecordsByType(TypeSystemPrompt)
	if len(systemRecords) != 1 {
		t.Errorf("expected 1 system record, got %d", len(systemRecords))
	}

	userRecords := wrapper.Engine().RecordsByType(TypeUserMessage)
	if len(userRecords) != 1 {
		t.Errorf("expected 1 user record, got %d", len(userRecords))
	}

	assistantRecords := wrapper.Engine().RecordsByType(TypeAssistantMessage)
	if len(assistantRecords) != 1 {
		t.Errorf("expected 1 assistant record, got %d", len(assistantRecords))
	}

	toolRecords := wrapper.Engine().RecordsByType(TypeToolResult)
	if len(toolRecords) != 1 {
		t.Errorf("expected 1 tool record, got %d", len(toolRecords))
	}

	// Verify tool record source
	if toolRecords[0].Source.ToolName != "tool-123" {
		t.Errorf("expected tool name %q, got %q", "tool-123", toolRecords[0].Source.ToolName)
	}
}

func TestRuntimeWrapperNilRuntime(t *testing.T) {
	// Test that wrapper can handle nil runtime (for testing)
	// The wrapper should still have a working engine
	// Note: proxy methods will panic with nil runtime, but engine works
	wrapper := NewRuntimeWrapper(nil, "test-session")

	if wrapper.Engine() == nil {
		t.Errorf("expected non-nil engine even with nil runtime")
	}

	// Don't call proxy methods with nil runtime - they will panic
	// The engine is the key component that works independently
	if wrapper.Engine().SessionID() != "test-session" {
		t.Errorf("expected session ID %q, got %q", "test-session", wrapper.Engine().SessionID())
	}
}

func TestRuntimeWrapperContext(t *testing.T) {
	runtime := &agent.Runtime{}
	wrapper := NewRuntimeWrapper(runtime, "test-session")

	if wrapper.Context() != nil {
		t.Errorf("expected nil context before start")
	}

	wrapper.Start(context.Background())

	if wrapper.Context() == nil {
		t.Errorf("expected non-nil context after start")
	}
}

func TestRuntimeWrapperNilEngine(t *testing.T) {
	runtime := &agent.Runtime{}
	wrapper := NewRuntimeWrapper(runtime, "test-session")

	// Engine should never be nil
	if wrapper.Engine() == nil {
		t.Errorf("expected non-nil engine")
	}
}
