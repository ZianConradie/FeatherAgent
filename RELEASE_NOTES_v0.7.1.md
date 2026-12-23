# FeatherAgent v0.7.1 — Lazy MCP Integration Discovery

FeatherAgent v0.7.1 is a focused release containing the completed Issue #7 fix: **make MCP integration discovery lazy on demand**. It removes automatic MCP integration index injection from ordinary system prompts so configured servers no longer add static prompt overhead to every task, while keeping MCP discovery and loading available through `load_tool`. Issue #8 and unrelated changes are not included.

## Highlights

- **No MCP index in ordinary system prompts.** The runtime no longer appends the configured MCP integration index to the system prompt for every task. Token benchmark prompt composition and documentation were updated to match production behavior.
- **On-demand discovery through `load_tool`.** Calling `load_tool` without a name returns the names and short descriptions of enabled MCP integrations without connecting to any server. Calling it with a name lazily connects, initializes the server, discovers its tools and registers them as turn-scoped dynamic tools.
- **Disabled integrations stay hidden.** Discovery lists only enabled integrations. Disabled integrations are rejected at load time without connecting.
- **Concurrency and race protection.** Concurrent `load_tool` requests for the same integration are rejected instead of opening duplicate sessions or registering duplicate tools. If an integration is disabled while authorization or connection is in flight, the load aborts, closes the session and does not retain loaded state or register late tools. Connection failures remain retryable.
- **Regression coverage.** Tests cover lazy discovery without connecting, disabled filtering, duplicate concurrent loads, disable-during-load races, runtime prompt construction, token overhead and benchmark expectations.

## Compatibility and upgrade

- **Gateway protocol:** remains `v1`; clients and gateway should be upgraded together when an incompatible build is reported.
- **Sessions and configuration:** existing v0.7.0 configuration, credentials, sessions, memories and usage data remain readable. No destructive migration is performed. Reinstalling any platform package preserves user data outside the application install directory; back up data stored inside the install directory before uninstalling because uninstallers remove it.
- **MCP configuration:** integration files and trust authorization are unchanged. Users and models now inspect available integrations explicitly with `load_tool` rather than relying on an always-present prompt index.
- **Web and CLI behavior:** unchanged from v0.7.0, including the embedded FeatherBrowser v0.1.0 runtime and seven web tools.

## Platform support

- **Linux AMD64 — supported.** Native automated qualification covers formatting, static checks, builds, tests, race detection, vulnerability scanning, frontend checks/build, packaging, installation, upgrade from published v0.6.0, v0.6.1 and v0.7.0 releases, and uninstall.
- **Windows AMD64 — supported.** Native automated qualification covers the same checks on Windows, including installer and PowerShell validation and upgrade from v0.6.0, v0.6.1 and v0.7.0. The installer requires a process-scoped `RemoteSigned` execution policy (or an approved equivalent); the package is unsigned.
- **macOS AMD64 and ARM64 — experimental.** Native automated builds, tests, packaging and upgrade checks exist, but interactive manual macOS qualification remains unavailable and is not claimed. Packages are unsigned.

Automated native CI is not interactive manual qualification. No new interactive manual qualification is claimed for v0.7.1.

## Known limitations

- **No live-provider validation.** No paid provider requests were made. Live-provider behavior, billing, cache hits, latency and semantic model quality remain unverified.
- **Web search providers** are keyless public services; availability, ranking, freshness and rate limits are external. Partial success is reported explicitly.
- **Chromium** is optional and not bundled. Application-level browser controls are not OS sandboxing.
- **Document parsing** lacks process-level parser isolation; treat documents as untrusted.
- **Storage and crawls:** SQLite storage enforces logical quotas; crawl pause/resume state and background jobs are process-local and are not restored after restart.
- **Web content** remains untrusted data; no content-attestation layer exists.
- **macOS AMD64/ARM64** remain experimental; Windows and macOS packages are unsigned.
- **Subagents** share a working tree; concurrent edits to the same file still need coordination.
- **Benchmarks:** scripted benchmark token estimates are local estimates, not billed provider usage or general savings claims.

## Verification status

See [RELEASE_QUALIFICATION_V0.7.1.md](RELEASE_QUALIFICATION_V0.7.1.md) for local qualification results, native CI evidence, distribution artifact checksums and upgrade/installation checks.
