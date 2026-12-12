# Client API capability mapping

`client.API` is a value-only in-process adapter backed by `internal/gateway` and the session store. It is not a wire protocol and does not expose runtime objects.

`CAPABILITIES.md` is the authoritative capability table. Sessions, turns, bounded snapshots/replay, interactions, configuration, usage, and subagent inspection are gateway-backed. `Queue` sends a user follow-up into the active turn; `Steer` sends next-round guidance. `SideQuestion` performs a separate, non-persisted provider call against a session-history snapshot. `ProviderHealth` is passive: it reports configured providers, credential availability, and observed request outcome only; unknown means no request has yet been observed. It never probes a provider.

The TUI remains unchanged. Session message/tool history is persisted; event replay is in-memory and bounded. Provider health is observational, not a connectivity guarantee. Shared config edits are restart-required; session model/effort/permission overrides apply live. Tool result DTOs are available in history records. Provider API-key values are never returned; only configured environment-variable names appear in config.
