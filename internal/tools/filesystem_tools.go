package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/tokens"
)

// readVersionTokenizer compares complete and differential read candidates by
// token count rather than character length.
var readVersionTokenizer = tokens.New()

type ReadFileTool struct{ FS *FileSystem }
type EditFileTool struct{ FS *FileSystem }
type WriteFileTool struct{ FS *FileSystem }

func (t *ReadFileTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{Name: "read_file", Description: "Read a protected UTF-8 text file with line numbers and pagination.", Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"offset":{"type":"integer"},"limit":{"type":"integer"}},"required":["path"]}`)}
}
func (t *EditFileTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{Name: "edit_file", Description: "Replace an exact string after reading it; ambiguous matches need replace_all.", Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"old_string":{"type":"string"},"new_string":{"type":"string"},"replace_all":{"type":"boolean"}},"required":["path","old_string","new_string"]}`)}
}
func (t *WriteFileTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{Name: "write_file", Description: "Create or replace a UTF-8 text file. Read the existing file first.", Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"content":{"type":"string"}},"required":["path","content"]}`)}
}

// ProgressKeys returns the bounded set of file paths a successful mutation targets.
func (t *EditFileTool) ProgressKeys(raw json.RawMessage) []string  { return fileProgressKey(t.FS, raw) }
func (t *WriteFileTool) ProgressKeys(raw json.RawMessage) []string { return fileProgressKey(t.FS, raw) }
func fileProgressKey(f *FileSystem, raw json.RawMessage) []string {
	if f == nil {
		return nil
	}
	var in struct {
		Path string `json:"path"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return nil
	}
	path, err := f.resolve(in.Path)
	if err != nil || protectedPath(path) {
		return nil
	}
	keys := []string{"file:" + path}
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		keys = append(keys, "dir:"+dir)
		if filepath.Dir(dir) == dir {
			break
		}
	}
	return keys
}

func (t *ReadFileTool) Execute(ctx context.Context, r json.RawMessage) (string, error) {
	return t.ExecuteWithEvents(ctx, r, nil)
}

// CallIdentity lets repeated-call protection tell a legitimate reread from a
// loop: the identity is stable while the file content and the context
// generation are unchanged, and changes whenever either does.
func (t *ReadFileTool) CallIdentity(r json.RawMessage) string {
	var in struct {
		Path string `json:"path"`
	}
	if t.FS == nil || json.Unmarshal(r, &in) != nil {
		return ""
	}
	path, err := t.FS.resolve(in.Path)
	if err != nil {
		return ""
	}
	unlock := t.FS.pathLock(path)
	defer unlock()
	_, hash, err := t.FS.readLocked(path)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d:%s", t.FS.ContextGeneration(), hash)
}

type filePage struct {
	lines      [][]byte
	total      int
	start      int
	end        int
	byteStart  int
	displayEnd int
	rendered   string
	truncated  bool
}

func buildFilePage(data []byte, offset, limit, maxOutput, maxLines int) filePage {
	lines := bytes.Split(data, []byte("\n"))
	if len(data) == 0 {
		lines = nil
	}
	if len(data) > 0 && data[len(data)-1] == '\n' {
		lines = lines[:len(lines)-1]
	}
	total := len(lines)
	start := offset - 1
	if offset < 0 {
		start = total + offset
	}
	if start < 0 {
		start = 0
	}
	if start > total {
		start = total
	}
	end := start + limit
	if end > total {
		end = total
	}
	if end-start > maxLines {
		end = start + maxLines
	}
	var b strings.Builder
	shown := 0
	byteStart := 0
	for i := 0; i < start; i++ {
		byteStart += len(lines[i]) + 1
	}
	displayEnd := byteStart
	for i := start; i < end; i++ {
		line := fmt.Sprintf("%d | %s\n", i+1, lines[i])
		if shown+len(line) > maxOutput {
			break
		}
		b.WriteString(line)
		shown += len(line)
		displayEnd += len(lines[i]) + 1
	}
	if end == start {
		displayEnd = byteStart
	}
	truncated := end < total || displayEnd < byteStart+rangeSize(lines, start, end)
	return filePage{lines: lines, total: total, start: start, end: end, byteStart: byteStart, displayEnd: displayEnd, rendered: b.String(), truncated: truncated}
}

func versionLabel(hash string) string {
	if len(hash) > 16 {
		return hash[:16]
	}
	return hash
}

func pageFullyDisplayed(page filePage) bool {
	if page.end <= page.start || page.displayEnd <= page.byteStart {
		return false
	}
	return page.displayEnd >= page.byteStart+rangeSize(page.lines, page.start, page.end)
}

func snapshotHasPage(prev *readSnapshot, page filePage) bool {
	if prev == nil || len(prev.content) == 0 && !prev.whole {
		return false
	}
	if prev.whole {
		return true
	}
	if page.end <= page.start || page.displayEnd <= page.byteStart {
		return false
	}
	for _, r := range prev.ranges {
		if r.start <= page.byteStart && r.end >= page.displayEnd {
			return true
		}
	}
	return false
}

func fullReadOutput(path string, page filePage, fileBytes int) string {
	out := fmt.Sprintf("path: %s\nlines: %d\nfile_bytes: %d\noffset: %d\nnext_offset: %d\ntruncated: %t\n%s", path, page.total, fileBytes, page.start+1, page.end+1, page.truncated, page.rendered)
	if page.truncated {
		out += "\n[output limit reached; request a smaller page]"
	}
	return out
}

func omittedReadOutput(path string, page filePage, fileBytes int, baseVersion, resultVersion, affected string, warning string) string {
	// A repeated unchanged read has identical base and result versions, so the
	// version lines carry no additional information. Keep the established
	// compact omission form for that case instead of spending tokens on
	// redundant metadata. Changed-version unchanged pages retain the version
	// fields because they explain why the same page is still being omitted.
	if baseVersion == "" || baseVersion == resultVersion {
		return fmt.Sprintf("path: %s\nlines: %d\nfile_bytes: %d\noffset: %d\nnext_offset: %d\ntruncated: %t\nunchanged: true\ncontent_omitted: identical to previous read\n%s", path, page.total, fileBytes, page.start+1, page.end+1, page.truncated, warning)
	}
	return fmt.Sprintf("path: %s\nlines: %d\nfile_bytes: %d\noffset: %d\nnext_offset: %d\ntruncated: %t\nbase_version: %s\nresult_version: %s\naffected_range: %s\nunchanged: true\ncontent_omitted: identical to previous read\n%s", path, page.total, fileBytes, page.start+1, page.end+1, page.truncated, baseVersion, resultVersion, affected, warning)
}

func diffReadOutput(path string, page filePage, fileBytes int, baseVersion, resultVersion, affected, diff string) string {
	return fmt.Sprintf("path: %s\nlines: %d\nfile_bytes: %d\noffset: %d\nnext_offset: %d\ntruncated: %t\nbase_version: %s\nresult_version: %s\naffected_range: %s\nmode: diff\ndiff:\n--- a/%s\n+++ b/%s\n%s", path, page.total, fileBytes, page.start+1, page.end+1, page.truncated, baseVersion, resultVersion, affected, path, path, diff)
}

func (t *ReadFileTool) ExecuteWithEvents(ctx context.Context, r json.RawMessage, emit func(agent.ToolEvent) bool) (string, error) {
	var in struct {
		Path   string `json:"path"`
		Offset int    `json:"offset"`
		Limit  int    `json:"limit"`
	}
	if err := json.Unmarshal(r, &in); err != nil {
		return "", err
	}
	if in.Offset == 0 {
		in.Offset = 1
	}
	if in.Limit == 0 {
		in.Limit = 500
	}
	if in.Limit < 1 || in.Limit > 10000 {
		return "", errors.New("limit must be between 1 and 10000")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	f := t.FS
	if f == nil {
		return "", errors.New("filesystem is required")
	}
	path, err := f.resolve(in.Path)
	if err != nil {
		return "", err
	}
	unlock := f.pathLock(path)
	defer unlock()
	data, hash, err := f.readLocked(path)
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	_, maxOutput, maxLines := f.limits()
	page := buildFilePage(data, in.Offset, in.Limit, maxOutput, maxLines)
	key := fmt.Sprintf("%d:%d", page.start+1, page.end)
	f.mu.Lock()
	state := f.states[path]
	repeat := 0
	if state != nil && state.hash == hash {
		repeat = state.repeated[key]
	}
	f.mu.Unlock()
	if repeat >= 3 {
		return "", errors.New("fourth identical unchanged read blocked; reread after context or file changes")
	}
	prev := f.snapshot(path)
	resultVersion := versionLabel(hash)
	warning := ""
	if page.end > page.start && page.displayEnd > page.byteStart {
		count, _ := f.recordRead(path, hash, len(data), page.byteStart, page.displayEnd, key, data)
		if count == 3 {
			warning = "Warning: same unchanged region read three times; next identical read will be blocked.\n"
		}
	}
	mode := "full"
	baseVersion := ""
	affectedRange := "none"
	diffText := ""
	out := ""
	hasBase := prev != nil && prev.hash != "" && prev.hash != hash && prev.generation == f.generation && (len(prev.content) > 0 || (prev.whole && prev.size == 0))
	if repeat > 0 && snapshotHasPage(prev, page) {
		mode = "unchanged"
		baseVersion = resultVersion
		out = omittedReadOutput(path, page, len(data), baseVersion, resultVersion, affectedRange, warning)
	} else if hasBase {
		baseVersion = versionLabel(prev.hash)
		oldPage := buildFilePage(prev.content, in.Offset, in.Limit, maxOutput, maxLines)
		if pageFullyDisplayed(oldPage) && pageFullyDisplayed(page) && snapshotHasPage(prev, oldPage) {
			if oldPage.rendered == page.rendered && oldPage.total == page.total {
				mode = "unchanged"
				out = omittedReadOutput(path, page, len(data), baseVersion, resultVersion, affectedRange, warning)
			} else {
				oldSpecs := make([]string, 0, oldPage.end-oldPage.start)
				for i := oldPage.start; i < oldPage.end; i++ {
					oldSpecs = append(oldSpecs, string(oldPage.lines[i]))
				}
				newSpecs := make([]string, 0, page.end-page.start)
				for i := page.start; i < page.end; i++ {
					newSpecs = append(newSpecs, string(page.lines[i]))
				}
				diff, oldFirst, oldLast, newFirst, newLast, changed := diffPageLines(oldSpecs, newSpecs, oldPage.start+1, page.start+1)
				if changed {
					affectedRange = fmt.Sprintf("old lines %d-%d -> new lines %d-%d", oldFirst, oldLast, newFirst, newLast)
					diffCandidate := diffReadOutput(path, page, len(data), baseVersion, resultVersion, affectedRange, diff)
					fullCandidate := fullReadOutput(path, page, len(data))
					if readVersionTokenizer.CountText(diffCandidate) < readVersionTokenizer.CountText(fullCandidate) {
						mode = "diff"
						diffText = diff
						out = diffCandidate
					}
				} else if oldPage.rendered != page.rendered {
					// Line numbers shifted without changing line text; include
					// the complete new page so the model sees the new numbers.
					mode = "full"
				}
			}
		}
	}
	if out == "" {
		out = fullReadOutput(path, page, len(data))
		mode = "full"
	}
	if warning != "" && repeat == 0 && mode == "full" {
		page.rendered += warning
		out = fullReadOutput(path, page, len(data))
	}
	if page.end > page.start && page.displayEnd > page.byteStart && emit != nil {
		artifact := map[string]any{"path": path, "offset": page.start + 1, "next_offset": page.end + 1, "total_lines": page.total, "file_bytes": len(data), "truncated": page.truncated, "content": page.rendered, "version": resultVersion, "mode": mode}
		if baseVersion != "" {
			artifact["base_version"] = baseVersion
			artifact["result_version"] = resultVersion
			artifact["affected_range"] = affectedRange
		}
		if diffText != "" {
			artifact["diff"] = "--- a/" + path + "\n+++ b/" + path + "\n" + diffText
		}
		payload, _ := json.Marshal(artifact)
		if !emit(agent.ToolEvent{Type: agent.EventToolArtifact, Data: payload, OriginalOutput: string(data)}) {
			return "", ctx.Err()
		}
	}
	return out, nil
}
func rangeSize(lines [][]byte, start, end int) int {
	n := 0
	for i := start; i < end; i++ {
		n += len(lines[i]) + 1
	}
	return n
}
func (t *EditFileTool) Execute(ctx context.Context, r json.RawMessage) (string, error) {
	return t.ExecuteWithEvents(ctx, r, nil)
}
func (t *EditFileTool) ExecuteWithEvents(ctx context.Context, r json.RawMessage, emit func(agent.ToolEvent) bool) (string, error) {
	var in struct {
		Path       string `json:"path"`
		OldString  string `json:"old_string"`
		NewString  string `json:"new_string"`
		ReplaceAll bool   `json:"replace_all"`
	}
	if err := json.Unmarshal(r, &in); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if in.OldString == "" {
		return "", errors.New("old_string must not be empty")
	}
	if !validText([]byte(in.NewString)) {
		return "", errors.New("new_string must be valid UTF-8 text without NUL bytes")
	}
	f := t.FS
	if f == nil {
		return "", errors.New("filesystem is required")
	}
	path, err := f.resolve(in.Path)
	if err != nil {
		return "", err
	}
	if protectedPath(path) {
		return "", fmt.Errorf("refusing to access protected file %q", path)
	}
	unlock := f.pathLock(path)
	defer unlock()
	f.mu.Lock()
	prior := cloneState(f.states[path])
	f.mu.Unlock()
	data, hash, err := f.readLocked(path)
	if err != nil {
		return "", err
	}
	if prior == nil || prior.hash != hash || prior.size != len(data) {
		return "", errors.New("file changed since it was read; read it again before editing")
	}
	if in.ReplaceAll && !prior.whole {
		return "", errors.New("read the complete file before replacing all matches")
	}
	if !stateKnows(prior, data, []byte(in.OldString)) {
		return "", errors.New("read the unchanged target text with read_file before editing")
	}
	count := bytes.Count(data, []byte(in.OldString))
	if count == 0 {
		return "", errors.New("old_string not found; reread the file before retrying")
	}
	if count > 1 && !in.ReplaceAll {
		return "", fmt.Errorf("old_string matched %d times; provide more context or set replace_all", count)
	}
	if !in.ReplaceAll {
		count = 1
	}
	updated := bytes.Replace(data, []byte(in.OldString), []byte(in.NewString), count)
	if !validText(updated) {
		return "", errors.New("edit would create invalid UTF-8 or binary content")
	}
	if err := f.atomicWritePath(path, updated, &hash); err != nil {
		f.invalidate(path)
		return "", err
	}
	f.invalidate(path)
	diff := unifiedDiff(path, data, updated)
	payload, _ := json.Marshal(map[string]any{"path": path, "diff": diff, "replacements": count, "sha256": hashBytes(updated)})
	if emit != nil && !emit(agent.ToolEvent{Type: agent.EventToolArtifact, Data: payload}) {
		return "", ctx.Err()
	}
	_, maxOutput, _ := f.limits()
	return fmt.Sprintf("replaced %d occurrence(s) in %s\n%s", count, path, compactDiff(diff, maxOutput)), nil
}
func (t *WriteFileTool) Execute(ctx context.Context, r json.RawMessage) (string, error) {
	return t.ExecuteWithEvents(ctx, r, nil)
}
func (t *WriteFileTool) ExecuteWithEvents(ctx context.Context, r json.RawMessage, emit func(agent.ToolEvent) bool) (string, error) {
	var in struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(r, &in); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !validText([]byte(in.Content)) {
		return "", errors.New("content must be valid UTF-8 text without NUL bytes")
	}
	f := t.FS
	if f == nil {
		return "", errors.New("filesystem is required")
	}
	maxFile, _, _ := f.limits()
	if int64(len(in.Content)) > maxFile {
		return "", fmt.Errorf("content exceeds %d-byte limit", maxFile)
	}
	if numberedPrefix.MatchString(in.Content) {
		return "", errors.New("content looks like line-numbered read_file output; remove line-number prefixes before writing")
	}
	path, err := f.resolve(in.Path)
	if err != nil {
		return "", err
	}
	if protectedPath(path) {
		return "", fmt.Errorf("refusing to access protected file %q", path)
	}
	unlock := f.pathLock(path)
	defer unlock()
	f.mu.Lock()
	prior := cloneState(f.states[path])
	f.mu.Unlock()
	var before []byte
	var expected *string
	created := false
	if _, err := f.lstatPath(path); err == nil {
		data, hash, readErr := f.readLocked(path)
		if readErr != nil {
			return "", readErr
		}
		if prior == nil || !prior.whole || prior.hash != hash || prior.size != len(data) {
			return "", errors.New("read the complete unchanged file before overwriting it")
		}
		before = data
		expected = &hash
	} else if errors.Is(err, fs.ErrNotExist) {
		created = true
		empty := hashBytes(nil)
		expected = &empty
	} else {
		return "", err
	}
	if err := f.atomicWritePath(path, []byte(in.Content), expected); err != nil {
		f.invalidate(path)
		return "", err
	}
	f.establishFull(path, []byte(in.Content))
	diff := unifiedDiff(path, before, []byte(in.Content))
	payload, _ := json.Marshal(map[string]any{"path": path, "created": created, "bytes": len(in.Content), "sha256": hashBytes([]byte(in.Content)), "diff": diff})
	if emit != nil && !emit(agent.ToolEvent{Type: agent.EventToolArtifact, Data: payload}) {
		return "", ctx.Err()
	}
	state := "created"
	if !created {
		state = "overwrote"
	}
	_, maxOutput, _ := f.limits()
	return fmt.Sprintf("%s %s (%d bytes; SHA-256 %s)\n%s", state, path, len(in.Content), hashBytes([]byte(in.Content)), compactDiff(diff, maxOutput)), nil
}

var numberedPrefix = regexp.MustCompile(`(?m)^\s*\d+\s+[|:]\s`)

func validText(data []byte) bool   { return !bytes.Contains(data, []byte{0}) && utf8.Valid(data) }
func hashBytes(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }
func cloneState(in *readState) *readState {
	if in == nil {
		return nil
	}
	out := *in
	out.ranges = append([]byteRange(nil), in.ranges...)
	out.repeated = map[string]int{}
	for k, v := range in.repeated {
		out.repeated[k] = v
	}
	return &out
}
func stateKnows(state *readState, data []byte, target []byte) bool {
	if state == nil || state.hash != hashBytes(data) || state.size != len(data) {
		return false
	}
	if state.whole {
		return true
	}
	start := bytes.Index(data, target)
	if start < 0 {
		return false
	}
	end := start + len(target)
	for _, r := range state.ranges {
		if r.start <= start && r.end >= end {
			return true
		}
	}
	return false
}
func atomicWrite(path string, data []byte, expected *string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	mode := os.FileMode(0600)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm() & 0777
	}
	tmp, err := os.CreateTemp(dir, ".featheragent-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	ok := false
	defer func() {
		tmp.Close()
		if !ok {
			os.Remove(name)
		}
	}()
	if err = tmp.Chmod(mode); err != nil {
		return err
	}
	if _, err = tmp.Write(data); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if expected != nil {
		current, readErr := os.ReadFile(path)
		if os.IsNotExist(readErr) {
			if *expected != hashBytes(nil) {
				return errors.New("file became stale before write")
			}
		} else if readErr != nil {
			return readErr
		} else if hashBytes(current) != *expected {
			return errors.New("file changed before write; refusing stale write")
		}
	}
	if err = os.Rename(name, path); err != nil {
		return err
	}
	if err = syncDir(dir); err != nil {
		return err
	}
	ok = true
	return nil
}
func unifiedDiff(path string, old, new []byte) string {
	a := bytes.Split(old, []byte("\n"))
	b := bytes.Split(new, []byte("\n"))
	if len(old) == 0 {
		a = nil
	}
	if len(new) == 0 {
		b = nil
	}
	prefix := 0
	for prefix < len(a) && prefix < len(b) && bytes.Equal(a[prefix], b[prefix]) {
		prefix++
	}
	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix && bytes.Equal(a[len(a)-1-suffix], b[len(b)-1-suffix]) {
		suffix++
	}
	oldEnd, newEnd := len(a)-suffix, len(b)-suffix
	var out strings.Builder
	fmt.Fprintf(&out, "--- a/%s\n+++ b/%s\n@@ -%d,%d +%d,%d @@\n", path, path, prefix+1, oldEnd-prefix, prefix+1, newEnd-prefix)
	for _, line := range a[prefix:oldEnd] {
		out.WriteByte('-')
		out.Write(line)
		out.WriteByte('\n')
	}
	for _, line := range b[prefix:newEnd] {
		out.WriteByte('+')
		out.Write(line)
		out.WriteByte('\n')
	}
	return out.String()
}
func compactDiff(diff string, max int) string {
	if len(diff) <= max {
		return diff
	}
	trimmed, _ := truncateText(diff, max)
	return trimmed + "\n[diff truncated]"
}

// truncateText cuts text at a byte budget without leaving a partial UTF-8
// rune behind.
func truncateText(text string, max int) (string, bool) {
	if max <= 0 || len(text) <= max {
		return text, false
	}
	cut := text[:max]
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut, true
}
