# FeatherAgent v0.7.0 — Embedded FeatherBrowser Web Runtime

FeatherAgent v0.7.0 embeds FeatherBrowser v0.1.0 as its built-in web runtime. Search, page extraction, HTTP/Chromium browsing, scoped crawling and local document recall now run inside the FeatherAgent application without a separate FeatherBrowser installation, Python environment, service or paid API key. v0.7.0 also includes every v0.6.1 Windows qualification and security fix.

## Highlights

- **No separate web dependency.** FeatherBrowser's production Go packages are compiled into the application under `internal/featherbrowser/` at upstream commit `9ec6349e716a1b5a1adfb219870771b936076278` (provenance and local wrapper-facing changes in `internal/featherbrowser/UPSTREAM.md`). Normal web tools no longer invoke the legacy Python DDGS bridge.
- **Seven web tools.** The production registry exposes `web_search`, `web_extract`, `web_fetch` (compatibility surface preserved), `web_browse`, `web_crawl`, `web_recall` and `web_capabilities`. `web_capabilities` reports embedded provenance, available engines and security limits without network requests.
- **Search with provenance and explicit partial results.** Keyless multi-provider metasearch with adaptive selection, canonical URL deduplication and deterministic fusion. Queries are sent unchanged and result pages are never fetched automatically. Provider attribution, per-provider status/errors, `partial` state and caching are reported.
- **Deterministic extraction.** HTML, text, Markdown, JSON, XML, CSV, PDF, DOCX and PPTX extraction with `raw`, `full`, `main` and `focused` modes, Unicode code-point character budgets, pagination, section selection, omission metadata and document/revision provenance.
- **Isolated HTTP or optional Chromium browsing.** Named and ephemeral sessions, element references, navigation and read-only actions, optional screenshots bounded to 8 MiB each and 32 retained files. Chromium is optional; the HTTP tier and all non-browser tools work without it.
- **Bounded crawls and local recall.** Scoped crawls with page/depth/request/byte/duration/worker/retry limits, background start/status/pause/resume/cancel jobs tied to the runtime, and local full-text recall, revision history, diffs and cache statistics. Pause/resume and background jobs are process-local and do not survive a restart.
- **Embedded configuration.** New `web.*` settings are editable in `/settings` and validated on load: `provider`, `engine`, `timeout_seconds`, `cache_seconds`, `cache_dir`, `cache_mode`, `offline`, `allow_private_network`, `max_chars` and `browser_executable`. State defaults to `<FEATHERAGENT_CONFIG_HOME>/featheragent/featherbrowser/`.
- **Windows and Linux supported; macOS experimental.** All v0.6.1 Windows fixes are included: native Windows PowerShell 5.1 script defaults/quoting, detached gateway start, junction/reparse-point escape rejection, background terminal descendant cleanup, stale gateway identity cleanup, native Windows test fixtures and Windows AMD64 supported status. Linux and Windows are supported; macOS AMD64/ARM64 remain experimental.

## Security and permission boundaries

- Fetched, searched, crawled and recalled content is untrusted; compact outputs carry explicit `untrusted_content: true` markers and JSON outputs retain structured provenance. This is not a general HTML sanitizer or content-attestation layer.
- Private, loopback, link-local and other non-public destinations are blocked by default unless `web.allow_private_network` is explicitly enabled. DNS rebinding is mitigated by validating resolved destinations before dialing. TLS verification is always enabled and redirects are bounded to HTTP(S).
- Offline mode (`web.offline: true`) rejects external requests before DNS/dialing, including Chromium traffic; cached extraction and local recall remain available.
- FeatherAgent's permission evaluator classifies `web_search`, `web_extract`, `web_fetch`, `web_capabilities`, `web_crawl`, read-only browse actions and read-only recall actions as safe. `web_browse` `click`/`type`/`select` (including optional explicit `allow_submit`/`submit_url` form submission) and `web_recall clear` require explicit permission approval; unknown or malformed actions fail closed. Bypass skips the approval layer only and never bypasses the embedded runtime's own URL/security policy.
- Request/decompressed byte limits, redirects, concurrency, timeouts, active browse sessions (four per runtime), background crawl jobs (bounded registry), screenshots and output characters are bounded. Downloads are never executed. Credentials, cookies and authorization headers are not written into ordinary tool outputs or logs.
- Tool count/state isolation: each FeatherAgent runtime and subagent constructs its own embedded client and tool registries; state is separate from a standalone FeatherBrowser installation and from other runtimes.

## Compatibility and upgrade

- **Gateway protocol:** remains `v1`; clients and gateway should be upgraded together when an incompatible build is reported.
- **Sessions and configuration:** existing v0.6.0 and v0.6.1 sessions, configuration, credentials, memories and usage data remain readable. No destructive migration is performed. Reinstalling any platform package preserves user data; back up data stored inside the application install directory before uninstalling because uninstallers remove it.
- **Legacy web settings:** `web.provider: ddgs` remains accepted as a compatibility label but resolves to the embedded FeatherBrowser runtime; `web.python` remains accepted for older configurations. Legacy DDGS bridge/provisioning files remain in packages for optional comparison and are not required for runtime web tools.
- **Tool contract changes:** `web_fetch` preserves line-based pagination, `offset`/`limit` and its untrusted-data marker. `web_search` now accepts `max_results`/`limit` from 1–100, supports `mode`, `providers`, `category`, `depth`, `force_refresh` and `response_format`, and returns an explicit error if the removed DDGS-only `recency` filter is supplied (express freshness constraints in the query instead). `web_search` returns structured provider attribution and may report `partial: true` when some providers fail.
- **Linux uninstaller:** the Linux package now includes `uninstall.sh` (also installed under `<prefix>/lib/featheragent/uninstall.sh`) to remove installed application files while preserving configuration and user data stored outside the install directory.

## Platform support

- **Linux AMD64 — supported.** Desktop mode requires GTK4, WebKitGTK 6 and a graphical display session. TUI and headless modes run in a terminal.
- **Windows AMD64 — supported.** Desktop mode requires Microsoft Edge WebView2. The installer requires a process-scoped `RemoteSigned` execution policy (or an approved equivalent); it does not change machine or user policy. The package is unsigned.
- **macOS AMD64 and ARM64 — experimental.** Native automated builds and tests exist, but interactive manual macOS qualification remains unavailable and is not claimed. Packages are unsigned.

Automated native CI is not interactive manual qualification. Maintainer-reported interactive manual Linux and Windows checks were performed for v0.6.x; v0.7.0 qualification is automated plus the local Linux package/upgrade/uninstall checks recorded in `RELEASE_QUALIFICATION_V0.7.0.md`.

## Known limitations

- **No live-provider validation.** No paid provider requests were made. Live-provider behavior, billing, cache hits, latency and semantic model quality remain unverified.
- **Web search providers** are keyless public services; availability, ranking, freshness and rate limits (for example Tavily keyless HTTP 429) are external. Partial success is reported explicitly rather than hidden; no query rewriting or access-control bypass is performed.
- **Chromium** is optional and not bundled. JavaScript rendering, interaction and screenshots require an installed compatible Chromium; native Windows/macOS browser-engine interaction qualification remains outstanding. Application-level browser controls are not OS sandboxing.
- **Document parsing** (PDF/DOCX/PPTX) is bounded in application code but lacks process-level parser isolation; treat documents as untrusted.
- **Storage and crawls:** SQLite storage enforces logical quotas; physical WAL/filesystem overhead is not strictly capped. Crawl pause/resume state and background jobs are process-local and are not restored after restart.
- **Web content** remains untrusted data. Prompt-injection-like text is not elevated to instructions, but no content-attestation layer exists.
- **macOS AMD64/ARM64** remain experimental; no interactive manual macOS qualification is claimed. Windows and macOS packages are unsigned.
- **Subagents** share a working tree; concurrent edits to the same file still need coordination.
- **Benchmarks:** scripted benchmark token estimates are local estimates, not billed provider usage or general savings claims.

## Verification status

See [RELEASE_QUALIFICATION_V0.7.0.md](RELEASE_QUALIFICATION_V0.7.0.md) for the complete local and native CI qualification record, distribution artifacts with SHA-256 checksums, installation/upgrade/uninstall results, independent audit findings and remaining limitations. See [docs/featherbrowser-integration.md](docs/featherbrowser-integration.md) for the integration architecture, tool surface, configuration and provenance.
