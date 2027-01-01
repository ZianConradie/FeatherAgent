package tools

import (
	"bytes"
	cryptorand "crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	defaultMaxFileBytes   = 32 << 20
	defaultMaxOutputBytes = 32 << 10
	defaultMaxLines       = 5000
	// maxStoredVersionBytes bounds the retained content copy used for exact
	// differential reads. Larger files conservatively return complete pages.
	maxStoredVersionBytes = 4 << 20
	// maxRetainedVersionBytes bounds total retained content across paths.
	maxRetainedVersionBytes = 32 << 20
)

type byteRange struct{ start, end int }
type readState struct {
	hash       string
	size       int
	generation uint64
	ranges     []byteRange
	whole      bool
	ownFull    bool
	repeated   map[string]int
	// content is the exact file version last read while its page ranges were
	// displayed to the model. It is cleared on compaction and bounded in size.
	content []byte
}

// readSnapshot is an immutable copy of the read availability captured before
// a read updates the file's state. It is used to decide whether an exact
// differential base is still available to the model.
type readSnapshot struct {
	hash       string
	size       int
	generation uint64
	ranges     []byteRange
	whole      bool
	content    []byte
}

// FileSystem shares path locks and read/baseline knowledge across file tools.
type FileSystem struct {
	WorkDir        string
	MaxFileBytes   int64
	MaxOutputBytes int
	MaxLines       int
	mu             sync.Mutex
	lockMu         *sync.Mutex
	locks          map[string]*sync.Mutex
	states         map[string]*readState
	generation     uint64
	versionBytes   int
}

func NewFileSystem(workDir string) (*FileSystem, error) {
	abs, err := filepath.Abs(workDir)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, fmt.Errorf("working directory: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("working directory %q is not a directory", abs)
	}
	canonical, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("resolve working directory: %w", err)
	}
	return &FileSystem{WorkDir: canonical, MaxFileBytes: defaultMaxFileBytes, MaxOutputBytes: defaultMaxOutputBytes, MaxLines: defaultMaxLines, lockMu: &sync.Mutex{}, locks: map[string]*sync.Mutex{}, states: map[string]*readState{}}, nil
}

// Fork returns an independent read/dedup view that shares the same path locks
// as the parent. Parallel agents therefore serialize writes to one file while
// keeping separate context-generation and stale-read knowledge.
func (f *FileSystem) Fork() *FileSystem {
	if f == nil {
		return nil
	}
	lockMu := f.lockMu
	if lockMu == nil {
		lockMu = &sync.Mutex{}
	}
	return &FileSystem{
		WorkDir: f.WorkDir, MaxFileBytes: f.MaxFileBytes, MaxOutputBytes: f.MaxOutputBytes, MaxLines: f.MaxLines,
		lockMu: lockMu, locks: f.locks, states: map[string]*readState{}, generation: f.generation,
	}
}

func (f *FileSystem) limits() (int64, int, int) {
	maxFile, maxOutput, maxLines := f.MaxFileBytes, f.MaxOutputBytes, f.MaxLines
	if maxFile <= 0 {
		maxFile = defaultMaxFileBytes
	}
	if maxOutput <= 0 {
		maxOutput = defaultMaxOutputBytes
	}
	if maxLines <= 0 {
		maxLines = defaultMaxLines
	}
	return maxFile, maxOutput, maxLines
}

func (f *FileSystem) pathLock(path string) func() {
	lockMu := f.lockMu
	if lockMu == nil {
		lockMu = &sync.Mutex{}
	}
	lockMu.Lock()
	if f.locks == nil {
		f.locks = map[string]*sync.Mutex{}
	}
	lock := f.locks[path]
	if lock == nil {
		lock = &sync.Mutex{}
		f.locks[path] = lock
	}
	lockMu.Unlock()
	lock.Lock()
	return lock.Unlock
}

// resolve canonicalizes existing symlinks and the nearest existing parent.
func (f *FileSystem) resolve(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errors.New("path is required")
	}
	abs, err := filepath.Abs(path)
	if !filepath.IsAbs(path) {
		abs, err = filepath.Abs(filepath.Join(f.WorkDir, path))
	}
	if err != nil {
		return "", err
	}
	root, rootErr := resolveExistingPath(f.WorkDir)
	if rootErr != nil {
		root, rootErr = filepath.Abs(f.WorkDir)
	}
	if rootErr != nil {
		return "", rootErr
	}
	resolved, err := resolveExistingPath(abs)
	if err == nil {
		resolved = filepath.Clean(resolved)
		if !withinPath(root, resolved) {
			return "", errors.New("path escapes the working directory")
		}
		return resolved, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("resolve path: %w", err)
	}
	parent, base := filepath.Dir(abs), filepath.Base(abs)
	for {
		resolved, statErr := resolveExistingPath(parent)
		if statErr == nil {
			resolved = filepath.Join(resolved, base)
			if !withinPath(root, resolved) {
				return "", errors.New("path escapes the working directory")
			}
			return resolved, nil
		}
		if !errors.Is(statErr, fs.ErrNotExist) {
			return "", fmt.Errorf("resolve parent: %w", statErr)
		}
		next := filepath.Dir(parent)
		if next == parent {
			return filepath.Clean(abs), nil
		}
		base = filepath.Join(filepath.Base(parent), base)
		parent = next
	}
}

func withinPath(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func protectedPath(path string) bool {
	// Windows filesystem lookups are case-insensitive. Apply the same
	// normalization on every platform so reserved directory names cannot be
	// bypassed by case changes when a workspace is shared across OSes.
	p := strings.ToLower(filepath.ToSlash(filepath.Clean(path)))
	base := filepath.Base(p)
	for _, root := range []string{"/proc", "/sys", "/dev", "/.git"} {
		if p == root || strings.HasPrefix(p, root+"/") {
			return true
		}
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".git" {
			return true
		}
	}
	for _, suffix := range []string{"/.ssh", "/.aws", "/.gnupg", "/.claude", "/.config/featheragent"} {
		if strings.HasSuffix(p, suffix) || strings.Contains(p, suffix+"/") {
			return true
		}
	}
	if base == ".env" || strings.HasPrefix(base, ".env.") && base != ".env.example" && base != ".env.sample" && base != ".env.template" {
		return true
	}
	switch base {
	case "id_rsa", "id_ed25519", "id_ecdsa", "id_dsa", "authorized_keys", "known_hosts", "credentials", "credentials.json", "secrets.json", ".netrc", ".npmrc", ".pypirc", ".envrc":
		return true
	}
	ext := strings.ToLower(filepath.Ext(base))
	switch ext {
	case ".pem", ".key", ".p12", ".pfx", ".keystore":
		return true
	}
	return false
}

func (f *FileSystem) readLocked(path string) ([]byte, string, error) {
	if protectedPath(path) {
		return nil, "", fmt.Errorf("refusing to access protected file %q", path)
	}
	root, relative, err := f.openRootPath(path)
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	file, err := root.Open(relative)
	if err != nil {
		return nil, "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, "", err
	}
	if !info.Mode().IsRegular() {
		return nil, "", fmt.Errorf("refusing non-regular file %q", path)
	}
	maxFile, _, _ := f.limits()
	if info.Size() > maxFile {
		return nil, "", fmt.Errorf("file exceeds %d-byte limit", maxFile)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxFile+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(data)) > maxFile {
		return nil, "", fmt.Errorf("file exceeds %d-byte limit", maxFile)
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return nil, "", fmt.Errorf("binary or invalid UTF-8 file %q is unsupported", path)
	}
	if bytes.Contains(data, []byte("-----BEGIN ")) && bytes.Contains(data, []byte("PRIVATE KEY-----")) {
		return nil, "", fmt.Errorf("refusing to expose private-key material in %q", path)
	}
	sum := sha256.Sum256(data)
	return data, hex.EncodeToString(sum[:]), nil
}

// openWorkspaceRoot opens workDir as an os.Root and converts path to a
// root-relative name. The Root operation is the final boundary check, so a
// symlink swap after path validation cannot redirect file access outside the
// workspace.
func openWorkspaceRoot(workDir, path string) (*os.Root, string, error) {
	relative, err := filepath.Rel(workDir, path)
	if err != nil || relative == ".." || filepath.IsAbs(relative) || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return nil, "", errors.New("path escapes the working directory")
	}
	root, err := os.OpenRoot(workDir)
	if err != nil {
		return nil, "", fmt.Errorf("open working directory: %w", err)
	}
	return root, relative, nil
}

// openRootPath opens the selected workspace as an os.Root and converts an
// already validated path to a root-relative name.
func (f *FileSystem) openRootPath(path string) (*os.Root, string, error) {
	return openWorkspaceRoot(f.WorkDir, path)
}

func (f *FileSystem) lstatPath(path string) (os.FileInfo, error) {
	root, relative, err := f.openRootPath(path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.Lstat(relative)
}

// atomicWritePath keeps workspace writes inside os.Root even if a parent
// directory is replaced by a symlink after the earlier validation and read.
func (f *FileSystem) atomicWritePath(path string, data []byte, expected *string) error {
	root, relative, err := f.openRootPath(path)
	if err != nil {
		return err
	}
	defer root.Close()
	return atomicWriteInRoot(root, relative, data, expected)
}

// atomicWriteInRoot performs the write entirely through root so callers that
// already opened the workspace boundary share the same containment guarantee.
func atomicWriteInRoot(root *os.Root, relative string, data []byte, expected *string) error {
	dir := filepath.Dir(relative)
	if err := root.MkdirAll(dir, 0700); err != nil {
		return err
	}
	mode := os.FileMode(0600)
	if info, statErr := root.Stat(relative); statErr == nil {
		mode = info.Mode().Perm() & 0777
	} else if !errors.Is(statErr, fs.ErrNotExist) {
		return statErr
	}

	var tempRelative string
	var temp *os.File
	var err error
	for attempt := 0; attempt < 10; attempt++ {
		random := make([]byte, 16)
		if _, err := cryptorand.Read(random); err != nil {
			return err
		}
		tempRelative = filepath.Join(dir, ".featheragent-"+hex.EncodeToString(random)+".tmp")
		temp, err = root.OpenFile(tempRelative, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	if temp == nil {
		return errors.New("unable to create a unique temporary file")
	}
	ok := false
	defer func() {
		_ = temp.Close()
		if !ok {
			_ = root.Remove(tempRelative)
		}
	}()
	if err := temp.Chmod(mode); err != nil {
		return err
	}
	if _, err := temp.Write(data); err != nil {
		return err
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if expected != nil {
		current, readErr := root.ReadFile(relative)
		if errors.Is(readErr, fs.ErrNotExist) {
			if *expected != hashBytes(nil) {
				return errors.New("file became stale before write")
			}
		} else if readErr != nil {
			return readErr
		} else if hashBytes(current) != *expected {
			return errors.New("file changed before write; refusing stale write")
		}
	}
	if err := root.Rename(tempRelative, relative); err != nil {
		return err
	}
	if err := syncRootDir(root, dir); err != nil {
		return err
	}
	ok = true
	return nil
}

func (f *FileSystem) state(path, hash string, size int) *readState {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.states[path]
	if s == nil || s.hash != hash || s.size != size || s.generation != f.generation {
		f.dropContentLocked(s)
		s = &readState{hash: hash, size: size, generation: f.generation, repeated: map[string]int{}}
		f.states[path] = s
	}
	return s
}

func (f *FileSystem) dropContentLocked(s *readState) {
	if s == nil || s.content == nil {
		return
	}
	f.versionBytes -= len(s.content)
	if f.versionBytes < 0 {
		f.versionBytes = 0
	}
	s.content = nil
}

func (f *FileSystem) snapshot(path string) *readSnapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.states[path]
	if s == nil {
		return nil
	}
	snap := &readSnapshot{
		hash:       s.hash,
		size:       s.size,
		generation: s.generation,
		ranges:     append([]byteRange(nil), s.ranges...),
		whole:      s.whole,
		content:    s.content,
	}
	return snap
}

func (f *FileSystem) recordRead(path, hash string, size, start, end int, key string, data []byte) (int, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.states[path]
	if s == nil || s.hash != hash || s.size != size || s.generation != f.generation {
		f.dropContentLocked(s)
		s = &readState{hash: hash, size: size, generation: f.generation, repeated: map[string]int{}}
		f.states[path] = s
	}
	if len(data) > 0 && len(data) <= maxStoredVersionBytes && f.versionBytes+len(data) <= maxRetainedVersionBytes {
		if s.content == nil {
			s.content = data
			f.versionBytes += len(data)
		}
	}
	s.repeated[key]++
	count := s.repeated[key]
	if start < end {
		s.ranges = append(s.ranges, byteRange{start, end})
		s.ranges = mergeRanges(s.ranges)
	}
	s.whole = size == 0 || len(s.ranges) == 1 && s.ranges[0].start == 0 && s.ranges[0].end >= size
	return count, s.whole
}

func mergeRanges(ranges []byteRange) []byteRange {
	sort.Slice(ranges, func(i, j int) bool { return ranges[i].start < ranges[j].start })
	out := ranges[:0]
	for _, item := range ranges {
		if len(out) == 0 || item.start > out[len(out)-1].end {
			out = append(out, item)
			continue
		}
		if item.end > out[len(out)-1].end {
			out[len(out)-1].end = item.end
		}
	}
	return out
}

func (f *FileSystem) knows(path, hash string, size, start, end int, whole bool) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.states[path]
	if s == nil || s.hash != hash || s.size != size || s.generation != f.generation {
		return false
	}
	if whole {
		return s.whole
	}
	for _, r := range s.ranges {
		if r.start <= start && r.end >= end {
			return true
		}
	}
	return false
}

func (f *FileSystem) invalidate(path string) {
	f.mu.Lock()
	f.dropContentLocked(f.states[path])
	delete(f.states, path)
	f.mu.Unlock()
}

// InvalidateReads is the integration point for future context compaction.
func (f *FileSystem) InvalidateReads() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.generation++
	for _, state := range f.states {
		state.generation = f.generation
		state.repeated = map[string]int{}
		// Any version content may no longer be present in active model
		// context after compaction, so differential bases are unavailable.
		f.dropContentLocked(state)
		if !state.ownFull {
			state.ranges, state.whole = nil, false
		}
	}
	return f.generation
}

// ContextGeneration returns the generation used to scope read-deduplication state.
func (f *FileSystem) ContextGeneration() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.generation
}

func (f *FileSystem) establishFull(path string, data []byte) {
	sum := sha256.Sum256(data)
	f.mu.Lock()
	f.dropContentLocked(f.states[path])
	state := &readState{hash: hex.EncodeToString(sum[:]), size: len(data), generation: f.generation, ranges: []byteRange{{0, len(data)}}, whole: true, ownFull: true, repeated: map[string]int{}}
	if len(data) > 0 && len(data) <= maxStoredVersionBytes && f.versionBytes+len(data) <= maxRetainedVersionBytes {
		state.content = data
		f.versionBytes += len(data)
	}
	f.states[path] = state
	f.mu.Unlock()
}

func (f *FileSystem) requireKnown(path, hash string, data []byte, old string, all bool) error {
	if old == "" {
		return errors.New("old_string must not be empty")
	}
	if !f.knows(path, hash, len(data), 0, len(data), true) {
		// A partial read can authorize an edit only where the exact match was shown.
		for at := 0; at <= len(data)-len(old); at++ {
			idx := bytes.Index(data[at:], []byte(old))
			if idx < 0 {
				break
			}
			start := at + idx
			end := start + len(old)
			if f.knows(path, hash, len(data), start, end, false) {
				return nil
			}
			at = start
		}
		return errors.New("read the unchanged target text with read_file before editing")
	}
	return nil
}
