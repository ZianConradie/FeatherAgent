# Gateway lifecycle, compatibility and troubleshooting

`featheragent gateway start|stop|restart|status` manages one local gateway per OS user. The connection file and bearer token are stored in `<user-config>/featheragent/gateway/connection.json` with owner-only permissions; logs are written to `gateway.log` with bounded one-generation rotation at 2 MiB. Status intentionally omits credentials. Start is idempotent; stale metadata is cleared only after process identity and authenticated health checks fail. Session/transcript stores are reused, but interrupted execution, in-memory event replay, queues and pending interactions are not restored after restart.

The normal live fullscreen TUI (`featheragent` with no mode/prompt) and graphical desktop client (`featheragent desktop`) connect using the network client, start the managed gateway if needed, and detach when the client exits. Mock, demo and headless modes retain their prior in-process paths. Gateway processes continue independently without attached clients.

## Compatibility

- The transport contract is protocol `v1`; the authenticated `GET /v1/hello?version=v1` handshake also returns a compatibility level (currently `1`). Both must match the client.
- Before sending work, clients probe an existing gateway. An incompatible or unavailable gateway is left running because it may own active work. If incompatible, stop it only when it has no active work (`featheragent gateway stop`) and start the updated build. Do not remove metadata from a live gateway.
- Update client and gateway together for protocol/compatibility changes. See `PROTOCOL.md` for endpoints, authentication, size limits and replay behavior.

## Configuration and restart semantics

- Configuration is read/written through the gateway with global/project/session scopes. Provider secrets remain environment-variable references; private credential files are never exposed in DTOs or logs.
- Session model/effort and session permission mode changes apply live. Shared provider, model-profile, subagent, MCP, context, budget, web, RTK, subagent-concurrency, pane-limit and shared permission changes persist but require a gateway restart before newly constructed/restarted runtimes apply them.
- A persisted shared permission-mode change is not active authorization for already-running runtimes. Affected sessions advertise `restart_required_now`; new turns/queue execution fail closed until gateway restart or an explicit session-scoped permission override. Inspection and cancellation remain available.
- Configuration updates that conflict with an active session/turn fail with an actionable busy error; cancel/wait for the active turn and retry or choose the appropriate scope.

## Linux/systemd user service

Experimental per-user integration is installed only by an explicit `featheragent gateway install-service`; removal is `featheragent gateway uninstall-service`. It writes `~/.config/systemd/user/featheragent-gateway.service` and runs `systemctl --user daemon-reload`; it does not enable/start the unit automatically. Review the generated file before enabling with `systemctl --user enable --now featheragent-gateway.service`. User lingering may be necessary for operation without an interactive login and is an administrator choice. Service-manager invocation currently uses a separate foreground gateway and requires additional qualification before production use; the manager CLI (`featheragent gateway start|stop|restart|status`) is the qualified lifecycle path.

Windows/macOS retain loopback networking and process manager interfaces, but native service integration and detached-process lifecycle require platform-specific qualification; no SCM/LaunchAgent is installed or modified. No system service or installed application is changed by tests.

## Troubleshooting

1. **Gateway stopped:** run `featheragent gateway start`, or simply launch `featheragent desktop` / the live TUI to auto-start it. Check `featheragent gateway status`.
2. **Incompatible gateway:** the client reports protocol/compatibility mismatch and leaves the process running. When idle, stop it and start the current build. Updating only one side is unsupported.
3. **Connection metadata invalid or permissions too broad:** inspect the owner-only path reported by the command. Fix ownership or run `chmod 600 connection.json` for the owning user. Remove metadata only when no gateway is running; `stop` is preferred.
4. **Startup failure:** inspect `<user-config>/featheragent/gateway/gateway.log` and verify loopback networking is permitted. Stale lock files clear when their owning PID is no longer alive.
5. **Client reconnecting:** the desktop reports connection state and retries subscription recovery. If recovery fails, restore/restart the gateway and reconnect; persisted history remains, but live in-memory queues/replay from before restart are lost.
6. **Logs and status must not contain bearer credentials.** Do not paste `connection.json` or private logs into bug reports without redaction.

Protocol incompatibility requires updating the client/gateway together.
