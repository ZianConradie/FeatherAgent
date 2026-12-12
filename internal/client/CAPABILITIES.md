# Gateway client capability mapping

`GatewayAdapter` is a client-neutral, value-only DTO adapter over the in-process gateway and session store; it exposes no runtime objects.

| Capability | Status and boundaries |
|---|---|
| Sessions | Create, resume, list, close/delete. Close stops runtime; persisted history remains. |
| Turns | Start, cancel, queue follow-up user messages, and distinct next-round steering. |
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
