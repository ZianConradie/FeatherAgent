# Gateway client capability mapping

`GatewayAdapter` is a client-neutral, value-only DTO adapter over the in-process gateway and session store; it exposes no runtime objects.

| Capability | Status and boundaries |
|---|---|
| Sessions | Create, resume, list, close/delete. Close stops runtime; persisted history remains. |
| Turns and queue management | Start, cancel, distinct next-round steering, and FIFO follow-up messages. Queue snapshots/events expose stable message IDs, acceptance order, pending entries and paused state. Pause/resume/clear are per-session; acceptance, scheduling (including the associated turn ID), clearing and pause transitions are sequenced in the same session event stream. Snapshot/replay recovery keeps queue view consistent across reconnects; slow subscribers are disconnected without blocking queue execution. Queued entries and pause state are in-memory and are not durable across process restart. |
| Side question | Separate provider request against a copied session history. Does not start a turn or persist its response. Cancellation follows caller context. |
| Events and snapshots | Bounded in-memory replay/live subscription; stale cursors receive a current recovery snapshot. Session messages and tool results are recovered from persisted history. |
| History | Persisted message, tool-call and tool-result records, including output/error, call ID, agent and duration. |
| Interactions | Pending approval/clarification list and scoped response; exactly-once handling. Public DTOs omit raw permission arguments. |
| Configuration | Read effective global/project configuration and session overrides; validated writes to all managed settings. Global/project writes synchronize affected subscribers and require runtime restart. Session model/effort/permission overrides apply live and remain isolated. |
| Usage | Persisted usage records per session. |
| Provider health | Passive observed state only: configured provider, credential availability, last request outcome and timestamp. `unknown` means no observed request; no network probe is made. Not a health guarantee. |
| Subagents | List/get workers; assignment, status, history, reasoning, result and usage; message, steer, cancel and scoped interaction response. Active subscriptions include worker events; persisted completed history is available on reconnect. |
| Credentials | Config exposes environment-variable references, never secret values. Health exposes only credential availability. |

TUI audit: settings and runtime commands are represented except presentation/layout behavior, which remains client-owned. Gateway cannot resize an external client's pane manager. No TUI migration, networking or GUI is included. Shared provider/config runtime reconstruction is not performed; reconnect/resume after restart is required. Replay remains process-memory bounded; stored message/tool history is durable.
