package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
)

type readCapture struct {
	output   string
	artifact map[string]any
	original string
}

func readWithArtifact(t *testing.T, fs *FileSystem, args string) readCapture {
	t.Helper()
	tool := &ReadFileTool{FS: fs}
	var capture readCapture
	out, err := tool.ExecuteWithEvents(context.Background(), json.RawMessage(args), func(event agent.ToolEvent) bool {
		if event.Type == agent.EventToolArtifact {
			capture.original = event.OriginalOutput
			if err := json.Unmarshal(event.Data, &capture.artifact); err != nil {
				t.Fatalf("decode artifact: %v", err)
			}
		}
		return true
	})
	if err != nil {
		t.Fatalf("read_file %s: %v", args, err)
	}
	capture.output = out
	return capture
}

func writeFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
}

func applyUnifiedDiff(t *testing.T, oldContent, diff string) string {
	t.Helper()
	oldTrailing := strings.HasSuffix(oldContent, "\n")
	oldLines := strings.Split(strings.TrimSuffix(oldContent, "\n"), "\n")
	if oldContent == "" {
		oldLines = nil
	}
	diffLines := strings.Split(diff, "\n")
	var out []string
	oldIndex := 0
	i := 0
	for i < len(diffLines) && !strings.HasPrefix(diffLines[i], "@@ ") {
		i++
	}
	for i < len(diffLines) {
		header := diffLines[i]
		i++
		fields := strings.Fields(header)
		if len(fields) < 3 {
			t.Fatalf("invalid hunk header %q", header)
		}
		oldSpec := strings.TrimPrefix(fields[1], "-")
		oldStart, err := strconv.Atoi(strings.Split(oldSpec, ",")[0])
		if err != nil {
			t.Fatalf("invalid hunk old range %q", header)
		}
		target := oldStart - 1
		if target < 0 {
			target = 0
		}
		for oldIndex < target && oldIndex < len(oldLines) {
			out = append(out, oldLines[oldIndex])
			oldIndex++
		}
		for i < len(diffLines) && !strings.HasPrefix(diffLines[i], "@@ ") {
			line := diffLines[i]
			i++
			if line == "" || strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ ") {
				continue
			}
			switch line[0] {
			case ' ':
				if oldIndex >= len(oldLines) || oldLines[oldIndex] != line[1:] {
					t.Fatalf("diff context mismatch at old line %d: %q", oldIndex+1, line[1:])
				}
				out = append(out, line[1:])
				oldIndex++
			case '-':
				if oldIndex >= len(oldLines) || oldLines[oldIndex] != line[1:] {
					t.Fatalf("diff delete mismatch at old line %d: %q", oldIndex+1, line[1:])
				}
				oldIndex++
			case '+':
				out = append(out, line[1:])
			}
		}
	}
	for oldIndex < len(oldLines) {
		out = append(out, oldLines[oldIndex])
		oldIndex++
	}
	result := strings.Join(out, "\n")
	if oldTrailing && result != "" {
		result += "\n"
	}
	return result
}

func extractDiffAndPath(t *testing.T, output string) (string, string) {
	t.Helper()
	lines := strings.Split(output, "\n")
	idx := -1
	path := ""
	for i, line := range lines {
		if strings.HasPrefix(line, "path: ") {
			path = strings.TrimPrefix(line, "path: ")
		}
		if line == "diff:" {
			idx = i + 1
			break
		}
	}
	if idx < 0 {
		t.Fatalf("output has no diff section:\n%s", output)
	}
	return strings.Join(lines[idx:], "\n"), path
}

func numberedLines(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		b.WriteString("stable line ")
		b.WriteString(strconv.Itoa(i))
		b.WriteByte('\n')
	}
	return b.String()
}

func TestDifferentialReadExactReconstruction(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "edit.txt")
	resolvedPath, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(resolvedPath, "edit.txt")
	oldContent := numberedLines(80)
	writeFixture(t, path, oldContent)
	fs, err := NewFileSystem(dir)
	if err != nil {
		t.Fatal(err)
	}
	first := readWithArtifact(t, fs, `{"path":"edit.txt"}`)
	if first.artifact["version"] == nil || first.original != oldContent {
		t.Fatalf("first read did not capture version/full original:\n%s", first.output)
	}
	newContent := strings.Replace(oldContent, "stable line 10\n", "stable line 10 CHANGED\n", 1)
	newContent = strings.Replace(newContent, "stable line 50\n", "stable line 50\ninserted after fifty\n", 1)
	writeFixture(t, path, newContent)
	second := readWithArtifact(t, fs, `{"path":"edit.txt"}`)
	for _, want := range []string{"base_version: ", "result_version: ", "affected_range: ", "mode: diff", "diff:\n--- a/", "+++ b/"} {
		if !strings.Contains(second.output, want) {
			t.Fatalf("differential read missing %q:\n%s", want, second.output)
		}
	}
	if !strings.Contains(second.output, "path: "+path) {
		t.Fatalf("differential read missing path:\n%s", second.output)
	}
	diff, diffPath := extractDiffAndPath(t, second.output)
	reconstructed := applyUnifiedDiff(t, oldContent, diff)
	if reconstructed != newContent {
		t.Fatalf("exact reconstruction mismatch\nwant: %q\ngot:  %q\ndiff:\n%s", newContent, reconstructed, diff)
	}
	if diffPath != path {
		t.Fatalf("diff path %q != %q", diffPath, path)
	}
	if second.artifact["mode"] != "diff" || second.artifact["base_version"] == "" || second.artifact["result_version"] == "" {
		t.Fatalf("artifact missing differential identity: %#v", second.artifact)
	}
	if second.original != newContent {
		t.Fatal("artifact did not preserve full resulting version for archiving")
	}
}

func TestDifferentialReadIdenticalAndDeletedLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "same.txt")
	content := "alpha\nbeta\ngamma\ndelta\n"
	writeFixture(t, path, content)
	fs, _ := NewFileSystem(dir)
	readWithArtifact(t, fs, `{"path":"same.txt"}`)
	again := readWithArtifact(t, fs, `{"path":"same.txt"}`)
	if !strings.Contains(again.output, "unchanged: true") || !strings.Contains(again.output, "content_omitted:") {
		t.Fatalf("identical read was not represented as unchanged:\n%s", again.output)
	}
	if strings.Contains(again.output, "alpha") || strings.Contains(again.output, "delta") {
		t.Fatalf("identical read repeated content:\n%s", again.output)
	}
	if again.artifact["version"] == nil || again.artifact["mode"] != "unchanged" {
		t.Fatalf("identical read artifact missing version/unchanged mode: %#v", again.artifact)
	}
	if strings.Contains(again.output, "base_version: ") || strings.Contains(again.output, "result_version: ") {
		t.Fatalf("repeated unchanged read wasted tokens on redundant version lines:\n%s", again.output)
	}
	// Third untouched read still works; fourth is blocked by existing protection.
	readWithArtifact(t, fs, `{"path":"same.txt"}`)
	if _, err := (&ReadFileTool{FS: fs}).Execute(context.Background(), json.RawMessage(`{"path":"same.txt"}`)); err == nil || !strings.Contains(err.Error(), "fourth identical") {
		t.Fatalf("fourth identical read should be blocked, got %v", err)
	}

	// Deletion + insertion in a fresh filesystem must reconstruct exactly.
	base := numberedLines(80)
	path2 := filepath.Join(dir, "delete.txt")
	writeFixture(t, path2, base)
	fs3, _ := NewFileSystem(dir)
	readWithArtifact(t, fs3, `{"path":"delete.txt"}`)
	updated := strings.Replace(base, "stable line 20\n", "", 1)
	updated = strings.Replace(updated, "stable line 60\n", "stable line 60\ninserted\nextra\n", 1)
	writeFixture(t, path2, updated)
	second := readWithArtifact(t, fs3, `{"path":"delete.txt"}`)
	if !strings.Contains(second.output, "mode: diff") {
		t.Fatalf("expected diff for delete/insert:\n%s", second.output)
	}
	diff, _ := extractDiffAndPath(t, second.output)
	if got := applyUnifiedDiff(t, base, diff); got != updated {
		t.Fatalf("delete/insert reconstruction mismatch\nwant %q\ngot %q\ndiff:\n%s", updated, got, diff)
	}
}

func TestDifferentialReadRangesAndFallbacks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ranges.txt")
	lines := numberedLines(80)
	writeFixture(t, path, lines)
	fs, _ := NewFileSystem(dir)

	// Partial read then overlapping read after modifying a displayed line.
	first := readWithArtifact(t, fs, `{"path":"ranges.txt","offset":1,"limit":40}`)
	if !strings.Contains(first.output, "stable line 5") || !strings.Contains(first.output, "stable line 34") {
		t.Fatalf("partial read output unexpected:\n%s", first.output)
	}
	newLines := strings.Replace(lines, "stable line 10\n", "stable line 10 changed\n", 1)
	writeFixture(t, path, newLines)
	overlap := readWithArtifact(t, fs, `{"path":"ranges.txt","offset":5,"limit":30}`)
	if !strings.Contains(overlap.output, "mode: diff") {
		t.Fatalf("overlapping changed read should diff:\n%s", overlap.output)
	}
	diff, _ := extractDiffAndPath(t, overlap.output)
	if got := applyUnifiedDiff(t, lines, diff); got != newLines {
		t.Fatalf("overlapping range reconstruction mismatch: want %q got %q diff:\n%s", newLines, got, diff)
	}

	// Unrelated range is not fully present in active context, so complete contents return.
	fs2, _ := NewFileSystem(dir)
	path3 := filepath.Join(dir, "unrelated.txt")
	writeFixture(t, path3, numberedLines(10))
	readWithArtifact(t, fs2, `{"path":"unrelated.txt","offset":1,"limit":1}`)
	writeFixture(t, path3, strings.Replace(numberedLines(10), "stable line 8\n", "stable line 8 changed\n", 1))
	unrelated := readWithArtifact(t, fs2, `{"path":"unrelated.txt","offset":8,"limit":1}`)
	if strings.Contains(unrelated.output, "mode: diff") || strings.Contains(unrelated.output, "unchanged: true") {
		t.Fatalf("unrelated range must not be diffed:\n%s", unrelated.output)
	}
	if !strings.Contains(unrelated.output, "stable line 8 changed") {
		t.Fatalf("unrelated range did not return complete requested content:\n%s", unrelated.output)
	}

	// When the diff is larger than the complete requested page, return full content.
	path4 := filepath.Join(dir, "replace.txt")
	writeFixture(t, path4, "a\nb\nc\n")
	fs3, _ := NewFileSystem(dir)
	readWithArtifact(t, fs3, `{"path":"replace.txt"}`)
	writeFixture(t, path4, "x\ny\nz\n")
	replaced := readWithArtifact(t, fs3, `{"path":"replace.txt"}`)
	if strings.Contains(replaced.output, "mode: diff") {
		t.Fatalf("diff larger than full page should fall back to full:\n%s", replaced.output)
	}
	if !strings.Contains(replaced.output, "1 | x") || !strings.Contains(replaced.output, "3 | z") {
		t.Fatalf("fallback full read missing content:\n%s", replaced.output)
	}
}

func TestDifferentialReadRenameReplacementAndStaleProtection(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rename-old.txt")
	writeFixture(t, path, "one\ntwo\nthree\nfour\n")
	fs, _ := NewFileSystem(dir)
	readWithArtifact(t, fs, `{"path":"rename-old.txt"}`)
	// Rename and read new path: no base exists for the new path, so full content.
	if err := os.Rename(path, filepath.Join(dir, "rename-new.txt")); err != nil {
		t.Fatal(err)
	}
	renamed := readWithArtifact(t, fs, `{"path":"rename-new.txt"}`)
	if strings.Contains(renamed.output, "mode: diff") || !strings.Contains(renamed.output, "one") {
		t.Fatalf("renamed file should return full contents:\n%s", renamed.output)
	}

	// Replacement at same path diffs against the displayed old version.
	path2 := filepath.Join(dir, "replace-path.txt")
	replaceBase := numberedLines(80)
	writeFixture(t, path2, replaceBase)
	fs2, _ := NewFileSystem(dir)
	readWithArtifact(t, fs2, `{"path":"replace-path.txt"}`)
	writeFixture(t, path2, strings.Replace(replaceBase, "stable line 40\n", "stable line 40 updated\n", 1))
	replaced := readWithArtifact(t, fs2, `{"path":"replace-path.txt"}`)
	if !strings.Contains(replaced.output, "mode: diff") || !strings.Contains(replaced.output, "base_version: ") {
		t.Fatalf("replacement should diff against displayed version:\n%s", replaced.output)
	}

	// External modification between read and edit trips existing stale-read protection.
	writeFixture(t, path2, "external\nchange\n")
	edit := &EditFileTool{FS: fs2}
	_, err := edit.Execute(context.Background(), json.RawMessage(`{"path":"replace-path.txt","old_string":"alpha","new_string":"ALPHA"}`))
	if err == nil || !strings.Contains(err.Error(), "file changed since it was read") {
		t.Fatalf("stale read protection weakened: %v", err)
	}
	// Reading the changed file recovers and allows editing the newly displayed text.
	recovered := readWithArtifact(t, fs2, `{"path":"replace-path.txt"}`)
	if !strings.Contains(recovered.output, "external") {
		t.Fatalf("recovery read missing new contents:\n%s", recovered.output)
	}
	if _, err := edit.Execute(context.Background(), json.RawMessage(`{"path":"replace-path.txt","old_string":"external","new_string":"EXTERNAL"}`)); err != nil {
		t.Fatalf("edit after fresh read failed: %v", err)
	}
}

func TestDifferentialReadBinaryCompactionAndConcurrency(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file.txt")
	writeFixture(t, path, "a\nb\nc\nd\n")
	fs, _ := NewFileSystem(dir)
	readWithArtifact(t, fs, `{"path":"file.txt"}`)
	// Compaction invalidates the active base and repeat counters.
	fs.InvalidateReads()
	afterCompact := readWithArtifact(t, fs, `{"path":"file.txt"}`)
	if strings.Contains(afterCompact.output, "mode: diff") || strings.Contains(afterCompact.output, "unchanged: true") || !strings.Contains(afterCompact.output, "1 | a") {
		t.Fatalf("read after compaction must return full content:\n%s", afterCompact.output)
	}

	// Binary and invalid UTF-8 fail safely without diffing.
	binPath := filepath.Join(dir, "binary.bin")
	if err := os.WriteFile(binPath, []byte{0xff, 0xfe, 0x00, 0x01}, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := (&ReadFileTool{FS: fs}).Execute(context.Background(), json.RawMessage(`{"path":"binary.bin"}`)); err == nil || !strings.Contains(err.Error(), "binary or invalid UTF-8") {
		t.Fatalf("binary read should be rejected, got %v", err)
	}

	// Concurrent reads/writes use path locks and never expose partial/invalid diffs.
	path2 := filepath.Join(dir, "concurrent.txt")
	base := numberedLines(80)
	writeFixture(t, path2, base)
	fs2, _ := NewFileSystem(dir)
	readWithArtifact(t, fs2, `{"path":"concurrent.txt"}`)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 8; j++ {
				content := strings.Replace(base, "stable line 10\n", "stable line 10 variant "+strconv.Itoa(i)+"-"+strconv.Itoa(j)+"\n", 1)
				_ = os.WriteFile(path2, []byte(content), 0o644)
			}
		}(i)
	}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 8; j++ {
				offset := 1 + (i*8+j)*2
				if offset > 70 {
					offset = 1
				}
				raw, err := json.Marshal(map[string]any{"path": "concurrent.txt", "offset": offset, "limit": 1})
				if err != nil {
					t.Error(err)
					return
				}
				out, err := (&ReadFileTool{FS: fs2}).Execute(context.Background(), raw)
				if err != nil {
					t.Errorf("concurrent read failed: %v", err)
					return
				}
				if !strings.Contains(out, "path: ") {
					t.Errorf("concurrent read missing header: %s", out)
					return
				}
			}
		}(i)
	}
	wg.Wait()
}
