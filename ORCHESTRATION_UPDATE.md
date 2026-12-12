# FeatherAgent v0.4.0 — Orchestration Update

## Planned tasks and progress

- [x] `/clear`: remove completed ordinary tool panes while preserving active/protected panes, queue semantics, focus and session data. Commit `5045e9a`.
- [x] Maximum Panes (8 default; 1–32): persisted, editable, dynamically applied and regression-qualified through `6c97bda`.
- [x] Inspect current subagent architecture and record focused audit below.
- [x] Implement concise active-assignment context and close/delegate reservation cleanup (`cb2cb8c`).
- [x] Documentation and draft release notes (`de38e3b`).
- [x] Local suites, race suite, vet, verify script and diff check passed.
- [x] Native GitHub Actions matrix passed (run 48997094613).

## Architectural decisions

- `/clear` delegates to `PaneManager.ClearCompleted`; no context, history, tools or process state is changed.
- Keep the disposable worker runtime, shared parent budget, permission forks, bounded concurrency and pane lifecycle. No replacement runtime or LLM-based assignment deduplication.
- Event mailbox wakeups are level-triggered/coalesced; completion reports are concise and preserve the worker final result. Avoid adding polling/summarization layers.

## Subagent audit (current implementation)

| Area | Current behavior / evidence | Limitation and minimal next step | Benefit / risk / tests |
|---|---|---|---|
| Creation/lifecycle | `internal/subagents/subagents.go`: `Delegate` allocates ID, checks profile/concurrency/retention, builds worker; `Worker.run` resolves completed/failed/cancelled and emits once by single run path. | Fixed: close racing factory completion now decrements the reserved active slot before return; regression test added. | Prevent leaked active count; low risk; race-tested. |
| Context/model | Child gets only task and optional supplied context; `subagentPrompt` uses parent prompt/profile/task; provider/profile config comes from factory. | Prompt inherits parent prompt through factory and otherwise receives only task/supplied context; no full parent transcript is copied by manager. Active assignments are now supplied concisely by delegate tool when no explicit context is provided (see assignment row). |
| Assignment/dedup | `tools.go` accepts agent/task/context, concurrency checks only; no assignment registry beyond retained `Workers()`. | Duplicate work is not detected or made visible to parent. Provide deterministic active-assignment listing/context; do not reject same tasks. | Parent can coordinate; low risk; test precise task visibility without enforcement. |
| Completion/event delivery | `Worker.run` enqueues all terminal reports to manager inbox, emits lifecycle to buffered channel; `NotifyParentMessages` coalesces wake. TUI drains mailbox and resumes only while idle. | Lifecycle channel events are best-effort (buffer 128), but parent report mailbox is durable; TUI periodically syncs workers. No user-facing loss found. Burst test remains useful. | Existing wake + sync retained; avoid redundant redesign. |
| Cancellation | Context cancellation becomes `StatusCancelled`; reports to parent. TUI cancels manager on `/cancel`; session switching blocks while active agents. | `Worker.Cancel` is repeatable but underlying context handles idempotency; test cancellation and completion race. | Explicit single terminal outcome; low risk; gated-provider race test. |
| Session isolation | Manager has session ID; rebind discards mailbox on session ID change and clears finished workers. | In-flight workers belong to manager/runtime; switching blocked while active. Existing behavior intentional. Add isolation test around discarded pending report. | Avoid cross-session context; low risk. |
| Messages | `Send` checks recipient/status; queues are mutex-protected and child messaging restricted to parent. | `Done` check and enqueue are not an atomic terminal-state transaction, so a message racing completion may land after final report. Defer lock coupling absent observed failure; return errors for already finished recipients. | Low risk currently; deterministic race test would be needed before changing locking. |
| Files/context | Workers share project working tree through factory. Tool context invalidation/dedup is agent-runtime scoped. | No file-level conflict lock; simultaneous writes to same path can conflict/overwrite. Worktrees are out-of-scope. Document parent task ownership and targeted files; investigate tool write atomicity. | Avoid silent coordination assumptions; low risk, docs. |
| Permissions/resources | Worker factory provides forked permission manager; parent process manager linked; worker process closed after result; recursion denied; active concurrency bounded; history capped. | Pane visibility is separate from worker lifecycle; capacity queue already leaves running worker alive. Shutdown bounded wait is 3s per worker (sequential), potential slow aggregate shutdown. Do not alter without evidence. | Keep resources bounded; test process cleanup where mocks support. |
| Usage | Shared `usage.Tracker`; runtime budget wrapper shares parent check without reset. | Existing tests cover shared budget; no apparent duplication. Add nothing absent failure. | No extra overhead. |

## Verification log

- `/clear` focused regression tests: passed.
- Maximum Panes and adaptive resize qualification: prior commits; retained.
- Subagent focused race tests (`go test -race ./internal/subagents -count=10`): passed. Remaining full local/native CI results: pending.

## Remaining issues

- Shared working-tree concurrent writes are not conflict-locked; advise independent file ownership.
- Lifecycle channel is best-effort; durable parent mailbox and TUI state sync are the user-facing recovery path. Verify burst behavior.
- Shared working-tree conflicts and best-effort lifecycle event channel remain documented limitations; parent completion mailbox remains durable.
