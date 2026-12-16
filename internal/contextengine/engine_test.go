// Package contextengine provides a centralized context management foundation
// for FeatherAgent.
//
// This file contains tests for the context engine implementation.
package contextengine

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
)

func TestNewEngine(t *testing.T) {
	sessionID := "test-session-123"
	engine := New(sessionID)

	if engine.SessionID() != sessionID {
		t.Errorf("expected session ID %q, got %q", sessionID, engine.SessionID())
	}

	if engine.RecordCount() != 0 {
		t.Errorf("expected 0 records, got %d", engine.RecordCount())
	}

	if engine.TotalTokenEstimate() != 0 {
		t.Errorf("expected 0 token estimate, got %d", engine.TotalTokenEstimate())
	}
}

func TestRecordMessage(t *testing.T) {
	sessionID := "test-session-456"
	engine := New(sessionID)

	// Test system message
	systemMsg := "You are a helpful assistant."
	record := engine.RecordMessage("system", systemMsg, "", sessionID)
	if record.Type != TypeSystemPrompt {
		t.Errorf("expected type %q, got %q", TypeSystemPrompt, record.Type)
	}
	if record.Content != systemMsg {
		t.Errorf("expected content %q, got %q", systemMsg, record.Content)
	}
	if record.SessionID != sessionID {
		t.Errorf("expected session ID %q, got %q", sessionID, record.SessionID)
	}

	// Test user message
	userMsg := "Hello, how are you?"
	record = engine.RecordMessage("user", userMsg, "", sessionID)
	if record.Type != TypeUserMessage {
		t.Errorf("expected type %q, got %q", TypeUserMessage, record.Type)
	}

	// Test assistant message
	assistantMsg := "I'm doing well, thank you!"
	record = engine.RecordMessage("assistant", assistantMsg, "", sessionID)
	if record.Type != TypeAssistantMessage {
		t.Errorf("expected type %q, got %q", TypeAssistantMessage, record.Type)
	}

	// Test tool result message
	toolMsg := "File content: hello world"
	record = engine.RecordMessage("tool", toolMsg, "tool-123", sessionID)
	if record.Type != TypeToolResult {
		t.Errorf("expected type %q, got %q", TypeToolResult, record.Type)
	}
	if record.Source.ToolName != "tool-123" {
		t.Errorf("expected tool name %q, got %q", "tool-123", record.Source.ToolName)
	}

	// Verify record count
	if engine.RecordCount() != 4 {
		t.Errorf("expected 4 records, got %d", engine.RecordCount())
	}

	// Verify total token estimate is non-zero
	if engine.TotalTokenEstimate() == 0 {
		t.Errorf("expected non-zero token estimate")
	}
}

func TestRecordDirect(t *testing.T) {
	sessionID := "test-session-789"
	engine := New(sessionID)

	// Test direct record creation
	record := engine.Record(ContextRecord{
		Type:          TypeSkillIndex,
		Content:       "Skill index content",
		SessionID:     sessionID,
		Priority:      PriorityNormal,
		CreatedAt:     time.Now().UTC(),
		TokenEstimate: 10,
	})

	if record.ID == "" {
		t.Errorf("expected non-empty ID")
	}
	if record.Type != TypeSkillIndex {
		t.Errorf("expected type %q, got %q", TypeSkillIndex, record.Type)
	}
	if record.Content != "Skill index content" {
		t.Errorf("expected content %q, got %q", "Skill index content", record.Content)
	}

	// Verify record was added
	if engine.RecordCount() != 1 {
		t.Errorf("expected 1 record, got %d", engine.RecordCount())
	}
}

func TestRecordWithOptions(t *testing.T) {
	sessionID := "test-session-options"
	engine := New(sessionID)

	// Test with custom token estimate - create record with options applied
	record := engine.Record(ContextRecord{
		Type:          TypeUserMessage,
		Content:       "Custom message",
		SessionID:     sessionID,
		CreatedAt:     time.Now().UTC(),
		TokenEstimate: 100,
		Priority:      PriorityHigh,
	})

	if record.TokenEstimate != 100 {
		t.Errorf("expected token estimate 100, got %d", record.TokenEstimate)
	}
	if record.Priority != PriorityHigh {
		t.Errorf("expected priority %d, got %d", PriorityHigh, record.Priority)
	}
}

func TestRecordsByType(t *testing.T) {
	sessionID := "test-session-by-type"
	engine := New(sessionID)

	// Add records of different types
	engine.RecordMessage("system", "System prompt", "", sessionID)
	engine.RecordMessage("user", "User message 1", "", sessionID)
	engine.RecordMessage("assistant", "Assistant response", "", sessionID)
	engine.RecordMessage("user", "User message 2", "", sessionID)
	engine.RecordMessage("tool", "Tool result", "tool-1", sessionID)

	// Verify records by type
	systemRecords := engine.RecordsByType(TypeSystemPrompt)
	if len(systemRecords) != 1 {
		t.Errorf("expected 1 system record, got %d", len(systemRecords))
	}

	userRecords := engine.RecordsByType(TypeUserMessage)
	if len(userRecords) != 2 {
		t.Errorf("expected 2 user records, got %d", len(userRecords))
	}

	toolRecords := engine.RecordsByType(TypeToolResult)
	if len(toolRecords) != 1 {
		t.Errorf("expected 1 tool record, got %d", len(toolRecords))
	}

	// Verify tool record source
	if toolRecords[0].Source.ToolName != "tool-1" {
		t.Errorf("expected tool name %q, got %q", "tool-1", toolRecords[0].Source.ToolName)
	}
}

func TestSnapshot(t *testing.T) {
	sessionID := "test-session-snapshot"
	engine := New(sessionID)

	// Add some records
	engine.RecordMessage("system", "System prompt", "", sessionID)
	engine.RecordMessage("user", "User message", "", sessionID)

	snapshot := engine.Snapshot()

	if snapshot.SessionID != sessionID {
		t.Errorf("expected session ID %q, got %q", sessionID, snapshot.SessionID)
	}
	if len(snapshot.Records) != 2 {
		t.Errorf("expected 2 records in snapshot, got %d", len(snapshot.Records))
	}
	if snapshot.TotalTokens == 0 {
		t.Errorf("expected non-zero total tokens")
	}
	if snapshot.SnapshotAt.IsZero() {
		t.Errorf("expected non-zero snapshot timestamp")
	}
}

func TestReset(t *testing.T) {
	sessionID := "test-session-reset"
	engine := New(sessionID)

	// Add some records
	engine.RecordMessage("system", "System prompt", "", sessionID)
	engine.RecordMessage("user", "User message", "", sessionID)

	if engine.RecordCount() != 2 {
		t.Errorf("expected 2 records before reset, got %d", engine.RecordCount())
	}

	// Reset
	engine.Reset()

	if engine.RecordCount() != 0 {
		t.Errorf("expected 0 records after reset, got %d", engine.RecordCount())
	}

	if engine.TotalTokenEstimate() != 0 {
		t.Errorf("expected 0 token estimate after reset, got %d", engine.TotalTokenEstimate())
	}
}

func TestSessionIDIsolation(t *testing.T) {
	session1 := "session-1"
	session2 := "session-2"

	engine1 := New(session1)
	engine2 := New(session2)

	// Add records to each session
	engine1.RecordMessage("user", "Message for session 1", "", session1)
	engine2.RecordMessage("user", "Message for session 2", "", session2)

	// Verify isolation
	if engine1.RecordCount() != 1 {
		t.Errorf("expected 1 record in session 1, got %d", engine1.RecordCount())
	}
	if engine2.RecordCount() != 1 {
		t.Errorf("expected 1 record in session 2, got %d", engine2.RecordCount())
	}
}

func TestPriorityForType(t *testing.T) {
	tests := []struct {
		typ    RecordType
		expect Priority
	}{
		{TypeSystemPrompt, PriorityCritical},
		{TypeCompactedContext, PriorityHigh},
		{TypeToolCall, PriorityNormal},
		{TypeToolResult, PriorityNormal},
		{TypeUserMessage, PriorityNormal},
		{TypeAssistantMessage, PriorityNormal},
		{TypeSkillIndex, PriorityNormal},
		{TypeSubagentIndex, PriorityNormal},
		{TypeMCPIndex, PriorityNormal},
	}

	for _, tt := range tests {
		got := DefaultPriorityForType(tt.typ)
		if got != tt.expect {
			t.Errorf("DefaultPriorityForType(%q) = %d, want %d", tt.typ, got, tt.expect)
		}
	}
}

func TestTokenEstimateForType(t *testing.T) {
	content := "This is a test message with some content."

	tests := []struct {
		typ     RecordType
		content string
	}{
		{TypeSystemPrompt, content},
		{TypeToolResult, content + " " + content + " " + content}, // More verbose
		{TypeSkillIndex, content},
	}

	for _, tt := range tests {
		estimate := DefaultTokenEstimateForType(tt.typ, tt.content)
		if estimate <= 0 {
			t.Errorf("DefaultTokenEstimateForType(%q, %q) = %d, want > 0", tt.typ, tt.content, estimate)
		}
	}
}

func TestSourceForType(t *testing.T) {
	tests := []struct {
		typ             RecordType
		expectComponent string
	}{
		{TypeSystemPrompt, "runtime"},
		{TypeUserMessage, "runtime"},
		{TypeAssistantMessage, "runtime"},
		{TypeToolCall, "runtime"},
		{TypeToolResult, "runtime"},
		{TypeSkillIndex, "skills"},
		{TypeSubagentIndex, "subagents"},
		{TypeMCPIndex, "mcp"},
		{TypeCompactedContext, "compaction"},
	}

	for _, tt := range tests {
		source := DefaultSourceForType(tt.typ)
		if source.Component != tt.expectComponent {
			t.Errorf("DefaultSourceForType(%q).Component = %q, want %q", tt.typ, source.Component, tt.expectComponent)
		}
	}
}

func TestMessageRoleToRecordType(t *testing.T) {
	tests := []struct {
		role   string
		expect RecordType
	}{
		{"system", TypeSystemPrompt},
		{"user", TypeUserMessage},
		{"assistant", TypeAssistantMessage},
		{"tool", TypeToolResult},
		{"unknown", TypeUserMessage}, // Default
	}

	for _, tt := range tests {
		got := messageRoleToRecordType(tt.role)
		if got != tt.expect {
			t.Errorf("messageRoleToRecordType(%q) = %q, want %q", tt.role, got, tt.expect)
		}
	}
}

func TestContextIDGenerator(t *testing.T) {
	generator := NewContextIDGenerator("test-session-idgen")

	id1 := generator.Next()
	id2 := generator.Next()
	id3 := generator.Next()

	if id1 == "" || id2 == "" || id3 == "" {
		t.Errorf("expected non-empty IDs")
	}

	if id1 == id2 || id1 == id3 || id2 == id3 {
		t.Errorf("expected unique IDs")
	}

	// Verify ID format: "<sessionID>:<monotonic>"
	if id1[:len("test-session-idgen:")] != "test-session-idgen:" {
		t.Errorf("expected ID to start with session ID prefix")
	}

	if generator.SessionID() != "test-session-idgen" {
		t.Errorf("expected session ID %q, got %q", "test-session-idgen", generator.SessionID())
	}
}

func TestValidateRecord(t *testing.T) {
	validRecord := ContextRecord{
		ID:            "test-id",
		Type:          TypeUserMessage,
		Content:       "Test content",
		SessionID:     "test-session",
		CreatedAt:     time.Now().UTC(),
		TokenEstimate: 10,
		Priority:      PriorityNormal,
		Source:        SourceInfo{Component: "runtime"},
	}

	if err := ValidateRecord(validRecord); err != nil {
		t.Errorf("expected no error for valid record, got %v", err)
	}

	invalidTests := []struct {
		name   string
		record ContextRecord
	}{
		{"empty ID", ContextRecord{
			ID:        "",
			Type:      TypeUserMessage,
			SessionID: "test-session",
			CreatedAt: time.Now().UTC(),
		}},
		{"empty session ID", ContextRecord{
			ID:        "test-id",
			Type:      TypeUserMessage,
			SessionID: "",
			CreatedAt: time.Now().UTC(),
		}},
		{"empty type", ContextRecord{
			ID:        "test-id",
			Type:      "",
			SessionID: "test-session",
			CreatedAt: time.Now().UTC(),
		}},
		{"zero created at", ContextRecord{
			ID:        "test-id",
			Type:      TypeUserMessage,
			SessionID: "test-session",
			CreatedAt: time.Time{},
		}},
	}

	for _, tt := range invalidTests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateRecord(tt.record)
			if err == nil {
				t.Errorf("expected error for invalid record")
			}
		})
	}
}

func TestValidateRecordJSON(t *testing.T) {
	validJSON := ContextRecordJSON{
		ID:            "test-id",
		Type:          TypeUserMessage,
		Content:       "Test content",
		SessionID:     "test-session",
		CreatedAt:     time.Now().UTC(),
		TokenEstimate: 10,
		Priority:      PriorityNormal,
		Source:        SourceInfo{Component: "runtime"},
	}

	if err := ValidateRecordJSON(validJSON); err != nil {
		t.Errorf("expected no error for valid JSON, got %v", err)
	}

	invalidTests := []struct {
		name string
		json ContextRecordJSON
	}{
		{"empty ID", ContextRecordJSON{
			ID:        "",
			Type:      TypeUserMessage,
			SessionID: "test-session",
			CreatedAt: time.Now().UTC(),
		}},
		{"empty session ID", ContextRecordJSON{
			ID:        "test-id",
			Type:      TypeUserMessage,
			SessionID: "",
			CreatedAt: time.Now().UTC(),
		}},
		{"empty type", ContextRecordJSON{
			ID:        "test-id",
			Type:      "",
			SessionID: "test-session",
			CreatedAt: time.Now().UTC(),
		}},
		{"zero created at", ContextRecordJSON{
			ID:        "test-id",
			Type:      TypeUserMessage,
			SessionID: "test-session",
			CreatedAt: time.Time{},
		}},
	}

	for _, tt := range invalidTests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateRecordJSON(tt.json)
			if err == nil {
				t.Errorf("expected error for invalid JSON")
			}
		})
	}
}

func TestToJSON(t *testing.T) {
	record := ContextRecord{
		ID:            "test-id",
		Type:          TypeUserMessage,
		Content:       "Test content",
		SessionID:     "test-session",
		CreatedAt:     time.Now().UTC().Add(-time.Hour),
		TokenEstimate: 10,
		Priority:      PriorityHigh,
		Source:        SourceInfo{Component: "runtime", ToolName: "test-tool", Descriptor: "test descriptor"},
	}

	json := record.ToJSON()

	if json.ID != record.ID {
		t.Errorf("expected ID %q, got %q", record.ID, json.ID)
	}
	if json.Type != record.Type {
		t.Errorf("expected type %q, got %q", record.Type, json.Type)
	}
	if json.Content != record.Content {
		t.Errorf("expected content %q, got %q", record.Content, json.Content)
	}
	if json.SessionID != record.SessionID {
		t.Errorf("expected session ID %q, got %q", record.SessionID, json.SessionID)
	}
	if json.TokenEstimate != record.TokenEstimate {
		t.Errorf("expected token estimate %d, got %d", record.TokenEstimate, json.TokenEstimate)
	}
	if json.Priority != record.Priority {
		t.Errorf("expected priority %d, got %d", record.Priority, json.Priority)
	}
	if json.Source.Component != record.Source.Component {
		t.Errorf("expected source component %q, got %q", record.Source.Component, json.Source.Component)
	}
	if json.Source.ToolName != record.Source.ToolName {
		t.Errorf("expected source tool name %q, got %q", record.Source.ToolName, json.Source.ToolName)
	}
	if json.Source.Descriptor != record.Source.Descriptor {
		t.Errorf("expected source descriptor %q, got %q", record.Source.Descriptor, json.Source.Descriptor)
	}
}

func TestFromJSON(t *testing.T) {
	json := ContextRecordJSON{
		ID:            "test-id",
		Type:          TypeUserMessage,
		Content:       "Test content",
		SessionID:     "test-session",
		CreatedAt:     time.Now().UTC().Add(-time.Hour),
		TokenEstimate: 10,
		Priority:      PriorityHigh,
		Source:        SourceInfo{Component: "runtime", ToolName: "test-tool", Descriptor: "test descriptor"},
	}

	record := FromJSON(json)

	if record.ID != json.ID {
		t.Errorf("expected ID %q, got %q", json.ID, record.ID)
	}
	if record.Type != json.Type {
		t.Errorf("expected type %q, got %q", json.Type, record.Type)
	}
	if record.Content != json.Content {
		t.Errorf("expected content %q, got %q", json.Content, record.Content)
	}
	if record.SessionID != json.SessionID {
		t.Errorf("expected session ID %q, got %q", json.SessionID, record.SessionID)
	}
	if record.TokenEstimate != json.TokenEstimate {
		t.Errorf("expected token estimate %d, got %d", json.TokenEstimate, record.TokenEstimate)
	}
	if record.Priority != json.Priority {
		t.Errorf("expected priority %d, got %d", json.Priority, record.Priority)
	}
}

func TestMarshalBinary(t *testing.T) {
	record := ContextRecord{
		ID:        "test-id",
		Type:      TypeUserMessage,
		Content:   "Test content",
		SessionID: "test-session",
		CreatedAt: time.Now().UTC(),
	}

	data, err := record.MarshalBinary()
	if err != nil {
		t.Errorf("expected no error, got %v", err)
	}

	var unmarshaled ContextRecord
	if err := unmarshaled.UnmarshalBinary(data); err != nil {
		t.Errorf("expected no error, got %v", err)
	}

	if unmarshaled.ID != record.ID {
		t.Errorf("expected ID %q, got %q", record.ID, unmarshaled.ID)
	}
	if unmarshaled.Type != record.Type {
		t.Errorf("expected type %q, got %q", record.Type, unmarshaled.Type)
	}
	if unmarshaled.Content != record.Content {
		t.Errorf("expected content %q, got %q", record.Content, unmarshaled.Content)
	}
	if unmarshaled.SessionID != record.SessionID {
		t.Errorf("expected session ID %q, got %q", record.SessionID, unmarshaled.SessionID)
	}
}

func TestAssembleRequestIsPassThrough(t *testing.T) {
	engine := New("test-session-assemble")
	ctx := context.Background()
	tools := []agent.ToolSpec{
		{Name: "read_file", Description: "Read a file", Parameters: json.RawMessage(`{"type":"object"}`)},
		{Name: "terminal", Description: "Run a command", Parameters: json.RawMessage(`{"type":"object"}`)},
	}
	request := agent.Request{
		Model:           "model-1",
		Effort:          "medium",
		Messages:        []agent.Message{{Role: "user", Content: "hello"}},
		Tools:           tools,
		MaxOutputTokens: 512,
	}
	assembled, err := engine.AssembleRequest(ctx, request)
	if err != nil {
		t.Fatalf("assemble request: %v", err)
	}
	if assembled.Model != request.Model || assembled.Effort != request.Effort || assembled.MaxOutputTokens != request.MaxOutputTokens {
		t.Fatalf("assembler changed provider settings: %+v", assembled)
	}
	if len(assembled.Messages) != 1 || assembled.Messages[0].Content != "hello" {
		t.Fatalf("assembler changed messages: %+v", assembled.Messages)
	}
	if len(assembled.Tools) != len(tools) {
		t.Fatalf("assembler changed tool count: got %d want %d", len(assembled.Tools), len(tools))
	}
	for i, spec := range assembled.Tools {
		if spec.Name != tools[i].Name || string(spec.Parameters) != string(tools[i].Parameters) {
			t.Fatalf("assembler rewrote tool %q", spec.Name)
		}
	}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := engine.AssembleRequest(cancelled, request); err == nil {
		t.Fatal("assembler ignored cancellation")
	}
}

func TestProviderRequestContextPassThrough(t *testing.T) {
	sessionID := "test-session-provider"
	engine := New(sessionID)

	// Add some records
	engine.RecordMessage("system", "System prompt", "", sessionID)
	engine.RecordMessage("user", "User message", "", sessionID)

	// Create a provider request context
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	req, err := engine.ProviderRequestContext(ctx, "model-1", "medium", []agent.Message{
		{Role: "system", Content: "System prompt"},
		{Role: "user", Content: "User message"},
	}, []agent.ToolSpec{
		{Name: "read_file", Description: "Read a file", Parameters: json.RawMessage(`{"type":"object"}`)},
	}, 1024)

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	// Verify pass-through behavior: messages and tools should be unchanged
	if len(req.Messages) != 2 {
		t.Errorf("expected 2 messages, got %d", len(req.Messages))
	}
	if req.Messages[0].Role != "system" {
		t.Errorf("expected first message role %q, got %q", "system", req.Messages[0].Role)
	}
	if req.Messages[0].Content != "System prompt" {
		t.Errorf("expected first message content %q, got %q", "System prompt", req.Messages[0].Content)
	}
	if req.Messages[1].Role != "user" {
		t.Errorf("expected second message role %q, got %q", "user", req.Messages[1].Role)
	}
	if req.Messages[1].Content != "User message" {
		t.Errorf("expected second message content %q, got %q", "User message", req.Messages[1].Content)
	}

	// Verify tools are unchanged
	if len(req.Tools) != 1 {
		t.Errorf("expected 1 tool, got %d", len(req.Tools))
	}
	if req.Tools[0].Name != "read_file" {
		t.Errorf("expected tool name %q, got %q", "read_file", req.Tools[0].Name)
	}

	// Verify model and effort are passed through
	if req.Model != "model-1" {
		t.Errorf("expected model %q, got %q", "model-1", req.Model)
	}
	if req.Effort != "medium" {
		t.Errorf("expected effort %q, got %q", "medium", req.Effort)
	}
	if req.MaxOutputTokens != 1024 {
		t.Errorf("expected max output tokens %d, got %d", 1024, req.MaxOutputTokens)
	}

	// Verify snapshot is attached
	if req.ContextSnapshot.SessionID != sessionID {
		t.Errorf("expected snapshot session ID %q, got %q", sessionID, req.ContextSnapshot.SessionID)
	}
	if req.ContextSnapshot.TotalTokens == 0 {
		t.Errorf("expected non-zero total tokens in snapshot")
	}
	if req.RecordCount != 2 {
		t.Errorf("expected record count %d, got %d", 2, req.RecordCount)
	}
}

func TestProviderRequestContextCancelled(t *testing.T) {
	sessionID := "test-session-cancelled"
	engine := New(sessionID)

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancel immediately

	_, err := engine.ProviderRequestContext(ctx, "model-1", "medium", nil, nil, 1024)

	if err == nil {
		t.Errorf("expected error for cancelled context")
	}
}

func TestConcurrentRecord(t *testing.T) {
	sessionID := "test-session-concurrent"
	engine := New(sessionID)

	done := make(chan struct{})
	for i := 0; i < 10; i++ {
		go func(i int) {
			for j := 0; j < 100; j++ {
				engine.RecordMessage("user", "Message "+string(rune('a'+i))+string(rune('0'+j%10)), "", sessionID)
			}
			done <- struct{}{}
		}(i)
	}

	for i := 0; i < 10; i++ {
		<-done
	}

	if engine.RecordCount() != 1000 {
		t.Errorf("expected 1000 records, got %d", engine.RecordCount())
	}

	// Verify we can still query records
	if len(engine.RecordsByType(TypeUserMessage)) != 1000 {
		t.Errorf("expected 1000 user records, got %d", len(engine.RecordsByType(TypeUserMessage)))
	}
}
