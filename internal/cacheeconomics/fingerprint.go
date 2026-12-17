package cacheeconomics

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"sync"

	"github.com/featheragent/featheragent/internal/agent"
)

// PrefixFingerprint identifies a structurally cache-compatible request
// prefix. Fingerprints cover model/effort/limits, ordered tool schemas and
// ordered conversation messages including tool-call arguments and results;
// text-only hashing is not sufficient because providers match request
// structure as well as text.
type PrefixFingerprint struct {
	Fingerprint  string
	Tools        string
	Messages     string
	MessageCount int
	Incremental  bool
}

// PrefixFingerprinter computes deterministic structural fingerprints. Normal
// conversation growth only hashes appended messages; callers must call
// Invalidate when compaction, provider/model switching or a session restore
// rewrites the prefix. The fingerprinter also detects changes in the first or
// last previously known message, model, limits or tool schemas.
type PrefixFingerprinter struct {
	mu           sync.Mutex
	model        string
	effort       string
	maxOutput    int
	toolsHash    string
	messageCount int
	prefixChain  string
	firstMessage string
	lastMessage  string
}

// NewPrefixFingerprinter returns an empty incremental fingerprinter.
func NewPrefixFingerprinter() *PrefixFingerprinter {
	return &PrefixFingerprinter{}
}

// Invalidate discards all cached prefix state.
func (f *PrefixFingerprinter) Invalidate() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resetLocked()
}

func (f *PrefixFingerprinter) resetLocked() {
	f.model = ""
	f.effort = ""
	f.maxOutput = 0
	f.toolsHash = ""
	f.messageCount = 0
	f.prefixChain = ""
	f.firstMessage = ""
	f.lastMessage = ""
}

type fingerprintTool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Parameters  string `json:"parameters"`
}

type fingerprintCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type fingerprintMessage struct {
	Role       string            `json:"role"`
	Content    string            `json:"content"`
	ToolCalls  []fingerprintCall `json:"tool_calls,omitempty"`
	ToolCallID string            `json:"tool_call_id,omitempty"`
}

func fingerprintTools(tools []agent.ToolSpec) string {
	out := make([]fingerprintTool, len(tools))
	for i, tool := range tools {
		out[i] = fingerprintTool{
			Name:        tool.Name,
			Description: tool.Description,
			Parameters:  string(canonicalJSON(tool.Parameters)),
		}
	}
	return hashJSON(out)
}

func fingerprintMessageOf(m agent.Message) fingerprintMessage {
	out := fingerprintMessage{Role: m.Role, Content: m.Content, ToolCallID: m.ToolCallID}
	if len(m.ToolCalls) > 0 {
		out.ToolCalls = make([]fingerprintCall, len(m.ToolCalls))
		for i, call := range m.ToolCalls {
			out.ToolCalls[i] = fingerprintCall{ID: call.ID, Name: call.Name, Arguments: string(canonicalJSON(call.Arguments))}
		}
	}
	return out
}

func messageFingerprint(m agent.Message) string {
	return hashJSON(fingerprintMessageOf(m))
}

func canonicalJSON(raw []byte) []byte {
	if len(raw) == 0 {
		return []byte("null")
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		// Preserve malformed raw provider fields deterministically rather than
		// silently treating them as empty.
		return append([]byte(nil), raw...)
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		return append([]byte(nil), raw...)
	}
	return canonical
}

func hashJSON(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		data = []byte("marshal-error")
	}
	return shortHash(data)
}

func shortHash(parts ...[]byte) string {
	h := sha256.New()
	for _, part := range parts {
		h.Write(part)
	}
	sum := h.Sum(nil)
	return hex.EncodeToString(sum[:16])
}

func chainHash(previous, next string) string {
	return shortHash([]byte(previous), []byte{0}, []byte(next))
}

// Fingerprint returns the structural prefix fingerprint for req.
func (f *PrefixFingerprinter) Fingerprint(req agent.Request) PrefixFingerprint {
	f.mu.Lock()
	defer f.mu.Unlock()
	toolsHash := fingerprintTools(req.Tools)
	baseChanged := req.Model != f.model || req.Effort != f.effort || req.MaxOutputTokens != f.maxOutput || toolsHash != f.toolsHash
	reused := false
	full := false
	start := 0
	switch {
	case baseChanged || len(req.Messages) < f.messageCount || len(req.Messages) == 0:
		full = true
	case len(req.Messages) == f.messageCount:
		// Same-length requests are uncommon on a growing agent loop; verify
		// them fully so an in-place prefix edit is detected.
		full = true
	case len(req.Messages) > f.messageCount:
		first := messageFingerprint(req.Messages[0])
		last := messageFingerprint(req.Messages[f.messageCount-1])
		if first != f.firstMessage || last != f.lastMessage {
			full = true
		} else {
			start = f.messageCount
			reused = true
		}
	}
	if full {
		f.model = req.Model
		f.effort = req.Effort
		f.maxOutput = req.MaxOutputTokens
		f.toolsHash = toolsHash
		f.messageCount = 0
		f.prefixChain = ""
		f.firstMessage = ""
		f.lastMessage = ""
		start = 0
	}
	for i := start; i < len(req.Messages); i++ {
		hash := messageFingerprint(req.Messages[i])
		f.prefixChain = chainHash(f.prefixChain, hash)
		if i == 0 {
			f.firstMessage = hash
		}
		f.lastMessage = hash
	}
	f.messageCount = len(req.Messages)
	overall := hashJSON([]string{
		req.Model,
		req.Effort,
		strconv.Itoa(req.MaxOutputTokens),
		toolsHash,
		f.prefixChain,
	})
	return PrefixFingerprint{
		Fingerprint:  overall,
		Tools:        toolsHash,
		Messages:     f.prefixChain,
		MessageCount: len(req.Messages),
		Incremental:  reused,
	}
}
