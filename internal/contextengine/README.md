# Context Engine

A centralized context management foundation for FeatherAgent v0.6.0.

## Overview

The context engine provides a standardized way to track, prioritize, and optimize context across agent sessions. It operates in **pass-through mode** initially, meaning existing model requests remain equivalent while the engine records metadata for future optimization.

## Key Features

- **Stable Identifiers**: Each context record has a unique, session-scoped ID
- **Source Tracking**: Records include source information (component, tool, descriptor)
- **Timestamps**: All records are timestamped for ordering and analysis
- **Token Estimates**: Approximate token counts for context management decisions
- **Priority Metadata**: Records are prioritized for retention/compaction decisions
- **Session Isolation**: Each session has its own isolated engine instance

## Architecture

```
internal/contextengine/
├── types.go       # Core types, interfaces, and data structures
├── engine.go      # Default engine implementation (pass-through mode)
├── runtime.go     # Runtime wrapper for integration
├── engine_test.go # Comprehensive engine tests
└── runtime_test.go # Runtime wrapper tests
```

## Usage

### Creating an Engine

```go
import "github.com/featheragent/featheragent/internal/contextengine"

// Create a new engine for a session
engine := contextengine.New("session-123")
```

### Recording Context

```go
// Record a message from the runtime
engine.RecordMessage("system", "You are a helpful assistant.", "", "session-123")

// Record with custom options
engine.Record(contextengine.ContextRecord{
    Type:        contextengine.TypeUserMessage,
    Content:     "Hello, how are you?",
    SessionID:   "session-123",
    Priority:    contextengine.PriorityNormal,
})
```

### Taking Snapshots

```go
snapshot := engine.Snapshot()
// snapshot.Records contains all records
// snapshot.TotalTokens is the estimated total token count
```

### Integration with Runtime (Phase A)

The context engine is integrated at the session level via `sessions.Runtime`:

```go
// When a session is resumed, a context engine is created automatically
import "github.com/featheragent/featheragent/internal/sessions"

store := sessions.NewStore(...)
session, err := sessions.Resume(store, sessionID, agentRuntime)

// The session runtime now has a context engine
engine := session.ContextEngine
if engine != nil {
    snapshot := engine.Snapshot()
    // Use snapshot for analysis or future optimization
}
```

**What's recorded:**
- System prompt (when present)
- Existing message history (on session resume)
- User messages (when Run is called with input)

**What's NOT modified:**
- Model requests (pass-through mode)
- Tool definitions
- Provider settings
- Session behavior

## Future Optimizations

The context engine is designed to support future optimizations without breaking existing behavior:

1. **Deduplication**: Identify and remove redundant context records
2. **Archival**: Archive low-priority historical records to reduce context size
3. **Differential Reads**: Track what changed since last snapshot
4. **Cache-Aware Optimization**: Optimize prompt structure for provider caching
5. **Progressive Compaction**: Graduated context reduction based on priority

## Pass-Through Mode

In pass-through mode:
- Model requests are **unchanged** from the original behavior
- Context records are tracked but **not used** to modify requests
- Existing session, history, system instruction, and tool behaviors are preserved
- No additional model requests are made
- All existing tests continue to pass

This ensures backward compatibility while laying the foundation for future optimization.

## Session Isolation

The context engine enforces strict session isolation:
- Each session has its own `ContextEngine` instance
- Record IDs are session-scoped (`<sessionID>:<monotonic>`)
- Records from different sessions are never mixed
- Subagents get their own isolated engine instances

## Token Estimation

Token estimates are approximate and used for context management decisions:
- Default: ~1 token per 4 characters (English text heuristic)
- Adjusted by record type (system prompts are denser, tool results can be verbose)
- Can be overridden with `WithTokenEstimate()` option

## Priority Levels

- `PriorityCritical` (2): Must be preserved (system prompt, current turn)
- `PriorityHigh` (1): Important, retain longer (compacted context)
- `PriorityNormal` (0): Standard retention (most messages)
- `PriorityLow` (-1): Candidates for early archival/compaction

## Testing

All tests pass with race detection enabled:
```bash
go test ./internal/contextengine/... -race -count=1
```

## Integration Status

- ✅ Core types and interfaces defined
- ✅ Default engine implementation (pass-through mode)
- ✅ Session-level integration (sessions.Runtime)
- ✅ Context recording on session resume
- ✅ Context recording on user messages
- ✅ System prompt tracking
- ✅ History tracking on resume
- ✅ Comprehensive test coverage
- ✅ Race condition tests pass
- ✅ Backward compatibility verified
- ✅ Benchmark workloads pass (18/18)
- ✅ Full test suite passes
- ✅ go vet passes
- ✅ go build passes
- ✅ git diff --check passes
