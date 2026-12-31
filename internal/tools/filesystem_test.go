package tools

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/featheragent/featheragent/internal/agent"
)

func TestFileToolsReadEditWriteBaselines(t *testing.T) {
	root := t.TempDir()
	fs, err := NewFileSystem(root)
	if err != nil {
		t.Fatal(err)
	}
	read, edit, write := &ReadFileTool{FS: fs}, &EditFileTool{FS: fs}, &WriteFileTool{FS: fs}
	path := filepath.Join(root, "note.txt")
	if err := os.WriteFile(path, []byte("alpha\nbeta\nalpha\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := read.Execute(context.Background(), json.RawMessage(`{"path":"note.txt","offset":2,"limit":1}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := edit.Execute(context.Background(), json.RawMessage(`{"path":"note.txt","old_string":"beta","new_string":"BETA"}`)); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "alpha\nBETA\nalpha\n" {
		t.Fatalf("edited content = %q", data)
	}
	if _, err := read.Execute(context.Background(), json.RawMessage(`{"path":"note.txt"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := write.Execute(context.Background(), json.RawMessage(`{"path":"note.txt","content":"replacement\n"}`)); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "replacement\n" {
		t.Fatalf("written content = %q", data)
	}
}

func TestFileSystemForkSharesPathsButNotReadState(t *testing.T) {
	root := t.TempDir()
	fs, err := NewFileSystem(root)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "shared.txt")
	if err := os.WriteFile(path, []byte("one\n"), 0600); err != nil {
		t.Fatal(err)
	}
	child := fs.Fork()
	if _, err := (&ReadFileTool{FS: fs}).Execute(context.Background(), json.RawMessage(`{"path":"shared.txt"}`)); err != nil {
		t.Fatal(err)
	}
	// The parent's read must not authorize a child write: read state is
	// independent per agent even though the path lock is shared.
	if _, err := (&WriteFileTool{FS: child}).Execute(context.Background(), json.RawMessage(`{"path":"shared.txt","content":"two\n"}`)); err == nil {
		t.Fatal("fork inherited the parent's read authorization")
	}
	if _, err := (&ReadFileTool{FS: child}).Execute(context.Background(), json.RawMessage(`{"path":"shared.txt"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := (&WriteFileTool{FS: child}).Execute(context.Background(), json.RawMessage(`{"path":"shared.txt","content":"two\n"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := (&WriteFileTool{FS: fs}).Execute(context.Background(), json.RawMessage(`{"path":"shared.txt","content":"three\n"}`)); err == nil {
		t.Fatal("parent overwrote a file changed by a fork without re-reading")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "two\n" {
		t.Fatalf("shared file = %q err=%v", data, err)
	}
}

func TestFileToolsRejectUnsafeAndStaleWrites(t *testing.T) {
	root := t.TempDir()
	fs, err := NewFileSystem(root)
	if err != nil {
		t.Fatal(err)
	}
	read, edit, write := &ReadFileTool{FS: fs}, &EditFileTool{FS: fs}, &WriteFileTool{FS: fs}
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("TOKEN=secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := read.Execute(context.Background(), json.RawMessage(`{"path":".env"}`)); err == nil {
		t.Fatal("read_file exposed .env")
	}
	path := filepath.Join(root, "stale.txt")
	if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := read.Execute(context.Background(), json.RawMessage(`{"path":"stale.txt"}`)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("external change"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := write.Execute(context.Background(), json.RawMessage(`{"path":"stale.txt","content":"overwrite"}`)); err == nil {
		t.Fatal("stale overwrite succeeded")
	}
	if _, err := edit.Execute(context.Background(), json.RawMessage(`{"path":"stale.txt","old_string":"old","new_string":"new"}`)); err == nil {
		t.Fatal("stale edit succeeded")
	}
	if _, err := write.Execute(context.Background(), json.RawMessage(`{"path":"new.txt","content":"1 | looks numbered"}`)); err == nil {
		t.Fatal("line-numbered input accepted")
	}
}

func TestReadFileTailDedupAndOutputLimit(t *testing.T) {
	root := t.TempDir()
	fs, err := NewFileSystem(root)
	if err != nil {
		t.Fatal(err)
	}
	fs.MaxOutputBytes = 48
	path := filepath.Join(root, "many.txt")
	if err := os.WriteFile(path, []byte("one\ntwo\nthree\nfour\n"), 0600); err != nil {
		t.Fatal(err)
	}
	tool := &ReadFileTool{FS: fs}
	args := json.RawMessage(`{"path":"many.txt","offset":-2,"limit":2}`)
	out, err := tool.Execute(context.Background(), args)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "3 | three") || !strings.Contains(out, "4 | four") {
		t.Fatalf("tail output = %q", out)
	}
	for i := 0; i < 2; i++ {
		if _, err := tool.Execute(context.Background(), args); err != nil {
			t.Fatal(err)
		}
	}
	out, err = tool.Execute(context.Background(), args)
	if err == nil || !strings.Contains(err.Error(), "fourth identical") {
		t.Fatalf("fourth read = %q, %v", out, err)
	}
}

func TestReadDedupInvalidatesOnContextGeneration(t *testing.T) {
	root := t.TempDir()
	fs, err := NewFileSystem(root)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "context.txt")
	if err := os.WriteFile(path, []byte("one\\ntwo\\nthree\\n"), 0600); err != nil {
		t.Fatal(err)
	}
	tool := &ReadFileTool{FS: fs}
	args := json.RawMessage(`{"path":"context.txt"}`)
	for i := 0; i < 3; i++ {
		if _, err := tool.Execute(context.Background(), args); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tool.Execute(context.Background(), args); err == nil {
		t.Fatal("fourth unchanged read was not blocked")
	}
	before := fs.ContextGeneration()
	if got := fs.InvalidateReads(); got != before+1 {
		t.Fatalf("invalidation generation = %d, want %d", got, before+1)
	}
	if got := fs.ContextGeneration(); got != before+1 {
		t.Fatalf("context generation = %d, want %d", got, before+1)
	}
	if out, err := tool.Execute(context.Background(), args); err != nil || !strings.Contains(out, "one") {
		t.Fatalf("read after invalidation = %q, %v", out, err)
	}
}

func TestReadFileRepeatsOmitUnchangedContent(t *testing.T) {
	root := t.TempDir()
	fs, err := NewFileSystem(root)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "repeat.txt")
	if err := os.WriteFile(path, []byte("alpha\nbeta\ngamma\n"), 0600); err != nil {
		t.Fatal(err)
	}
	tool := &ReadFileTool{FS: fs}
	args := json.RawMessage(`{"path":"repeat.txt"}`)
	first, err := tool.Execute(context.Background(), args)
	if err != nil || !strings.Contains(first, "alpha") {
		t.Fatalf("first read = %q, %v", first, err)
	}
	var artifact string
	second, err := tool.ExecuteWithEvents(context.Background(), args, func(event agent.ToolEvent) bool {
		if event.Type == agent.EventToolArtifact {
			var payload struct {
				Content string `json:"content"`
			}
			_ = json.Unmarshal(event.Data, &payload)
			artifact = payload.Content
		}
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(second, "unchanged: true") || strings.Contains(second, "alpha") {
		t.Fatalf("repeat read should omit unchanged content: %q", second)
	}
	if !strings.Contains(artifact, "alpha") {
		t.Fatalf("human-facing artifact lost the file content: %q", artifact)
	}
	if _, err := tool.Execute(context.Background(), args); err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Execute(context.Background(), args); err == nil || !strings.Contains(err.Error(), "fourth identical") {
		t.Fatalf("fourth read = %v", err)
	}
	// A real content change must return the new text again.
	if err := os.WriteFile(path, []byte("changed\n"), 0600); err != nil {
		t.Fatal(err)
	}
	changed, err := tool.Execute(context.Background(), args)
	if err != nil || !strings.Contains(changed, "changed") {
		t.Fatalf("changed read = %q, %v", changed, err)
	}
}

func TestReadFileCallIdentityFollowsContentAndGeneration(t *testing.T) {
	root := t.TempDir()
	fs, err := NewFileSystem(root)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "tracked.txt")
	if err := os.WriteFile(path, []byte("first\n"), 0600); err != nil {
		t.Fatal(err)
	}
	tool := &ReadFileTool{FS: fs}
	args := json.RawMessage(`{"path":"tracked.txt"}`)
	first := tool.CallIdentity(args)
	if first == "" {
		t.Fatal("identity of a readable file is empty")
	}
	if again := tool.CallIdentity(args); again != first {
		t.Fatalf("identity changed for unchanged content: %q -> %q", first, again)
	}
	if err := os.WriteFile(path, []byte("second\n"), 0600); err != nil {
		t.Fatal(err)
	}
	changed := tool.CallIdentity(args)
	if changed == "" || changed == first {
		t.Fatalf("identity did not follow changed content: %q -> %q", first, changed)
	}
	fs.InvalidateReads()
	if after := tool.CallIdentity(args); after == "" || after == changed {
		t.Fatalf("identity did not follow context generation: %q -> %q", changed, after)
	}
}

func TestFileSystemResolveRejectsEscapes(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	fs, err := NewFileSystem(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"../secret.txt", filepath.Join(outside, "secret.txt")} {
		if _, err := fs.resolve(path); err == nil {
			t.Errorf("resolve(%q) unexpectedly allowed", path)
		}
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err == nil {
		if _, err := fs.resolve(filepath.Join("escape", "secret.txt")); err == nil {
			t.Fatal("symlink escape unexpectedly allowed")
		}
	} else if runtime.GOOS == "windows" {
		link := filepath.Join(root, "escape")
		if out, linkErr := exec.Command("cmd", "/c", "mklink", "/J", link, outside).CombinedOutput(); linkErr != nil {
			t.Fatalf("create junction: %v: %s", linkErr, strings.TrimSpace(string(out)))
		}
		if _, err := fs.resolve(filepath.Join("escape", "secret.txt")); err == nil {
			t.Fatal("junction escape unexpectedly allowed")
		}
	} else {
		t.Fatal(err)
	}
}

func TestFileSystemResolveAllowsAbsolutePathsInsideWorkspace(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "nested", "fixture.txt")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	fs, err := NewFileSystem(root)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := fs.resolve(path)
	if err != nil {
		t.Fatalf("resolve in-workspace absolute path: %v", err)
	}
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		t.Fatal(err)
	}
	expected := filepath.Join(canonicalRoot, rel)
	if resolved != expected {
		t.Fatalf("resolved path = %q, want canonical path %q", resolved, expected)
	}
	outside := filepath.Join(t.TempDir(), "fixture.txt")
	if _, err := fs.resolve(outside); err == nil {
		t.Fatal("absolute path outside workspace unexpectedly allowed")
	}
}

func TestProtectedPathMatchesCaseInsensitiveWindowsNames(t *testing.T) {
	for _, path := range []string{
		"project/.SSH/id_ed25519",
		"project/.SSH/config",
		"project/.AWS/config",
		"project/.GIT/config",
		"project/.CONFIG/FEATHERAGENT/config.json",
		"project/.ENV.local",
		"project/Credentials.JSON",
	} {
		if !protectedPath(path) {
			t.Errorf("protectedPath(%q) = false, want true", path)
		}
	}
	for _, path := range []string{"project/.env.example", "project/.env.sample", "project/src/main.go"} {
		if protectedPath(path) {
			t.Errorf("protectedPath(%q) = true, want false", path)
		}
	}
}

func TestFileSystemRootPreventsSymlinkSwapAfterPathValidation(t *testing.T) {
	t.Run("read", func(t *testing.T) {
		root, outside := t.TempDir(), t.TempDir()
		insideDir := filepath.Join(root, "nested")
		if err := os.Mkdir(insideDir, 0700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(insideDir, "fixture.txt")
		if err := os.WriteFile(path, []byte("inside"), 0600); err != nil {
			t.Fatal(err)
		}
		outsidePath := filepath.Join(outside, "fixture.txt")
		if err := os.WriteFile(outsidePath, []byte("outside secret"), 0600); err != nil {
			t.Fatal(err)
		}
		fs, err := NewFileSystem(root)
		if err != nil {
			t.Fatal(err)
		}
		validated, err := fs.resolve(filepath.Join("nested", "fixture.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(insideDir, filepath.Join(root, "nested-original")); err != nil {
			t.Fatal(err)
		}
		makeDirectoryEscapeLink(t, filepath.Join(root, "nested"), outside)
		if _, _, err := fs.readLocked(validated); err == nil {
			t.Fatal("read followed a directory link swapped in after path validation")
		}
		got, err := os.ReadFile(outsidePath)
		if err != nil || string(got) != "outside secret" {
			t.Fatalf("outside fixture changed: %q, %v", got, err)
		}
	})

	t.Run("write", func(t *testing.T) {
		root, outside := t.TempDir(), t.TempDir()
		insideDir := filepath.Join(root, "nested")
		if err := os.Mkdir(insideDir, 0700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(insideDir, "fixture.txt")
		if err := os.WriteFile(path, []byte("inside"), 0600); err != nil {
			t.Fatal(err)
		}
		outsidePath := filepath.Join(outside, "fixture.txt")
		if err := os.WriteFile(outsidePath, []byte("outside secret"), 0600); err != nil {
			t.Fatal(err)
		}
		fs, err := NewFileSystem(root)
		if err != nil {
			t.Fatal(err)
		}
		validated, err := fs.resolve(filepath.Join("nested", "fixture.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(insideDir, filepath.Join(root, "nested-original")); err != nil {
			t.Fatal(err)
		}
		makeDirectoryEscapeLink(t, filepath.Join(root, "nested"), outside)
		previous := hashBytes([]byte("inside"))
		if err := fs.atomicWritePath(validated, []byte("changed"), &previous); err == nil {
			t.Fatal("write followed a directory link swapped in after path validation")
		}
		got, err := os.ReadFile(outsidePath)
		if err != nil || string(got) != "outside secret" {
			t.Fatalf("outside fixture changed: %q, %v", got, err)
		}
	})
}

func TestMemoryAndTodoSymlinkSwapAfterValidationStaysInWorkspace(t *testing.T) {
	t.Run("memory-write", func(t *testing.T) {
		root, outside := t.TempDir(), t.TempDir()
		insideDir := filepath.Join(root, ".featheragent")
		if err := os.Mkdir(insideDir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(insideDir, "MEMORY.md"), []byte("inside"), 0600); err != nil {
			t.Fatal(err)
		}
		outsidePath := filepath.Join(outside, "MEMORY.md")
		if err := os.WriteFile(outsidePath, []byte("outside secret"), 0600); err != nil {
			t.Fatal(err)
		}
		fs, err := NewFileSystem(root)
		if err != nil {
			t.Fatal(err)
		}
		validated, err := fs.resolve(filepath.Join(".featheragent", "MEMORY.md"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(insideDir, filepath.Join(root, ".featheragent-original")); err != nil {
			t.Fatal(err)
		}
		makeDirectoryEscapeLink(t, insideDir, outside)
		previous := hashBytes([]byte("inside"))
		if err := fs.atomicWritePath(validated, []byte("changed"), &previous); err == nil {
			t.Fatal("memory write followed a directory link swapped in after path validation")
		}
		if _, err := (&MemoryTool{FS: fs}).Execute(context.Background(), json.RawMessage(`{"action":"write","content":"changed"}`)); err == nil {
			t.Fatal("memory tool wrote through a directory link")
		}
		got, err := os.ReadFile(outsidePath)
		if err != nil || string(got) != "outside secret" {
			t.Fatalf("outside fixture changed: %q, %v", got, err)
		}
		if got, err := os.ReadFile(filepath.Join(root, ".featheragent-original", "MEMORY.md")); err != nil || string(got) != "inside" {
			t.Fatalf("inside fixture changed: %q, %v", got, err)
		}
	})

	t.Run("todo-write", func(t *testing.T) {
		root, outside := t.TempDir(), t.TempDir()
		insideDir := filepath.Join(root, ".featheragent")
		if err := os.Mkdir(insideDir, 0700); err != nil {
			t.Fatal(err)
		}
		insidePath := filepath.Join(insideDir, "todos.json")
		if err := os.WriteFile(insidePath, []byte("{}\n"), 0600); err != nil {
			t.Fatal(err)
		}
		outsidePath := filepath.Join(outside, "todos.json")
		if err := os.WriteFile(outsidePath, []byte("outside secret"), 0600); err != nil {
			t.Fatal(err)
		}
		tool := &TodoTool{WorkDir: root, Path: insidePath}
		if err := os.Rename(insideDir, filepath.Join(root, ".featheragent-original")); err != nil {
			t.Fatal(err)
		}
		makeDirectoryEscapeLink(t, insideDir, outside)
		state := TodoState{Revision: 1, Items: []TodoItem{{ID: "a", Content: "escaped", Status: TodoPending}}}
		if err := tool.persistLocked(state); err == nil {
			t.Fatal("todo write followed a directory link swapped in after path validation")
		}
		got, err := os.ReadFile(outsidePath)
		if err != nil || string(got) != "outside secret" {
			t.Fatalf("outside fixture changed: %q, %v", got, err)
		}
	})

	t.Run("todo-read", func(t *testing.T) {
		root, outside := t.TempDir(), t.TempDir()
		insideDir := filepath.Join(root, ".featheragent")
		if err := os.Mkdir(insideDir, 0700); err != nil {
			t.Fatal(err)
		}
		insidePath := filepath.Join(insideDir, "todos.json")
		if err := os.WriteFile(insidePath, []byte(`{"revision":1,"items":[{"id":"a","content":"inside","status":"pending"}]}`), 0600); err != nil {
			t.Fatal(err)
		}
		outsidePath := filepath.Join(outside, "todos.json")
		if err := os.WriteFile(outsidePath, []byte(`{"revision":9,"items":[{"id":"x","content":"outside secret","status":"pending"}]}`), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(insideDir, filepath.Join(root, ".featheragent-original")); err != nil {
			t.Fatal(err)
		}
		makeDirectoryEscapeLink(t, insideDir, outside)
		if state, err := loadTodoState(root, insidePath); err == nil {
			t.Fatalf("todo read followed a directory link swapped in after path validation: %+v", state)
		}
		if _, err := NewTodoTool(root); err == nil {
			t.Fatal("todo bind read through a directory link")
		}
		got, err := os.ReadFile(outsidePath)
		if err != nil || !strings.Contains(string(got), "outside secret") {
			t.Fatalf("outside fixture changed: %q, %v", got, err)
		}
	})
}

func makeDirectoryEscapeLink(t *testing.T, link, target string) {
	t.Helper()
	if err := os.Symlink(target, link); err == nil {
		return
	} else if runtime.GOOS != "windows" {
		t.Fatal(err)
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("create directory junction: %v: %s", err, strings.TrimSpace(string(out)))
	}
}
