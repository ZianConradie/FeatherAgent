package sessions

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/config"
)

const MaxRecordBytes = 16 << 20

type Metadata struct {
	ID         string    `json:"id"`
	Title      string    `json:"title,omitempty"`
	WorkingDir string    `json:"working_dir"`
	CreatedAt  time.Time `json:"created_at"`
}

type Record struct {
	ID         string           `json:"id,omitempty"`
	Type       string           `json:"type"`
	At         time.Time        `json:"at"`
	Content    string           `json:"content,omitempty"`
	Call       *agent.ToolCall  `json:"call,omitempty"`
	Calls      []agent.ToolCall `json:"calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
	ToolName   string           `json:"tool_name,omitempty"`
	Output     string           `json:"output,omitempty"`
	// ModelOutput is the compact, validated model-facing representation of a
	// tool result. Output remains the original human-facing tool result.
	ModelOutput string `json:"model_output,omitempty"`
	Error       string `json:"error,omitempty"`
	AgentID     string `json:"agent_id,omitempty"`
	// Context is a compacted replacement context. The original records remain
	// untouched; replay starts from the latest context and appends later records.
	Context       []agent.Message `json:"context,omitempty"`
	Duration      time.Duration   `json:"duration,omitempty"`
	Data          json.RawMessage `json:"data,omitempty"`
	WorkerProfile string          `json:"worker_profile,omitempty"`
	WorkerTask    string          `json:"worker_task,omitempty"`
	WorkerStatus  string          `json:"worker_status,omitempty"`
}

type Session struct {
	Metadata Metadata
	Messages []agent.Message
	Records  []Record
}

type Store struct {
	Root string
	mu   sync.Mutex
}

var storeLocks sync.Map

func (s *Store) lock() *sync.Mutex {
	v, _ := storeLocks.LoadOrStore(filepath.Clean(s.Root), &sync.Mutex{})
	return v.(*sync.Mutex)
}

func NewStore(root string) *Store { return &Store{Root: root} }

func DefaultStore() (*Store, error) {
	dir, err := config.UserConfigDir()
	if err != nil {
		return nil, err
	}
	return NewStore(filepath.Join(dir, "featheragent", "sessions")), nil
}

func (s *Store) Create(workingDir string) (Metadata, error) {
	lock := s.lock()
	lock.Lock()
	defer lock.Unlock()
	resolved, err := filepath.Abs(workingDir)
	if err != nil {
		return Metadata{}, err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return Metadata{}, fmt.Errorf("working directory: %w", err)
	}
	if !info.IsDir() {
		return Metadata{}, fmt.Errorf("working directory %q is not a directory", resolved)
	}
	if err := os.MkdirAll(s.Root, 0700); err != nil {
		return Metadata{}, err
	}
	id, err := newID()
	if err != nil {
		return Metadata{}, err
	}
	metadata := Metadata{ID: id, WorkingDir: resolved, CreatedAt: time.Now().UTC()}
	dir := filepath.Join(s.Root, id)
	if err := os.Mkdir(dir, 0700); err != nil {
		return Metadata{}, err
	}
	data, err := json.Marshal(metadata)
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, "session.json"), append(data, '\n'), 0600)
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		return Metadata{}, err
	}
	file, err := os.OpenFile(filepath.Join(dir, "events.jsonl"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		_ = os.RemoveAll(dir)
		return Metadata{}, err
	}
	if err := file.Close(); err != nil {
		return Metadata{}, err
	}
	return metadata, nil
}

func (s *Store) Append(id string, record Record) error {
	lock := s.lock()
	lock.Lock()
	defer lock.Unlock()
	if !validID(id) {
		return fmt.Errorf("invalid session id %q", id)
	}
	if record.Type == "" {
		return errors.New("session record type is required")
	}
	path := filepath.Join(s.Root, id, "events.jsonl")
	file, err := os.OpenFile(path, os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	end, err := recoverTail(file)
	if err != nil {
		return err
	}
	if _, err := file.Seek(end, io.SeekStart); err != nil {
		return err
	}
	if record.At.IsZero() {
		record.At = time.Now().UTC()
	}
	if record.ID == "" {
		id, err := newID()
		if err != nil {
			return err
		}
		record.ID = "r-" + id
	}
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if len(data)+1 > MaxRecordBytes {
		return fmt.Errorf("session record exceeds %d-byte limit", MaxRecordBytes)
	}
	if _, err := file.Write(append(data, '\n')); err != nil {
		return err
	}
	return file.Sync()
}

// recoverTail truncates only an unterminated trailing record; malformed complete records fail closed.
func recoverTail(file *os.File) (int64, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	reader := bufio.NewReader(file)
	var offset, lastGood int64
	for {
		line, err := reader.ReadBytes('\n')
		offset += int64(len(line))
		complete := len(line) > 0 && line[len(line)-1] == '\n'
		if complete {
			if len(line) > MaxRecordBytes {
				return 0, fmt.Errorf("session record exceeds %d-byte limit", MaxRecordBytes)
			}
			var record Record
			if json.Unmarshal(line[:len(line)-1], &record) != nil || record.Type == "" {
				return 0, fmt.Errorf("invalid JSONL record at byte %d", lastGood)
			}
			lastGood = offset
		}
		if err != nil {
			if err != io.EOF {
				return 0, err
			}
			break
		}
	}
	stat, err := file.Stat()
	if err != nil {
		return 0, err
	}
	if lastGood != stat.Size() {
		if err := file.Truncate(lastGood); err != nil {
			return 0, err
		}
	}
	return lastGood, nil
}

func (s *Store) Load(id string) (Session, error) {
	lock := s.lock()
	lock.Lock()
	defer lock.Unlock()
	if !validID(id) {
		return Session{}, fmt.Errorf("invalid session id %q", id)
	}
	dir := filepath.Join(s.Root, id)
	metadataBytes, err := os.ReadFile(filepath.Join(dir, "session.json"))
	if err != nil {
		return Session{}, err
	}
	var metadata Metadata
	if err := json.Unmarshal(metadataBytes, &metadata); err != nil {
		return Session{}, fmt.Errorf("decode session metadata: %w", err)
	}
	if metadata.ID != id || metadata.WorkingDir == "" {
		return Session{}, errors.New("session metadata is incomplete")
	}
	f, err := os.OpenFile(filepath.Join(dir, "events.jsonl"), os.O_RDWR, 0600)
	if err != nil {
		return Session{}, err
	}
	defer f.Close()
	if _, err := recoverTail(f); err != nil {
		return Session{}, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return Session{}, err
	}
	session := Session{Metadata: metadata}
	r := bufio.NewReader(f)
	for {
		line, readErr := r.ReadBytes('\n')
		if len(line) > MaxRecordBytes {
			return Session{}, fmt.Errorf("session record exceeds %d-byte limit", MaxRecordBytes)
		}
		if len(line) > 0 {
			var record Record
			if err := json.Unmarshal(line[:len(line)-1], &record); err != nil || record.Type == "" {
				return Session{}, errors.New("decode session record: invalid JSONL record")
			}
			if record.ID == "" {
				record.ID = fmt.Sprintf("legacy-%d", len(session.Records))
			}
			session.Records = append(session.Records, record)
		}
		if readErr != nil {
			if readErr != io.EOF {
				return Session{}, readErr
			}
			break
		}
	}
	session.Messages = replay(session.Records)
	return session, nil
}

func (s *Store) List() ([]Metadata, error) {
	lock := s.lock()
	lock.Lock()
	defer lock.Unlock()
	entries, err := os.ReadDir(s.Root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var sessions []Metadata
	for _, entry := range entries {
		if !entry.IsDir() || !validID(entry.Name()) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.Root, entry.Name(), "session.json"))
		if err != nil {
			continue
		}
		var metadata Metadata
		if json.Unmarshal(data, &metadata) == nil && metadata.ID == entry.Name() && metadata.WorkingDir != "" {
			sessions = append(sessions, metadata)
		}
	}
	sort.Slice(sessions, func(i, j int) bool { return sessions[i].CreatedAt.After(sessions[j].CreatedAt) })
	return sessions, nil
}

func replay(records []Record) []agent.Message {
	var messages []agent.Message
	pending := map[string]bool{}
	for _, record := range records {
		switch record.Type {
		case "compaction":
			if len(record.Context) > 0 {
				messages = cloneMessages(record.Context)
			}
		case "user_message", "steering_message", "agent_message":
			content := record.Content
			if record.Type == "steering_message" {
				content = "Steering guidance: " + content
			}
			messages = append(messages, agent.Message{Role: "user", Content: content})

		case "reasoning_delta", "reasoning_summary", "reasoning_block":
			// Intentionally excluded from model conversation context.
		case "assistant_delta":
			if len(messages) == 0 || messages[len(messages)-1].Role != "assistant" || len(messages[len(messages)-1].ToolCalls) > 0 {
				messages = append(messages, agent.Message{Role: "assistant"})
			}
			messages[len(messages)-1].Content += record.Content
		case "tool_calls":
			if len(record.Calls) == 0 {
				continue
			}
			if len(messages) == 0 || messages[len(messages)-1].Role != "assistant" || len(messages[len(messages)-1].ToolCalls) > 0 {
				messages = append(messages, agent.Message{Role: "assistant"})
			}
			messages[len(messages)-1].ToolCalls = append(messages[len(messages)-1].ToolCalls, record.Calls...)
			for _, call := range record.Calls {
				pending[call.ID] = true
			}
		case "tool_result":
			if !pending[record.ToolCallID] {
				continue
			}
			content := record.Output
			if record.Error != "" {
				content = "tool error: " + record.Error
			}
			if record.ModelOutput != "" {
				content = record.ModelOutput
			}
			messages = append(messages, agent.Message{Role: "tool", ToolCallID: record.ToolCallID, Content: content})
			delete(pending, record.ToolCallID)
		}
	}
	for _, message := range messages {
		if message.Role != "assistant" || len(message.ToolCalls) == 0 {
			continue
		}
		for _, call := range message.ToolCalls {
			if pending[call.ID] {
				messages = append(messages, agent.Message{Role: "tool", ToolCallID: call.ID, Content: "not executed: previous turn interrupted"})
				delete(pending, call.ID)
			}
		}
	}
	return messages
}

// LatestTodo returns the payload of the most recent todo_updated record.
// Todo state lives in an owner-scoped sidecar file, but session records remain
// the durable fallback for sessions created before owners were session-scoped.
func LatestTodo(records []Record) []byte {
	for i := len(records) - 1; i >= 0; i-- {
		if records[i].Type == "todo_updated" && len(records[i].Content) > 0 {
			return append([]byte(nil), []byte(records[i].Content)...)
		}
	}
	return nil
}

func cloneMessages(messages []agent.Message) []agent.Message {
	out := make([]agent.Message, len(messages))
	copy(out, messages)
	for i := range out {
		if out[i].ToolCalls != nil {
			out[i].ToolCalls = append([]agent.ToolCall(nil), out[i].ToolCalls...)
		}
	}
	return out
}

func newID() (string, error) {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(bytes[:]), nil
}

func validID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil && !strings.ContainsAny(id, `/\\`)
}
