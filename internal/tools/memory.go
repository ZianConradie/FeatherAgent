package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/featheragent/featheragent/internal/agent"
)

// MemoryTool reads or mutates project-scoped memory on demand. It never
// injects memory into ordinary prompts.
type MemoryTool struct{ FS *FileSystem }

func (t *MemoryTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{Name: "memory", Description: "Read, write or append project memory at .featheragent/MEMORY.md. Memory is loaded only when this tool is called.", Parameters: json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["read","write","append"]},"content":{"type":"string"}},"required":["action"]}`)}
}

func (t *MemoryTool) Execute(ctx context.Context, raw json.RawMessage) (string, error) {
	return t.ExecuteWithEvents(ctx, raw, nil)
}

func (t *MemoryTool) ExecuteWithEvents(ctx context.Context, raw json.RawMessage, emit func(agent.ToolEvent) bool) (string, error) {
	var input struct {
		Action  string `json:"action"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if t.FS == nil {
		return "", errors.New("filesystem is required")
	}
	path, err := t.FS.resolve(filepath.Join(".featheragent", "MEMORY.md"))
	if err != nil {
		return "", err
	}
	unlock := t.FS.pathLock(path)
	defer unlock()
	switch input.Action {
	case "read":
		data, _, err := t.FS.readLocked(path)
		if errors.Is(err, os.ErrNotExist) {
			data = nil
		} else if err != nil {
			return "", err
		}
		content := string(data)
		if strings.TrimSpace(content) == "" {
			content = "(project memory is empty)"
		}
		_, maxOutput, _ := t.FS.limits()
		display, truncated := truncateText(content, maxOutput)
		if truncated {
			display += "\n[memory output truncated]"
		}
		if emit != nil {
			payload, _ := json.Marshal(map[string]any{"kind": "markdown", "path": path, "content": display})
			if !emit(agent.ToolEvent{Type: agent.EventToolArtifact, Data: payload}) {
				return "", ctx.Err()
			}
		}
		return fmt.Sprintf("path: %s\nbytes: %d\ntruncated: %t\n\n%s", path, len(data), truncated, display), nil
	case "write", "append":
		if !validText([]byte(input.Content)) {
			return "", errors.New("content must be valid UTF-8 text without NUL bytes")
		}
		maxFile, _, _ := t.FS.limits()
		var before []byte
		var expected *string
		data, hash, readErr := t.FS.readLocked(path)
		if readErr == nil {
			before = data
			expected = &hash
		} else if errors.Is(readErr, os.ErrNotExist) {
			empty := hashBytes(nil)
			expected = &empty
		} else {
			return "", readErr
		}
		after := input.Content
		if input.Action == "append" {
			after = string(before) + input.Content
			if len(before) > 0 && !strings.HasSuffix(string(before), "\n") && input.Content != "" {
				after = string(before) + "\n" + input.Content
			}
		}
		if int64(len(after)) > maxFile {
			return "", fmt.Errorf("memory exceeds %d-byte limit", maxFile)
		}
		if !validText([]byte(after)) {
			return "", errors.New("memory content is invalid UTF-8")
		}
		if err := atomicWrite(path, []byte(after), expected); err != nil {
			t.FS.invalidate(path)
			return "", err
		}
		t.FS.establishFull(path, []byte(after))
		diff := unifiedDiff(path, before, []byte(after))
		if emit != nil {
			payload, _ := json.Marshal(map[string]any{"kind": "diff", "path": path, "diff": diff, "content": after})
			if !emit(agent.ToolEvent{Type: agent.EventToolArtifact, Data: payload}) {
				return "", ctx.Err()
			}
		}
		_, maxOutput, _ := t.FS.limits()
		return fmt.Sprintf("memory %s: %s (%d bytes)\n%s", input.Action, path, len(after), compactDiff(diff, maxOutput)), nil
	default:
		return "", errors.New("action must be read, write or append")
	}
}
