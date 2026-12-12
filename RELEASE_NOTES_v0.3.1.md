# FeatherAgent v0.3.1 — The Reliability Update

FeatherAgent v0.3.1 improves reliability across tool execution, provider streaming, pane lifecycle and usage reporting. It includes no confirmed context-compaction defect; compaction behavior received additional regression coverage.

## Highlights

- **Full output retention:** Pane retention timers now begin only after tool execution finishes, giving users the full configured duration to inspect output.
- **Provider stream recovery:** Automatically recover from interrupted provider streams without duplicating tool calls that already completed.
- **Repeated-call recovery:** Bound recovery attempts for repeated identical tool calls instead of immediately terminating the turn.
- **Pane capacity:** Enforce the configured pane limit consistently when persistent panes and queued tools interact. Running tool panes are not evicted; eligible completed panes are evicted oldest-first, with queued work resumed when capacity returns.
- **Usage overlay:** `/usage` is scrollable, fits terminal dimensions, handles resizing and prevents content from extending beyond the available width.
- **Compaction test coverage:** Added regression coverage for long, tool-heavy histories and continuation after compaction. No compaction defect was confirmed.

## Platform support

- **Linux AMD64 — supported.**
- **Windows AMD64 — beta.**
- **macOS AMD64 — experimental.**
- **macOS ARM64 — experimental.**

Native CI verifies build, tests and distribution/install paths for each target. Automated CI does not replace manual interactive qualification; platform classifications are unchanged from v0.3.0.

## Verification

See the release workflow for native CI results, race-enabled regression tests, package verification and checksums for the four distribution archives.
