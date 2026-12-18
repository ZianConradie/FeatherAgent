# Stage 4: TUI client migration

Normal live fullscreen startup now creates an in-process `gateway.Gateway`, creates/resumes sessions through `client.API`, and runs `tui.RunClient`. The gateway owns live runtimes; `Model.CloseClient` only detaches subscriptions, while gateway shutdown cancels/joins work and closes owned resources. `--mock`, `--demo`, and headless execution retain the legacy execution route.

## Client capabilities

The client contract supports session create/list/resume, snapshots and sequenced subscriptions, queued turns and steering/cancellation, queue controls, pending interactions and responses, history, layered configuration updates, skills and invocation, side questions, passive provider health, usage, MCP, compaction, and subagent observation. Subagents are managed exclusively by their parent agent; direct user subagent messaging, steering and cancellation are unavailable through the client API. The TUI uses the API for session switching and controls. Gateway snapshots restore execution state, pending interactions, todo/subagent/MCP/queue/side-question state; stored session history is restored from the session store through the adapter.

## Lifecycle invariants

- A view closing or changing sessions closes only its subscription; it does not cancel gateway execution.
- Returning to an active session obtains its current execution snapshot and subscribes again.
- Event identity and sequence are checked before applying updates.
- Gateway shutdown owns final runtime cleanup.
- Each session is constructed once per gateway, with persisted working directory and session data.

## Known scope

The client is currently an in-process API; no network transport or standalone gateway is part of Stage 4. Gateway side-question history is session-memory state and currently does not survive a gateway process restart. Provider editing remains project-scope only in the client overlay. Client worker panels are observation-only; pending permission and clarification requests remain answerable. Legacy runtime references remain intentionally for mock/demo/headless and non-client TUI implementations.

### Desktop recovery qualification note

Frontend recovery-state rendering (disconnect indicator, recovered snapshot, pending interactions, and subsequent live-event deduplication) is tested independently from authenticated network-client/WebSocket recovery tests. The combined real graphical UI plus live socket interruption flow remains manually unverified; graphical integration tests do not currently interrupt an established socket while asserting rendered UI state.
