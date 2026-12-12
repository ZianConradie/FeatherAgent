# FeatherAgent v0.4.0 — The Orchestration Update

FeatherAgent v0.4.0 improves pane management and lightweight subagent coordination. Platform support classifications remain unchanged: Linux AMD64 supported; Windows AMD64 beta; macOS AMD64 and ARM64 experimental. Automated CI does not replace interactive platform qualification.

## Added

- **Configurable Maximum Panes.** Set Maximum Panes in `/settings` or `max_panes` in YAML. The default is 8; values from 1 to 32 are supported. Capacity changes apply immediately and effective layout capacity also respects terminal dimensions. Increasing capacity resumes eligible queued requests. When reducing capacity, only eligible completed panes are evicted; running or protected panes remain.
- **`/clear`.** Remove completed ordinary tool panes from the visible tiling layout. Chat, conversation history/context, todo/clarification panes, running tools and subagent panes are preserved. Queued running tools remain eligible to appear as capacity permits.
- **Active assignment awareness.** If no explicit context is supplied to a delegation, the new subagent receives a concise list of current assignments. This supports coordination but does not reject duplicate-looking work or replace deliberate independent review.

## Reliability

- A subagent factory completing after manager shutdown now releases its reserved concurrency slot rather than leaking active capacity.
- Regression tests cover pane clearing, configured capacity, adaptive resize and subagent coordination/shutdown paths.

## Remaining limitations

- Subagents share the project working tree; simultaneous modifications to the same file are not automatically serialized or conflict-resolved. Coordinate ownership of files for parallel changes.
- Lifecycle events on the manager event stream are best-effort. Terminal completion reports use the parent mailbox and the TUI also synchronizes worker state.
- Subagents remain disposable workers, bounded by configured concurrency, and cannot recursively delegate. They have no automatic semantic duplicate-task detector.
