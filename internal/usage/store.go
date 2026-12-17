package usage

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/featheragent/featheragent/internal/config"
)

// Event is one persisted model-call or RTK-savings record.
type Event struct {
	Type                         string    `json:"type"`
	At                           time.Time `json:"at"`
	SessionID                    string    `json:"session_id,omitempty"`
	AgentID                      string    `json:"agent_id,omitempty"`
	Model                        string    `json:"model,omitempty"`
	Category                     string    `json:"category,omitempty"`
	InputTokens                  int       `json:"input_tokens,omitempty"`
	OutputTokens                 int       `json:"output_tokens,omitempty"`
	CachedTokens                 int       `json:"cached_tokens,omitempty"`
	CacheCreationTokens          int       `json:"cache_creation_tokens,omitempty"`
	ReasoningTokens              int       `json:"reasoning_tokens,omitempty"`
	CachedKnown                  bool      `json:"cached_known,omitempty"`
	CacheCreationKnown           bool      `json:"cache_creation_known,omitempty"`
	ReasoningKnown               bool      `json:"reasoning_known,omitempty"`
	ProviderCostUSD              *float64  `json:"provider_cost_usd,omitempty"`
	CacheSavingsUSD              *float64  `json:"estimated_cache_savings_usd,omitempty"`
	PreserveCostUSD              *float64  `json:"estimated_preserve_cost_usd,omitempty"`
	RebuildCostUSD               *float64  `json:"estimated_rebuild_cost_usd,omitempty"`
	CacheConfidence              float64   `json:"cache_decision_confidence,omitempty"`
	EstimatedKeepaliveSavingsUSD *float64  `json:"estimated_net_keepalive_savings_usd,omitempty"`
	Reported                     bool      `json:"reported,omitempty"`
	PromptTokens                 int       `json:"prompt_tokens,omitempty"`
	ToolTokens                   int       `json:"tool_tokens,omitempty"`
	HistoryTokens                int       `json:"history_tokens,omitempty"`
	ToolResultTokens             int       `json:"tool_result_tokens,omitempty"`
	OverheadTokens               int       `json:"overhead_tokens,omitempty"`
	CostUSD                      *float64  `json:"cost_usd,omitempty"`
	OriginalTokens               int       `json:"original_tokens,omitempty"`
	CompressedTokens             int       `json:"compressed_tokens,omitempty"`
	SavedTokens                  int       `json:"saved_tokens,omitempty"`
}

// Store is an append-only JSONL file. It deliberately uses no database.
type Store struct{ Path string }

func NewStore(path string) *Store { return &Store{Path: path} }

// DefaultStore resolves the user-local usage log.
func DefaultStore() (*Store, error) {
	dir, err := config.UserConfigDir()
	if err != nil {
		return nil, err
	}
	return NewStore(filepath.Join(dir, "featheragent", "usage", "events.jsonl")), nil
}

func (s *Store) Load() ([]Event, error) {
	if s == nil || s.Path == "" {
		return nil, nil
	}
	file, err := os.Open(s.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var events []Event
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		var event Event
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			// A damaged usage line must not break the agent; skip it.
			continue
		}
		if event.Type == "" || event.At.IsZero() {
			continue
		}
		events = append(events, event)
	}
	return events, scanner.Err()
}

func (s *Store) Append(event Event) error {
	if s == nil || s.Path == "" {
		return nil
	}
	if event.Type == "" {
		return errors.New("usage event type is required")
	}
	if event.At.IsZero() {
		event.At = time.Now().UTC()
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(s.Path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open usage log: %w", err)
	}
	defer file.Close()
	if _, err := file.Write(append(data, '\n')); err != nil {
		return fmt.Errorf("append usage log: %w", err)
	}
	return file.Sync()
}
