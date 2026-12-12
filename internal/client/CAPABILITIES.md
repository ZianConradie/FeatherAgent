# Gateway client capability mapping

`GatewayAdapter` is a client-neutral DTO adapter over the in-process gateway and session store; it does not expose runtime objects.

| Capability | Implemented | Scope / limitations |
|---|---|---|
| Sessions | create, resume, list, close/delete | Closing stops the live runtime; persisted history is retained. |
| Turns | start, cancel, queue, steer | Gateway replay and subscriber buffers are bounded; stale cursors receive a recovery snapshot. |
| History | persisted session records | Tool-call metadata is converted to DTOs. |
| Interactions | list pending requests; submit approval/clarification response | Exactly-once broker handling; sensitive permission arguments are excluded. |
| Configuration read | effective merged project/global configuration plus session overrides | Includes providers, models, subagents, MCP definitions, permission mode, RTK, context, budget, web, concurrency and panes. Provider API-key values are never returned; only environment-variable references are stored. |
| Configuration write | validated project/global managed patch; session model, effort and permission overrides | Project writes notify all live sessions for that project; global writes notify all live sessions. Shared changes are restart-required. Session overrides apply live and stay isolated. Active turns in any affected session block shared updates. |
| Usage | persisted session usage | No live provider health API. |
| Subagents | list/get workers; assignment, status, history, reasoning, results and usage; message, steer and cancel | Scoped to workers owned by the session. Live event subscriptions include subagent updates. Persisted completed-worker history is restored for reconnect inspection; active work resumes only when the session runtime itself is resumed. |

TUI settings coverage: all settings fields and provider/model profile values are represented; MCP is represented as integration definitions. UI-only presentation (including pane layout) remains client-owned. Pane-count configuration is read/written but gateway cannot immediately resize a separate client's pane manager. Credentials remain environment-variable references, never secret values. Global/project precedence follows `config.Load` (project overrides global); writes preserve unrelated YAML keys. Unsupported capabilities must return explicit errors rather than empty success.
