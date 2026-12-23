# FeatherAgent v0.7.2 — Tool Discovery and Pane Lifecycle

This patch retains lazy MCP discovery from v0.7.1 and fixes tool panes that could remain in Running state.

## Highlights

- Tool panes now settle when turns finish, fail or are cancelled. Late or duplicate events cannot reopen completed or removed panes.
- Terminal and desktop panes handle out-of-order events, restoration and cleanup more reliably. Subagent updates remain scoped to the relevant subagent.
- MCP integrations remain discoverable on demand through `load_tool`. Disabled integrations stay hidden, and concurrent loads and disabling during a load are handled safely.

## Upgrade

Existing configuration, credentials, sessions and usage data remain readable. Gateway protocol `v1` is unchanged. Upgrade clients and gateway together if an incompatible build is reported.

Linux AMD64 and Windows AMD64 remain supported. macOS AMD64 and ARM64 remain experimental. Windows and macOS packages are unsigned. The Windows installer requires a process-scoped RemoteSigned execution policy or an approved equivalent.

See [RELEASE_QUALIFICATION_V0.7.2.md](RELEASE_QUALIFICATION_V0.7.2.md) for qualification evidence and limitations.
