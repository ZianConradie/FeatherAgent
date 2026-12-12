# Client API capability mapping

`client.API` is a value-only, in-process adapter contract. `GatewayAdapter` delegates session lifecycle, turns, cancellation, queue/steering, event snapshots/replay/live subscription, and pending interactions to `internal/gateway`. Session listing and persisted history use `sessions.Store`; per-session usage reads persisted usage events through the Gateway. Config reads load the session working-directory config.

## Limitations

- Runtime config writes (`UpdateConfig`) return an explicit unsupported error. Edit config files and resume/recreate the runtime.
- Subagent inspection is not currently exposed by Gateway or this adapter; the DTO is reserved, not implemented.
- This is not an HTTP/WebSocket protocol, does not migrate the TUI, and does not add event persistence beyond the Gateway's bounded in-memory replay ring.
- `Steer` aliases `Queue`; there is no distinct steering semantic in the current Gateway contract.
