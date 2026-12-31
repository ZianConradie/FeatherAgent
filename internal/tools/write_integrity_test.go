package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
)

func newWriteIntegrityFS(t *testing.T) *FileSystem {
	t.Helper()
	fs, err := NewFileSystem(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return fs
}

func writeFileArgs(t *testing.T, path, content string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"path": path, "content": content})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func assertWriteResult(t *testing.T, result, action, path string, content []byte) {
	t.Helper()
	hash := sha256Hex(content)
	want := fmt.Sprintf("%s %s (%d bytes; SHA-256 %s)", action, path, len(content), hash)
	if !strings.HasPrefix(result, want+"\n") {
		t.Fatalf("write result header mismatch:\n got: %q\nwant prefix: %q", result, want)
	}
}

func decodeWriteArtifact(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("decode artifact: %v (%s)", err, raw)
	}
	return payload
}

func TestWriteFileExactByteRoundTripCases(t *testing.T) {
	cases := []struct {
		name    string
		content string
	}{
		{name: "ascii_simple", content: "hello world\nsecond line\n"},
		{name: "utf8_multibyte", content: "héllo — 世界 🚀 👩🏽‍💻\nΕλληνικά\nالعربية\nnaïve café\n"},
		{name: "crlf_and_mixed_newlines", content: "line1\r\nline2\r\nline3\nline4\rline5\n\r\n"},
		{name: "empty", content: ""},
		{name: "whitespace_only", content: " \t\n\r\n  \n\t"},
		{name: "single_newline", content: "\n"},
		{name: "no_trailing_newline", content: "first\nsecond"},
		{name: "markdown_and_quotes", content: "```python\nprint('quoted \" text \\\\ path')\n```\n\n{\"path\": \"C:\\\\tmp\\\\a\", \"text\": \"line\\n\"}\n"},
		{name: "json_escapes_preserved", content: "literal \\u00e9 stays escaped\\nnot a newline\r\nreal\tline\n"},
		{name: "combining_and_rtl", content: "e\u0301 a\u0308 \u202eabc\u202c \u200d\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fs := newWriteIntegrityFS(t)
			write := &WriteFileTool{FS: fs}
			raw := writeFileArgs(t, tc.name+".txt", tc.content)

			var artifact json.RawMessage
			result, err := write.ExecuteWithEvents(context.Background(), raw, func(event agent.ToolEvent) bool {
				if event.Type == agent.EventToolArtifact {
					artifact = append(json.RawMessage(nil), event.Data...)
				}
				return true
			})
			if err != nil {
				t.Fatalf("write failed: %v", err)
			}
			path, err := fs.resolve(tc.name + ".txt")
			if err != nil {
				t.Fatal(err)
			}
			disk, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(disk) != tc.content {
				t.Fatalf("disk bytes changed:\n got %x\nwant %x", disk, []byte(tc.content))
			}
			if len(disk) != len([]byte(tc.content)) {
				t.Fatalf("disk size = %d, want %d", len(disk), len([]byte(tc.content)))
			}
			assertWriteResult(t, result, "created", path, []byte(tc.content))
			if artifact == nil {
				t.Fatal("missing tool artifact event")
			}
			payload := decodeWriteArtifact(t, artifact)
			if payload["path"] != path || payload["created"] != true {
				t.Fatalf("artifact identity mismatch: %+v", payload)
			}
			if int(payload["bytes"].(float64)) != len([]byte(tc.content)) {
				t.Fatalf("artifact bytes = %v, want %d", payload["bytes"], len([]byte(tc.content)))
			}
			if payload["sha256"] != sha256Hex([]byte(tc.content)) {
				t.Fatalf("artifact sha256 = %v, want %s", payload["sha256"], sha256Hex([]byte(tc.content)))
			}
		})
	}
}

func TestWriteFileOverwritePreservesExactBytes(t *testing.T) {
	fs := newWriteIntegrityFS(t)
	read := &ReadFileTool{FS: fs}
	write := &WriteFileTool{FS: fs}
	initial := "original\r\ncontent\n"
	if _, err := write.Execute(context.Background(), writeFileArgs(t, "overwrite.txt", initial)); err != nil {
		t.Fatal(err)
	}
	if _, err := read.Execute(context.Background(), json.RawMessage(`{"path":"overwrite.txt"}`)); err != nil {
		t.Fatal(err)
	}
	replacement := "untouched 世界 🚀\r\n\r\nfinal line without newline"
	var artifact json.RawMessage
	result, err := write.ExecuteWithEvents(context.Background(), writeFileArgs(t, "overwrite.txt", replacement), func(event agent.ToolEvent) bool {
		if event.Type == agent.EventToolArtifact {
			artifact = append(json.RawMessage(nil), event.Data...)
		}
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	path, err := fs.resolve("overwrite.txt")
	if err != nil {
		t.Fatal(err)
	}
	disk, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(disk) != replacement {
		t.Fatalf("overwrite changed bytes: got %q want %q", disk, replacement)
	}
	assertWriteResult(t, result, "overwrote", path, []byte(replacement))
	payload := decodeWriteArtifact(t, artifact)
	if payload["created"] != false || int(payload["bytes"].(float64)) != len([]byte(replacement)) || payload["sha256"] != sha256Hex([]byte(replacement)) {
		t.Fatalf("overwrite artifact mismatch: %+v", payload)
	}

	// Reading the overwritten content then replacing it with an empty file must
	// also preserve a zero-byte file exactly.
	if _, err := read.Execute(context.Background(), json.RawMessage(`{"path":"overwrite.txt"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := write.Execute(context.Background(), writeFileArgs(t, "overwrite.txt", "")); err != nil {
		t.Fatal(err)
	}
	disk, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(disk) != 0 {
		t.Fatalf("empty overwrite left %d bytes", len(disk))
	}
}

func TestWriteFileConfiguredLimitBoundary(t *testing.T) {
	fs := newWriteIntegrityFS(t)
	fs.MaxFileBytes = 4096
	fs.MaxOutputBytes = 128
	write := &WriteFileTool{FS: fs}

	// Exactly at the limit, including multi-byte UTF-8 (2048 * 2 bytes).
	exact := strings.Repeat("é", int(fs.MaxFileBytes/2))
	if len([]byte(exact)) != int(fs.MaxFileBytes) {
		t.Fatalf("test setup: %d bytes", len([]byte(exact)))
	}
	result, err := write.Execute(context.Background(), writeFileArgs(t, "exact.txt", exact))
	if err != nil {
		t.Fatalf("write at exact limit failed: %v", err)
	}
	path, _ := fs.resolve("exact.txt")
	disk, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(disk) != exact {
		t.Fatal("exact-limit file content changed")
	}
	assertWriteResult(t, result, "created", path, []byte(exact))
	if !strings.Contains(result, "[diff truncated]") {
		t.Fatalf("expected bounded diff in result, got %q", result)
	}

	// One byte over the limit is rejected even though the character count is
	// below the limit.
	over := exact + "a"
	raw := writeFileArgs(t, "over.txt", over)
	if _, err := write.Execute(context.Background(), raw); err == nil || !strings.Contains(err.Error(), "content exceeds 4096-byte limit") {
		t.Fatalf("over-limit error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(fs.WorkDir, "over.txt")); !os.IsNotExist(err) {
		t.Fatalf("over-limit write created a file (err=%v)", err)
	}

	// The byte length, not rune length, is enforced for multi-byte content.
	fs.MaxFileBytes = 16
	overRunes := strings.Repeat("界", 6) // 6 runes, 18 bytes
	if _, err := write.Execute(context.Background(), writeFileArgs(t, "over-utf8.txt", overRunes)); err == nil || !strings.Contains(err.Error(), "content exceeds 16-byte limit") {
		t.Fatalf("multi-byte over-limit error = %v", err)
	}
	fits := strings.Repeat("界", 5) // 15 bytes
	if _, err := write.Execute(context.Background(), writeFileArgs(t, "fits-utf8.txt", fits)); err != nil {
		t.Fatalf("multi-byte within limit failed: %v", err)
	}
	disk, err = os.ReadFile(filepath.Join(fs.WorkDir, "fits-utf8.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(disk) != fits {
		t.Fatal("multi-byte within-limit content changed")
	}
}

func TestWriteFileRejectsInvalidContentWithoutTouchingDisk(t *testing.T) {
	fs := newWriteIntegrityFS(t)
	write := &WriteFileTool{FS: fs}
	cases := []struct {
		name    string
		content string
		wantErr string
	}{
		{name: "nul.txt", content: "before\x00after", wantErr: "valid UTF-8 text without NUL"},
		{name: "numbered.txt", content: "1 | package main\n2 | func main() {}\n", wantErr: "line-numbered read_file output"},
	}
	for _, tc := range cases {
		if _, err := write.Execute(context.Background(), writeFileArgs(t, tc.name, tc.content)); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Fatalf("%s: error = %v, want %q", tc.name, err, tc.wantErr)
		}
		if _, err := os.Stat(filepath.Join(fs.WorkDir, tc.name)); !os.IsNotExist(err) {
			t.Fatalf("%s: rejected write created a file (err=%v)", tc.name, err)
		}
	}
}

func TestWriteFileLargeMarkerRoundTripAndBoundedOutput(t *testing.T) {
	fs := newWriteIntegrityFS(t)
	fs.MaxOutputBytes = 256 // tool result diff is truncated, disk must not be.
	write := &WriteFileTool{FS: fs}

	var b strings.Builder
	line := "MARKER-%05d: the quick brown fox 世界 🚀 jumps over the lazy dog\r\n"
	for i := 0; b.Len() < 1<<20; i++ {
		fmt.Fprintf(&b, line, i)
	}
	content := b.String()
	raw := writeFileArgs(t, "marker.txt", content)
	result, err := write.Execute(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	path, _ := fs.resolve("marker.txt")
	disk, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(disk) != len(content) || string(disk) != content {
		t.Fatalf("large marker changed: disk=%d bytes want=%d bytes equal=%v", len(disk), len(content), string(disk) == content)
	}
	assertWriteResult(t, result, "created", path, []byte(content))
	if !strings.Contains(result, "[diff truncated]") {
		t.Fatal("expected diff to be bounded in tool result")
	}
	if len(result) > len(content)/4 {
		t.Fatalf("tool result unexpectedly large: %d bytes for %d-byte file", len(result), len(content))
	}
}
