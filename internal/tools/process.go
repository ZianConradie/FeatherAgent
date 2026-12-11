package tools

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
)

type ProcessTool struct{ Manager *ProcessManager }

func (t *ProcessTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{Name: "process", Description: "Manage processes. Retrieve full output with action=log, process_id, offset and limit.", Parameters: json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["list","poll","log","wait","write","submit","close","resize","kill","handoff"]},"process_id":{"type":"string"},"data":{"type":"string"},"timeout":{"type":"integer"},"offset":{"type":"integer"},"limit":{"type":"integer"}},"required":["action"]}`)}
}

func (t *ProcessTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var in struct {
		Action  string `json:"action"`
		ID      string `json:"process_id"`
		Data    string `json:"data"`
		Timeout int    `json:"timeout"`
		Offset  int    `json:"offset"`
		Limit   int    `json:"limit"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return "", err
	}
	m := t.Manager
	if m == nil {
		return "", errors.New("process manager is required")
	}
	if in.Action == "list" {
		return m.list(), nil
	}
	switch in.Action {
	case "poll", "log", "wait", "write", "submit", "close", "resize", "kill", "handoff":
	default:
		return "", fmt.Errorf("unsupported process action %q", in.Action)
	}
	entry, err := m.lookup(in.ID)
	if err != nil {
		return "", err
	}
	switch in.Action {
	case "poll":
		return m.poll(entry), nil
	case "log":
		return m.log(entry, in.Offset, in.Limit)
	case "wait":
		if in.Timeout == 0 {
			in.Timeout = 120
		}
		if in.Timeout < 1 || in.Timeout > 86400 {
			return "", errors.New("timeout must be between 1 and 86400 seconds")
		}
		timer := time.NewTimer(time.Duration(in.Timeout) * time.Second)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return m.waitResult(entry, "wait cancelled"), ctx.Err()
		case <-entry.done:
			return m.waitResult(entry, ""), nil
		case <-timer.C:
			return m.waitResult(entry, "wait timed out"), nil
		}
	case "resize":
		var dims struct {
			Width  int `json:"width"`
			Height int `json:"height"`
		}
		if err := json.Unmarshal(args, &dims); err != nil {
			return "", err
		}
		rp, ok := entry.process.(interface{ Resize(int, int) error })
		if !ok {
			return "", errors.New("process does not support resizing")
		}
		if dims.Width < 1 || dims.Height < 1 || dims.Width > 32767 || dims.Height > 32767 {
			return "", errors.New("resize dimensions out of range")
		}
		return "resized process " + entry.id, rp.Resize(dims.Width, dims.Height)
	case "write", "submit":
		entry.stdinMu.Lock()
		defer entry.stdinMu.Unlock()
		if entry.stdin == nil || m.isDone(entry) {
			return "", errors.New("process stdin is closed")
		}
		data := in.Data
		if in.Action == "submit" {
			data += "\n"
		}
		if _, err := entry.stdin.Write([]byte(data)); err != nil {
			return "", err
		}
		return fmt.Sprintf("wrote %d bytes to %s", len(data), entry.id), nil
	case "close":
		entry.stdinMu.Lock()
		defer entry.stdinMu.Unlock()
		if entry.stdin == nil {
			return "stdin already closed", nil
		}
		stdin := entry.stdin
		entry.stdin = nil
		return "stdin closed", stdin.Close()
	case "kill":
		if m.isDone(entry) {
			return m.status(entry), nil
		}
		if err := entry.process.Cancel(); err != nil {
			return "", err
		}
		if entry.cancel != nil {
			entry.cancel()
		}
		return "sent kill signal to " + entry.id, nil
	case "handoff":
		if strings.TrimSpace(in.Data) == "" {
			return "", errors.New("handoff data must describe process purpose")
		}
		if err := m.handoff(entry, in.Data); err != nil {
			return "", err
		}
		return "process handed off: " + entry.id, nil
	default:
		return "", fmt.Errorf("unsupported process action %q", in.Action)
	}
}

func (m *ProcessManager) list() string {
	m.mu.Lock()
	items := make([]*processEntry, 0, len(m.items))
	for _, entry := range m.items {
		items = append(items, entry)
	}
	m.mu.Unlock()
	if len(items) == 0 {
		return "no background processes"
	}
	sort.Slice(items, func(i, j int) bool { return items[i].started.Before(items[j].started) })
	var b strings.Builder
	for _, entry := range items {
		entry.mu.Lock()
		purpose := entry.purpose
		entry.mu.Unlock()
		fmt.Fprintf(&b, "%s\t%s\t%s\t%s\t%s\n", entry.id, m.status(entry), entry.started.Format(time.RFC3339), entry.command, purpose)
	}
	return strings.TrimRight(b.String(), "\n")
}

func (m *ProcessManager) status(entry *processEntry) string {
	select {
	case <-entry.done:
		entry.mu.Lock()
		defer entry.mu.Unlock()
		if entry.err != nil {
			return fmt.Sprintf("completed (exit %d)", entry.exitCode)
		}
		return "completed"
	default:
		return "running"
	}
}

func (m *ProcessManager) isDone(entry *processEntry) bool {
	select {
	case <-entry.done:
		return true
	default:
		return false
	}
}

func (m *ProcessManager) poll(entry *processEntry) string {
	entry.mu.Lock()
	offset := entry.pollOffset
	data, next, err := entry.output.ReadAt(offset, maxModelOutputBytes)
	if err == nil {
		entry.pollOffset = next
	}
	entry.mu.Unlock()
	if err != nil {
		return fmt.Sprintf("process_id: %s\noutput_error: %v", entry.id, err)
	}
	return fmt.Sprintf("process_id: %s\nstatus: %s\noffset: %d\nnext_offset: %d\n%s", entry.id, m.status(entry), offset, next, string(data))
}

func (m *ProcessManager) waitResult(entry *processEntry, note string) string {
	data, _, err := entry.output.ReadAt(0, maxModelOutputBytes)
	if err != nil {
		data = []byte("output_error: " + err.Error())
	}
	truncated := entry.output.Truncated()
	modelLimited := entry.output.Size() > int64(maxModelOutputBytes)
	result := fmt.Sprintf("process_id: %s\nstatus: %s\noutput_bytes: %d\ntruncated: %t\noutput_file: %s\n%s", entry.id, m.status(entry), entry.output.Size(), truncated, entry.output.Path(), string(data))
	if modelLimited {
		result += fmt.Sprintf("\n[output limited to first %d KiB; use log with offset for complete output]", maxModelOutputBytes>>10)
	} else if truncated {
		result += "\n[output limited to first 4 MiB; use log pages or the output_file for complete output]"
	}
	if note != "" {
		result += "\n" + note
	}
	return result
}

func (m *ProcessManager) log(entry *processEntry, offset, limit int) (string, error) {
	if offset < 0 {
		return "", errors.New("invalid offset: must be non-negative")
	}
	if limit == 0 {
		limit = 200
	}
	if limit < 1 || limit > 10000 {
		return "", errors.New("invalid limit: must be between 1 and 10000")
	}
	file, err := os.Open(entry.output.Path())
	if err != nil {
		return "", err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), maxProcessOutput)
	lines := make([]string, 0, limit)
	lineNo, selectedBytes := 0, 0
	outputLimited := false
	for scanner.Scan() {
		line := scanner.Text()
		if lineNo >= offset && len(lines) < limit && !outputLimited {
			if selectedBytes+len(line)+1 > maxModelOutputBytes {
				outputLimited = true
				// Never return an empty page for one oversized line: including it
				// advances next_offset instead of trapping the caller.
				if len(lines) == 0 {
					lines = append(lines, line)
					selectedBytes += len(line) + 1
				}
			} else {
				lines = append(lines, line)
				selectedBytes += len(line) + 1
			}
		}
		lineNo++
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	if offset > lineNo {
		offset = lineNo
	}
	end := offset + len(lines)
	var b strings.Builder
	fmt.Fprintf(&b, "offset: %d\nnext_offset: %d\ntruncated: %t\n", offset, end, end < lineNo || outputLimited)
	for _, line := range lines {
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n"), nil
}
