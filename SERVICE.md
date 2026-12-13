# Gateway lifecycle (experimental)

`featheragent gateway start|stop|restart|status` manages one local gateway per OS user. The connection file and bearer token are stored in the user config directory under `featheragent/gateway/connection.json` with owner-only permissions; logs are written to `gateway.log` with bounded one-generation rotation. Status intentionally omits credentials. Start is idempotent; stale metadata is cleared only after process identity and authenticated health checks fail. Session/transcript stores are reused, but interrupted execution is not restored after restart.

The normal live fullscreen TUI connects using the network client, starts the managed gateway if needed, and detaches when the TUI exits. Mock, demo and headless modes retain their prior paths. Gateway processes continue independently without attached clients.

## Linux/systemd user service

Experimental per-user integration is installed only by an explicit `featheragent gateway install-service`; removal is `featheragent gateway uninstall-service`. It writes `~/.config/systemd/user/featheragent-gateway.service` and runs `systemctl --user daemon-reload`; it does not enable/start the unit automatically. Review the generated file before enabling with `systemctl --user enable --now featheragent-gateway.service`. User lingering may be necessary for operation without an interactive login and is an administrator choice. Service-manager invocation currently uses a separate foreground gateway and requires additional qualification before production use; the manager CLI is the qualified lifecycle path.

Windows/macOS retain loopback networking and the process manager interfaces, but native service integration and detached-process lifecycle require platform-specific qualification; no SCM/LaunchAgent is installed or modified. No system service or installed application is changed by tests.

Logs and status are diagnostic only. Logs must not contain bearer credentials; connection information is private. If metadata is missing or stale, use `gateway start` (or restart) to create a fresh token. Protocol incompatibility requires updating the client/gateway together.
