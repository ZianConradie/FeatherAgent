package sessions

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// SetTitle persists a user-visible title in session metadata.
func (s *Store) SetTitle(id, title string) error {
	title = strings.TrimSpace(title)
	if title == "" {
		return errors.New("session title cannot be empty")
	}
	if utf8.RuneCountInString(title) > 120 {
		return errors.New("session title is too long")
	}
	if !validID(id) {
		return errors.New("invalid session id")
	}
	process, err := s.processLock(id)
	if err != nil {
		return err
	}
	defer unlockProcess(process)
	path := filepath.Join(s.Root, id, "session.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var m Metadata
	if err = json.Unmarshal(data, &m); err != nil {
		return err
	}
	if m.ID != id {
		return errors.New("session metadata mismatch")
	}
	m.Title = title
	data, err = json.Marshal(m)
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0600)
}

// PromptTitle derives a compact title locally without an additional model request.
func PromptTitle(prompt string) string {
	prompt = strings.Join(strings.Fields(prompt), " ")
	if prompt == "" {
		return ""
	}
	r := []rune(prompt)
	if len(r) > 64 {
		prompt = string(r[:61]) + "…"
	}
	return prompt
}
