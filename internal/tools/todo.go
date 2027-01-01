package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/featheragent/featheragent/internal/agent"
)

type TodoStatus string

const (
	TodoPending    TodoStatus = "pending"
	TodoInProgress TodoStatus = "in_progress"
	TodoCompleted  TodoStatus = "completed"
	TodoCancelled  TodoStatus = "cancelled"
)

type TodoItem struct {
	ID      string     `json:"id"`
	Content string     `json:"content"`
	Status  TodoStatus `json:"status"`
}

type TodoState struct {
	Revision int64      `json:"revision"`
	Items    []TodoItem `json:"items"`
}

// TodoTool maintains one owner-scoped checklist across turns, compaction and
// session recovery. State is stored outside the conversation; legacy callers
// use .featheragent/todos.json, while sessions and agents use an owner file.
type TodoTool struct {
	WorkDir string
	Path    string

	mu    sync.Mutex
	state TodoState
}

var todoID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

func NewTodoTool(workDir string) (*TodoTool, error) {
	tool := &TodoTool{}
	if err := tool.BindSession(workDir, "", nil); err != nil {
		return nil, err
	}
	return tool, nil
}

// NewTodoToolFor opens the checklist owned by one independent session or
// agent. Owners are reduced to a safe filename so nested agents cannot escape
// the project todo directory.
func NewTodoToolFor(workDir, owner string) (*TodoTool, error) {
	tool := &TodoTool{}
	if err := tool.BindSession(workDir, owner, nil); err != nil {
		return nil, err
	}
	return tool, nil
}

// BindSession points the tool at one session/agent owner and loads that
// owner's checklist. persisted is an optional todo_updated payload from the
// session record; it is used only when it is newer than the owner file, which
// also recovers older sessions that predate owner-scoped sidecars.
func (t *TodoTool) BindSession(workDir, owner string, persisted []byte) error {
	return t.bindSession(workDir, owner, persisted, true)
}

// BindCandidateSession loads only the canonical owner sidecar. It deliberately
// skips session-record migration so candidate activation never needs to write it.
func (t *TodoTool) BindCandidateSession(workDir, owner string) error {
	return t.bindSession(workDir, owner, nil, false)
}

func (t *TodoTool) bindSession(workDir, owner string, persisted []byte, migrate bool) error {
	abs, err := filepath.Abs(workDir)
	if err != nil {
		return err
	}
	relative := filepath.Join(".featheragent", "todos.json")
	if scoped := todoOwner(owner); scoped != "" {
		relative = filepath.Join(".featheragent", "todos", scoped+".json")
	}
	path := filepath.Join(abs, relative)
	state, err := loadTodoState(abs, path)
	if err != nil {
		return err
	}
	restored := false
	if len(persisted) > 0 {
		var candidate TodoState
		if err := json.Unmarshal(persisted, &candidate); err == nil && validateTodoState(candidate) == nil && candidate.Revision > state.Revision {
			state = candidate
			restored = true
		}
	}
	t.mu.Lock()
	t.WorkDir = abs
	t.Path = path
	t.state = state
	if restored && migrate {
		err = t.persistLocked(state)
	}
	t.mu.Unlock()
	return err
}

func loadTodoState(workDir, path string) (TodoState, error) {
	root, relative, err := openWorkspaceRoot(workDir, path)
	if errors.Is(err, os.ErrNotExist) {
		return TodoState{}, nil
	}
	if err != nil {
		return TodoState{}, err
	}
	defer root.Close()
	data, err := root.ReadFile(relative)
	if errors.Is(err, os.ErrNotExist) {
		return TodoState{}, nil
	}
	if err != nil {
		return TodoState{}, err
	}
	var state TodoState
	if err := json.Unmarshal(data, &state); err != nil {
		return TodoState{}, fmt.Errorf("decode todo state: %w", err)
	}
	if err := validateTodoState(state); err != nil {
		return TodoState{}, err
	}
	return state, nil
}

func todoOwner(owner string) string {
	owner = strings.TrimSpace(owner)
	var out strings.Builder
	for _, r := range strings.ToLower(owner) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			out.WriteRune(r)
		} else {
			out.WriteByte('-')
		}
	}
	return strings.Trim(out.String(), "-")
}

func (t *TodoTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{Name: "todo", Description: "Read, replace or merge the session task list; omit todos to read.", Parameters: json.RawMessage(`{"type":"object","properties":{"todos":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string"},"content":{"type":"string"},"status":{"type":"string","enum":["pending","in_progress","completed","cancelled"]}},"required":["content","status"]}},"merge":{"type":"boolean"}}}`)}
}

func (t *TodoTool) Execute(ctx context.Context, raw json.RawMessage) (string, error) {
	return t.ExecuteWithEvents(ctx, raw, nil)
}

func (t *TodoTool) ExecuteWithEvents(ctx context.Context, raw json.RawMessage, emit func(agent.ToolEvent) bool) (string, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return "", err
	}
	var input struct {
		Todos []TodoItem `json:"todos"`
		Merge bool       `json:"merge"`
	}
	if value, ok := fields["todos"]; ok {
		if err := json.Unmarshal(value, &input.Todos); err != nil {
			return "", err
		}
	}
	if value, ok := fields["merge"]; ok {
		if err := json.Unmarshal(value, &input.Merge); err != nil {
			return "", err
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	_, provided := fields["todos"]
	if provided {
		next, err := mergeTodos(t.state.Items, input.Todos, input.Merge, t.state.Revision+1)
		if err != nil {
			return "", err
		}
		next.Revision = t.state.Revision + 1
		if err := validateTodoState(next); err != nil {
			return "", err
		}
		if err := t.persistLocked(next); err != nil {
			return "", err
		}
		t.state = next
	}
	if emit != nil {
		payload, _ := json.Marshal(t.state)
		if !emit(agent.ToolEvent{Type: agent.EventTodoUpdated, Data: payload}) {
			return "", ctx.Err()
		}
	}
	return formatTodoState(t.state), nil
}

// Snapshot returns a copy for an interactive client to restore an existing
// checklist when a session resumes.
func (t *TodoTool) Snapshot() TodoState {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := TodoState{Revision: t.state.Revision, Items: append([]TodoItem(nil), t.state.Items...)}
	return out
}

func (t *TodoTool) persistLocked(state TodoState) error {
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	root, relative, err := openWorkspaceRoot(t.WorkDir, t.Path)
	if err != nil {
		return err
	}
	defer root.Close()
	var expected *string
	if current, err := root.ReadFile(relative); err == nil {
		hash := hashBytes(current)
		expected = &hash
	} else if errors.Is(err, os.ErrNotExist) {
		hash := hashBytes(nil)
		expected = &hash
	} else {
		return err
	}
	return atomicWriteInRoot(root, relative, append(data, '\n'), expected)
}

func mergeTodos(existing, incoming []TodoItem, merge bool, revision int64) (TodoState, error) {
	if !merge {
		out := make([]TodoItem, 0, len(incoming))
		seen := map[string]bool{}
		for i, item := range incoming {
			item.Content = strings.TrimSpace(item.Content)
			if item.Content == "" {
				return TodoState{}, errors.New("todo content must not be empty")
			}
			if item.Status == "" {
				item.Status = TodoPending
			}
			if !validTodoStatus(item.Status) {
				return TodoState{}, fmt.Errorf("invalid todo status %q", item.Status)
			}
			if item.ID == "" {
				item.ID = fmt.Sprintf("t-%d-%d", revision, i+1)
			}
			if !todoID.MatchString(item.ID) || seen[item.ID] {
				return TodoState{}, fmt.Errorf("invalid or duplicate todo id %q", item.ID)
			}
			seen[item.ID] = true
			out = append(out, item)
		}
		return TodoState{Items: out}, nil
	}
	out := append([]TodoItem(nil), existing...)
	index := map[string]int{}
	for i, item := range out {
		index[item.ID] = i
	}
	for i, item := range incoming {
		item.Content = strings.TrimSpace(item.Content)
		if item.ID == "" {
			if item.Content == "" {
				return TodoState{}, errors.New("new todo content must not be empty")
			}
			item.ID = fmt.Sprintf("t-%d-%d", revision, i+1)
			if _, exists := index[item.ID]; exists {
				return TodoState{}, fmt.Errorf("generated todo id %q collides", item.ID)
			}
		}
		if at, ok := index[item.ID]; ok {
			if item.Content != "" {
				out[at].Content = item.Content
			}
			if item.Status != "" {
				if !validTodoStatus(item.Status) {
					return TodoState{}, fmt.Errorf("invalid todo status %q", item.Status)
				}
				out[at].Status = item.Status
			}
		} else {
			if item.Content == "" || item.Status == "" {
				return TodoState{}, fmt.Errorf("new todo %q requires content and status", item.ID)
			}
			if !todoID.MatchString(item.ID) || !validTodoStatus(item.Status) {
				return TodoState{}, fmt.Errorf("invalid todo %q", item.ID)
			}
			out = append(out, item)
			index[item.ID] = len(out) - 1
		}
	}
	return TodoState{Items: out}, nil
}

func validateTodoState(state TodoState) error {
	seen := map[string]bool{}
	for _, item := range state.Items {
		if !todoID.MatchString(item.ID) || seen[item.ID] {
			return fmt.Errorf("invalid or duplicate todo id %q", item.ID)
		}
		if strings.TrimSpace(item.Content) == "" || !validTodoStatus(item.Status) {
			return fmt.Errorf("invalid todo %q", item.ID)
		}
		seen[item.ID] = true
	}
	return nil
}

func validTodoStatus(status TodoStatus) bool {
	switch status {
	case TodoPending, TodoInProgress, TodoCompleted, TodoCancelled:
		return true
	default:
		return false
	}
}

func formatTodoState(state TodoState) string {
	counts := map[TodoStatus]int{}
	for _, item := range state.Items {
		counts[item.Status]++
	}
	var out strings.Builder
	fmt.Fprintf(&out, "revision: %d\ncompleted: %d/%d\npending: %d\nin_progress: %d\ncancelled: %d\n", state.Revision, counts[TodoCompleted], len(state.Items), counts[TodoPending], counts[TodoInProgress], counts[TodoCancelled])
	for _, item := range state.Items {
		fmt.Fprintf(&out, "- [%s] %s %s\n", item.Status, item.ID, item.Content)
	}
	text := strings.TrimRight(out.String(), "\n")
	if shown, truncated := truncateText(text, 32<<10); truncated {
		return shown + "\n[checklist output truncated]"
	}
	return text
}
