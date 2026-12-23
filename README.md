# FeatherAgent

**FeatherAgent v0.7.0 — Embedded FeatherBrowser Web Runtime**

FeatherAgent is a local AI coding agent with two interfaces over a shared gateway/runtime: a native desktop graphical interface and a fullscreen tiling terminal interface (TUI). It supports OpenAI-compatible providers, project-scoped sessions, permissions, terminal and file tools, embedded web search/extraction/browsing/crawling, memory, Agent Skills, MCP integrations, subagents, persistent todos, context compaction and usage accounting.

The application runs locally. Provider requests and optional web access use the network services you configure. Credentials remain in your user configuration and are never included in distribution archives.

## Platforms and requirements

- **Linux AMD64 — supported.** The graphical client uses GTK4 and WebKitGTK 6 and requires a graphical display server for `featheragent desktop`. The TUI and headless modes run in a terminal. Because the release binary links the graphical toolkit dynamically, Linux installations need the graphical runtime libraries listed below even when using only the TUI.
- **Windows AMD64 — supported.** Requires Windows WebView2 for the graphical client (included with current Windows releases). Native automated qualification and maintainer-reported interactive manual qualification passed on Windows 11 Pro AMD64. The installer requires a process-scoped `RemoteSigned` execution policy (or an approved equivalent); see [packaging/windows/README.md](packaging/windows/README.md) and the installation notes below.
- **macOS AMD64 and ARM64 — experimental.** The graphical client uses the native WKWebView. Automated native builds and package checks exist, but manual macOS qualification is unavailable.
- Native CI verifies builds, packaging and Go tests on all four targets. Automated checks do not replace manual interactive qualification.
- Web tools use the embedded FeatherBrowser v0.1.0 runtime (copied into this repository, with upstream provenance in `internal/featherbrowser/UPSTREAM.md`); no separate FeatherBrowser installation is required. Chromium is optional for JavaScript browsing; the HTTP tier and all other tools work without it. The legacy DDGS bridge/provisioning files and optional Python 3.10+ environment remain in the repository for compatibility and are not required by the core runtime or TUI tools.

Linux GUI build dependencies (source builds): a C compiler, `pkg-config`, GTK4 development files and WebKitGTK 6 development files. On Arch Linux:

```sh
sudo pacman -S --needed base-devel go nodejs npm gtk4 webkitgtk-6.0 rust
```

Linux runtime libraries for the packaged application: `gtk4`, `webkitgtk-6.0`, `libsoup3`, `libsecret`, `graphene` and `vulkan-icd-loader`. The generated installer checks these through `pacman` and offers to install missing packages.

## Installation

### From the packaged Linux distribution

```sh
tar -xzf featheragent-linux-amd64.tar.gz
cd featheragent
./install.sh        # installs to ~/.local; FEATHERAGENT_PREFIX overrides the prefix
featheragent setup  # one-time interactive provider/model configuration
featheragent desktop # launch the graphical interface
featheragent        # launch the live fullscreen TUI
```

The package contains the precompiled application (with embedded graphical assets and the embedded FeatherBrowser runtime), the optional `feather-rtk` companion, legacy DDGS bridge/provisioning files, bundled skill, uninstaller and license notices. The installer is idempotent and preserves configuration, credentials, sessions, memories and usage data; re-run `./install.sh` to upgrade, or run `./uninstall.sh` from the package (or the installed `$prefix/lib/featheragent/uninstall.sh`) to remove installed application files while keeping configuration and user data stored outside the install directory. `FEATHERAGENT_CONFIG_HOME` overrides the user configuration root for isolated setups.

Windows and macOS use native packages built on their target platforms. See [packaging/windows/README.md](packaging/windows/README.md), [packaging/macos/README.md](packaging/macos/README.md) and [BETA_TESTING.md](BETA_TESTING.md).

### From the packaged Windows distribution

Download `FeatherAgent-windows-amd64.zip`, verify it against its SHA-256 sidecar, and extract it. Keep the ZIP beside the extracted `FeatherAgent` folder. In Windows PowerShell, run the installer:

```powershell
Set-ExecutionPolicy -Scope Process -ExecutionPolicy RemoteSigned
.\install.ps1
```

The process-scoped `RemoteSigned` policy applies only to the current PowerShell process; it does not change the `LocalMachine` or `CurrentUser` policy. Alternatively, run `powershell -NoProfile -ExecutionPolicy RemoteSigned -File .\install.ps1`. The installer installs for the current user, adds its install folder to the user `PATH`, and does not need administrator access. Follow your organization's approved process if local policy blocks scripts; do not weaken machine-wide security controls. The package is unsigned. After installation, run `featheragent setup`, then `featheragent desktop` for the graphical interface or `featheragent` for the TUI. Existing configuration, credentials, sessions, memories and usage data are preserved on upgrade.

### From source

```sh
./setup.sh          # build frontend assets when npm is available, build the app and RTK, provision optional legacy DDGS
./setup.sh --verify # additionally run verify.sh
./setup.sh --dist   # additionally assemble the Linux distribution and tarball
```

`setup.sh` builds the graphical application and TUI into one binary. If `frontend/node_modules` is present and `npm` is available, it rebuilds the embedded frontend assets before compiling Go. To refresh the checked-in assets manually:

```sh
cd frontend
npm ci
npm run check
npm test -- --run
npm run build       # writes embedded assets to ../internal/desktop/web
```

The frontend is Svelte + TypeScript + Vite, using Wails v3 bindings and xterm.js for personal terminals. Generated Wails bindings live under `frontend/bindings/`; `internal/desktop/binding_id_test.go` verifies their method identifiers.

### Direct commands and launch modes

```text
featheragent desktop              Launch the graphical interface
featheragent                      Launch the live fullscreen TUI
featheragent "prompt"             Run one live headless turn
featheragent --mock               Deterministic local mock runtime
featheragent --demo               Safe simulated TUI demo
featheragent setup                Interactive configuration wizard
featheragent gateway start|stop|restart|status
featheragent gateway install-service|uninstall-service   Linux/systemd user unit (experimental)
featheragent --version            Print the application version
featheragent --list-sessions      List stored sessions
featheragent --resume ID          Resume a stored session
```

`--tui`, `--live`, `--mock`, `--headless`, `--setup` and `--resume` remain available for explicit control. A bare prompt runs live without the TUI; a bare invocation launches the live TUI.

## Graphical interface

`featheragent desktop` opens a native window backed by the local gateway. The interface includes:

- A tiled workspace with chat and a maximum of eight visible panes by default, configurable in Settings (`max_panes`, 1–32, additionally bounded by window size). Running and protected panes are never evicted. New work queues when capacity is full; eligible completed panes are replaced immediately when space is needed. Manual resizing, pinning, rearrangement, per-pane closing and visibility retention are preserved.
- Structured Todo rendering with status indicators, per-task markers and progress counters, rather than raw JSON.
- Streamed assistant responses, reasoning blocks, tool-specific rendering for terminal/file/diff/web/generic tools, historical tool output and subagent panes.
- Personal terminals using xterm.js, protected from `/clear` and ordinary retention.
- Permission and clarification dialogs, message queueing, turn cancellation/stop, model/reasoning/permission selectors, usage statistics, transcript/session search, session creation/rename and a settings editor for providers, model profiles, subagents, context, budgets, RTK, MCP and permissions.
- Copy-latest-response (`/copy`), with an explicit error if clipboard access is unavailable.
- Automatic gateway reconnection, bounded newest-history loading and older-history paging. Session switching ignores stale events and asynchronous responses from the previous session.

The desktop client connects to the local gateway and starts it if none is running. Closing the window detaches from the gateway without cancelling work owned by the gateway.

## Terminal interface (TUI)

The live TUI connects through the same local gateway and presents a fullscreen tiling layout with recursive splitting, bottom-left chat kept largest, tool-specific panes, observation-only subagent panes, overlays for commands/settings/sessions/skills/MCP, mouse scrolling/selection, keyboard focus cycling, todo and clarification panes, main-agent steering and session-wide cancellation controls. Mock and demo modes use in-process runtimes and do not start a gateway.

Key commands: Enter queues a message while a turn runs; `/cancel` stops the active turn; `/steer` adds next-round guidance; `/btw` asks a tool-free side question; PgUp/PgDn scroll; Tab completes slash commands and moves focus inside nested clients; Ctrl+Tab leaves a nested client; Ctrl+Enter adds a line. Ctrl+Shift+C or Alt+C copies a selection depending on terminal support; Ctrl+C exits.

## Slash commands and interface differences

Built-in commands are registered in `internal/tui/commands.go`. The TUI advertises all implemented commands; the desktop advertises only the subset it implements. Unsupported commands are rejected with an explicit message and are not sent to the model.

| Command | Purpose | TUI | Desktop (GUI) |
|---|---|---|---|
| `/help` | Show commands and shortcuts | Yes | No |
| `/new` | Create a new session | Yes | Yes |
| `/sessions` | Browse/resume stored sessions | Yes | No — use the session sidebar |
| `/model` | Choose model profile/reasoning effort | Yes (overlay) | Yes (focuses model picker) |
| `/providers` | Show provider/credential enrollment | Yes | No — Settings → Providers |
| `/settings` | View/edit settings | Yes (overlay) | Yes (opens Settings) |
| `/permissions [mode]` | Change permission mode (`plan`, `manual`, `auto`, `bypass`) | Yes; no argument opens picker | Yes; argument required directly, or use the selector |
| `/compact` | Compact conversation context | Yes | No |
| `/usage` | Show token/cost/context usage | Yes | Yes |
| `/skills [name]` | Browse or invoke installed skills | Yes | No |
| `/mcp` | Inspect/enable/disable MCP integrations | Yes | No — Settings → Tools and MCP |
| `/btw <prompt>` | Tool-free side question | Yes | No |
| `/steer <prompt>` | Steer the active turn's next model round | Yes | No |
| `/clear` | Clear completed ordinary tool panes (not conversation/context) | Yes | Yes |
| `/copy` | Copy latest assistant response | Yes | Yes |
| `/cancel` | Cancel the active turn | Yes | Yes |
| `/quit` | Exit the TUI | Yes | No — close the window |
| `/<skill-name>` | Invoke an installed skill | Yes; built-in names win | No |

`/clear` removes only eligible completed/failed ordinary tool panes. Chat, conversation history/context, Todo, clarification, running work, subagent panes and personal terminals are preserved. In the TUI, persistent and running panes are exempt from pane capacity where applicable.

## Architecture

```text
Desktop GUI (Wails/Svelte) ─┐
                            ├─ client API ─ local gateway ─ runtime/session store
TUI (Bubble Tea client) ────┘                 │
                                              ├─ OpenAI-compatible providers
                                              ├─ tools (terminal/files/web/skills/MCP/todo/subagents)
                                              └─ JSONL sessions + usage log
```

The gateway owns session runtimes, event sequencing/replay, queue state, interactions, configuration views, usage broadcast, MCP status and subagent coordination. Clients attach with value-only DTOs and a sequenced event subscription. Session history (messages, tool calls/outputs, reasoning, subagents) is persisted as JSONL; event replay and queue state are in memory.

The local network transport is versioned (`v1`) authenticated HTTP/WebSocket on loopback only. Every request requires a bearer token; tokens are never placed in URLs or logs. See [PROTOCOL.md](PROTOCOL.md) for endpoints, operations and wire limits.

### Gateway lifecycle and compatibility

- A managed gateway runs as one detached process per OS user. Connection metadata (loopback URL, PID, bearer token) lives in `<user-config>/featheragent/gateway/connection.json` with owner-only permissions. Logs rotate once at 2 MiB in `gateway.log`.
- `featheragent gateway start` is idempotent. `stop`, `restart` and `status` manage the process. Stale metadata is removed only after process identity/authenticated health verification fails. If an existing gateway speaks an incompatible protocol/compatibility level, it is left running and the client reports it; stop it when it has no active work, then start the new build.
- `featheragent desktop` and the live TUI connect to a running compatible gateway or start one automatically. Detaching a client does not cancel gateway work. Gateway shutdown performs final cleanup; interrupted execution and in-memory queues/replay are not restored after restart, but persisted session history and usage remain.
- `gateway install-service` writes an experimental Linux systemd user unit and reloads systemd without enabling/starting it. Service-manager invocation requires additional qualification; the direct CLI lifecycle path is the supported one. Windows/macOS native service managers are not modified.
- Compatibility handshake: authenticated `GET /v1/hello?version=v1` returns the protocol and compatibility level. Update client and gateway together when either changes. See [SERVICE.md](SERVICE.md) and [CLIENT_MIGRATION.md](CLIENT_MIGRATION.md).

### Gateway configuration

Configuration is validated and persisted through the gateway. Global and project YAML scopes are merged with session overrides. Provider credentials are referenced by environment-variable name (`api_key_env`) and loaded from the private credential file (`~/.config/featheragent/credentials.sh`, mode `0600`, only `export NAME=value` lines) or environment.

Important live-update semantics:

- Session model/effort overrides and session permission mode apply to the live session.
- Shared provider, model-profile, subagent, MCP, context, budget, web, RTK, subagent-concurrency, pane-limit and permission changes require a gateway restart before newly constructed/restarted runtimes use them.
- A persisted shared permission change is not treated as active authorization for existing runtimes. Affected sessions expose `restart_required_now` and block new turns/queue execution until the gateway restarts or a session-scoped permission override is set. Inspection and cancellation remain available.
- Configuration writes are rejected while a session/turn is active where required; the GUI and TUI report that the configuration is busy and explain to cancel/wait and retry.

### Gateway troubleshooting

1. Check `featheragent gateway status`. If stopped, run `featheragent gateway start` or launch the TUI/desktop client to auto-start it.
2. Read `<user-config>/featheragent/gateway/gateway.log`. Logs are diagnostic and must not contain bearer tokens. Connection metadata is private; do not share it.
3. If the client reports incompatible protocol/compatibility, stop the old gateway when idle and start the updated build. Do not delete live metadata while a gateway may be running.
4. If metadata permissions are rejected, fix ownership/mode (`chmod 600 connection.json` for the owning user) rather than weakening checks.
5. If the graphical window cannot start on Linux, install the runtime libraries (`gtk4`, `webkitgtk-6.0`, `libsoup3`, `libsecret`, `graphene`, `vulkan-icd-loader`) and verify `ldd $(command -v featheragent)` has no missing libraries. On Windows ensure WebView2 is installed. Check that a graphical display session is available.
6. If a gateway connection drops, the desktop client retries and reports reconnection status. Restarting the gateway clears live in-memory event replay/queues; persisted history remains available.

## Supported functionality

- **Interfaces:** graphical desktop client, fullscreen TUI, headless single-turn mode, deterministic mock runtime and safe demo.
- **Providers:** configurable OpenAI-compatible providers, role-specific profiles for main/compaction/permissions/service-check and subagents. Streaming text/reasoning, tool calls and usage reporting when supplied by the provider.
- **Sessions and history:** JSONL persistence, resume, session list/rename, transcript and global search, bounded newest-tail loading with backward paging, compaction records that preserve original history.
- **Tools:** `terminal`, `process`, `read_file`, `edit_file`, `write_file`, `web_search`, `web_extract`, `web_fetch`, `web_browse`, `web_crawl`, `web_recall`, `web_capabilities`, `memory`, `skill`, `todo`, `ask_user`, `session_search`, `load_tool`, `delegate`, `message_agent`.

  Web tools are backed by the embedded FeatherBrowser v0.1.0 runtime in `internal/featherbrowser/`. `web_search` uses keyless multi-provider search with attribution, partial-success reporting and caching; `web_extract` converts HTML, text, JSON, XML, CSV, PDF, DOCX and PPTX with Unicode character budgets, section selection, pagination and provenance; `web_fetch` preserves the earlier paginated Markdown interface; `web_browse` provides isolated HTTP or optional Chromium sessions with element references and screenshots; `web_crawl` runs bounded scoped crawls with background job control; `web_recall` searches local stored documents/cache and inspects revisions/diffs; `web_capabilities` reports version and availability. Fetched content is always untrusted. State-changing browse actions (`click`, `type`, `select`) and `web_recall clear` require permission approval. `web.provider: featherbrowser` is the documented default; legacy `ddgs` is still accepted as a configuration label, and runtime tools use the embedded FeatherBrowser backend. The model-facing schemas advertise all supported per-tool options (including extract privacy/filter flags, crawl limits/durations/retry controls and browse submission controls).
- **Permissions:** Plan, Manual, Auto and Bypass enforcement, approval interactions, stale shared-permission fail-closed behavior. Plan-mode terminal execution remains disabled pending sandbox hardening; `read_file` and read-only process operations remain available.
- **Reliability:** cancellation, queueing with pause/resume/clear via client/gateway, steering, side questions, clarification, retries/overflow recovery, repeated-call bounds, context compaction, optional RTK output compression, local usage accounting and credential redaction in client-facing DTOs/events.
- **MCP:** global/project integration directories, on-demand discovery and lazy loading through `load_tool` (call it without a name to list enabled integrations), stdio and Streamable HTTP transports, trust authorization for local stdio, permission enforcement and turn-scoped dynamic tools.
- **Subagents:** configurable profiles, bounded concurrency, disposable asynchronous workers, independent contexts, nested TUI clients, parent/child messaging and per-worker usage/todo ownership.
- **Personal terminals:** desktop PTY-backed terminals rendered with xterm.js; preserved by clear operations and retained outside ordinary tool pane eviction.

## History paging, replay and presentation limits

- Persisted session history is not rewritten. History pages accept 1–1000 records, with an 8 MiB per-page byte cap; the desktop initially loads the newest 500 records and supports loading older pages. Records are served in bounded transport chunks (4 MiB) with checksums, up to a 64 MiB encoded-record reconstruction limit.
- Gateway replay is in memory and bounded by default to 1,024 events and a 16 MiB byte budget, with a 64-event subscriber buffer. Slow subscribers are disconnected and recover via snapshot/replay or a fresh snapshot when the cursor is too old. Restarting the gateway loses replay and in-memory queue/pending-interaction state.
- Presentation subscriptions deliberately bound snapshot/context messages to the most recent 64 messages within a 1 MiB budget. Older transcript content remains available through paged history/search, not through the live subscription snapshot.
- Transport limits: 1 MiB request bodies, 16 MiB RPC responses and 16 MiB WebSocket messages. Oversized history responses fall back to smaller pages/chunked record retrieval.
- Queue entries, side-question output and pending interactions are not durable across process restarts. Provider health is observational, not an active connectivity probe.

## Configuration

- User configuration root: `~/.config/featheragent` (or `XDG_CONFIG_HOME` / platform equivalent; `FEATHERAGENT_CONFIG_HOME` for isolated setups). Main config: `config.yaml`; private credentials: `credentials.sh` or OS-protected credential file; sessions and usage are stored below the same root.
- Project state: `.featheragent/` (project config, `MEMORY.md`, owner-scoped `todos/`, skills and MCP integrations). Project agent files and `.env`/credentials are excluded from distributions by packaging checks.
- The setup wizard (`featheragent setup`) validates provider URL/key-variable/model/context/permission settings, backs up an existing `config.yaml` to `config.yaml.bak`, and never writes secrets into YAML.
- Environment overrides include `FEATHERAGENT_CONFIG_HOME`, `FEATHERAGENT_PREFIX`, `FEATHERAGENT_RTK_BIN`, `FEATHERAGENT_DDGS_PYTHON`, `FEATHERAGENT_DDGS_SCRIPT`, `FEATHERAGENT_SHELL`.
- Web configuration keys: `web.provider` (`featherbrowser`, or legacy `ddgs` label), `web.engine` (`auto`, `http`, `chromium`), `web.cache_dir` (defaults to `<FEATHERAGENT_CONFIG_HOME>/featheragent/featherbrowser/cache`), `web.cache_mode` (`persistent`, `private`, `stateless`), `web.offline` (blocks all external requests, including browser traffic), `web.allow_private_network` (default false), `web.max_chars` (0–200000; default extraction budget for `web_extract` when omitted, embedded default 12000), `web.browser_executable`, `web.timeout_seconds` (0 uses 30s) and `web.cache_seconds` (0 uses 24h). All are editable in `/settings`. See [docs/featherbrowser-integration.md](docs/featherbrowser-integration.md) for installation, capabilities, security, permissions, provenance, comparative evidence, limitations and troubleshooting.

## Known limitations

- **Platform qualification:** Linux AMD64 and Windows AMD64 are supported. v0.6.0 passed automated Linux checks plus maintainer-reported manual Linux TUI/desktop qualification on Arch Linux GNOME/Wayland. v0.6.1 passed native Windows AMD64 automated qualification plus maintainer-reported interactive manual Windows qualification on Windows 11 Pro AMD64 on December 21, 2026, including the checksummed artifact, installation, CLI/RTK, demo/mock/live TUI, gateway survival after PowerShell closure, desktop GUI, headless mode and uninstall. v0.7.0 adds the embedded FeatherBrowser runtime and retains the v0.6.1 Windows/security fixes; its automated qualification is recorded in [RELEASE_QUALIFICATION_V0.7.0.md](RELEASE_QUALIFICATION_V0.7.0.md). macOS AMD64/ARM64 remain experimental because interactive manual macOS qualification remains outstanding. Automated native CI qualification does not replace manual qualification. Graphical desktop functionality depends on native webview/GTK runtime availability and a display session. Native service-manager integration outside the experimental Linux user unit is not implemented.
- **Live validation:** No paid provider requests were made. Live-provider behavior, billed cost and semantic quality remain unverified. DDGS provisioning passed automated checks, but no live DDGS search was validated and optional manual DDGS provisioning was skipped.
- **History and replay:** bounded in-memory replay and presentation snapshots are not full transcript queries. Use persisted history paging/search for older content. Gateway restart clears live replay, queue and pending interactions; interrupted execution is not restored. Very large single records beyond the 64 MiB reconstruction limit cannot be reconstructed over the network transport.
- **Permissions/security:** Plan-mode terminal execution remains disabled until Linux sandbox hardening isolates filesystem Unix sockets outside the private runtime path; the read-only sandbox mount intentionally exposes readable host files. No general HTML sanitizer or content-attestation layer exists for fetched web content; treat it as untrusted. Credential redaction covers client-facing DTOs/events and does not rewrite tool arguments sent to execution/provider requests.
- **Web:** embedded FeatherBrowser v0.1.0 uses keyless public providers (Wikipedia/Wikinews, GitHub, Stack Exchange, FreeSerp and Tavily keyless mode); provider availability, ranking and freshness vary with live upstream services and are not guaranteed. Extraction supports HTML/text/JSON/XML/CSV/PDF/DOCX/PPTX with bounded Unicode character budgets, determinism and provenance; PDF parsing remains bounded by in-memory parser limits. Browsing uses static HTTP by default; JavaScript rendering, interaction and screenshots require an installed sandbox-capable Chromium and native browser qualification on Windows/macOS remains outstanding. Crawls are bounded and process-local (pause/resume state is not durable across restarts). SQLite storage is subject to logical quotas rather than physical WAL limits. Private-network blocking, DNS-rebinding protection, offline enforcement, isolated sessions and bounded downloads/timeouts apply by default and can reject valid hosts. Legacy DDGS files remain for compatibility only; Python is not required for runtime web tools. Live provider behavior and comparative evidence are recorded in FeatherBrowser `docs/milestone9-report.md`.
- **Subagents:** workers share the project working tree; concurrent edits to the same file are not automatically serialized. They cannot recursively delegate and are disposable (no resume). Lifecycle events are best-effort; terminal results use the parent mailbox. Late completion reports may wait for the parent's next turn.
- **Terminal/UI:** Plan mode denies terminal commands. Clipboard support depends on the desktop/terminal environment; TUI Ctrl+Shift+C may be intercepted by some terminal emulators, so Alt+C is the fallback. Interactive PTY behavior differs by OS and is covered by native tests where available.
- **Usage/cost:** costs are known only when provider prices are configured and provider usage fields are present; cached/reasoning fields remain unknown when omitted. Cache statistics are not fabricated. Usage-log retention/rotation for long-lived multi-installation use is still a future operational concern.
- **Benchmarks:** historical benchmark documents (`LIVE_BENCHMARK.md`, `TOKEN_BENCHMARK.md`, `TUI_BENCHMARK.md`) describe local measurements and methodology, not guarantees or equivalent billing comparisons. Obsolete measurement-only commands are not part of production packaging.

## Documentation and history

- [CHANGELOG.md](CHANGELOG.md) — release history.
- [RELEASE_NOTES_v0.7.0.md](RELEASE_NOTES_v0.7.0.md) — current release notes.
- [RELEASE_NOTES_v0.6.1.md](RELEASE_NOTES_v0.6.1.md) — previous release notes.
- [RELEASE_NOTES_v0.6.0.md](RELEASE_NOTES_v0.6.0.md) — previous release notes.
- [RELEASE_QUALIFICATION_V0.7.0.md](RELEASE_QUALIFICATION_V0.7.0.md) — current release qualification evidence.
- [RELEASE_QUALIFICATION_V0.6.1.md](RELEASE_QUALIFICATION_V0.6.1.md) — previous qualification evidence.
- [SERVICE.md](SERVICE.md) — gateway lifecycle and service notes.
- [PROTOCOL.md](PROTOCOL.md) — local network protocol.
- [CLIENT_MIGRATION.md](CLIENT_MIGRATION.md) and [internal/client/CAPABILITIES.md](internal/client/CAPABILITIES.md) — gateway client contract.
- [BETA_TESTING.md](BETA_TESTING.md) — optional platform testing instructions and bug-report template.
- [CROSS_PLATFORM.md](CROSS_PLATFORM.md) — cross-platform qualification evidence.
- [docs/featherbrowser-integration.md](docs/featherbrowser-integration.md) — embedded FeatherBrowser integration guide and M9 evidence.
- [RELEASE_CHECKLIST.md](RELEASE_CHECKLIST.md) — historical release readiness notes.
- Historical release notes are preserved: [v0.3.0](RELEASE_NOTES_v0.3.0.md), [v0.3.1](RELEASE_NOTES_v0.3.1.md), [v0.4.0](RELEASE_NOTES_v0.4.0.md).

## Verification and packaging

`./verify.sh` runs formatting (`gofmt`), `go vet ./...`, `go build ./...`, `go test -count=1 ./...`, `go test -race ./...` and `git diff --check`. Frontend validation runs in `frontend/`: `npm test -- --run`, `npm run check` and `npm run build`. Native package builders (packages report `v0.7.0`):

- Linux: `./pack-dist.sh` / `packaging/build-linux.sh [output-dir]`, validated by `packaging/linux/smoke-test.sh`.
- Windows: `packaging/windows/build.ps1`, validated by `packaging/windows/verify-package.ps1` on Windows.
- macOS: `packaging/macos/build.sh`, producing separate AMD64/ARM64 ZIPs with checksums.

## License

FeatherAgent is licensed under GPLv3. The bundled RTK companion and attribution notices are included in distributions (`LICENSE-rtk`, `rtk-ATTRIBUTION.md`).
