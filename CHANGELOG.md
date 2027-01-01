# Changelog

All notable changes for FeatherAgent are documented here.

## v0.9.1 — Quality stabilization

See [release notes](RELEASE_NOTES_v0.9.1.md) and [qualification](RELEASE_QUALIFICATION_V0.9.1.md).

### Fixed
- Corrected Windows Computer Use screenshot-to-desktop coordinate mapping, foreground validation, Unicode typing and line breaks. The activity overlay and Stop control avoid taking focus.
- Improved Windows gateway credential loading, hidden command execution, application icon and installer shortcut handling.
- Hardened session lifecycle, permission and persisted-record handling, workspace file boundaries, transport cleanup and desktop accessibility.

### Qualification
- Windows manual acceptance passed for text replacement, multiline input, screenshot interpretation, overlay transparency, emergency Stop, cleanup and GUI responsiveness.
- Stop stays latched until gateway restart. Cancellation during active typing and additional DPI configurations remain unverified.

## v0.9.0 — Computer Use

See [RELEASE_NOTES_v0.9.0.md](RELEASE_NOTES_v0.9.0.md) for platform support, limitations and upgrade notes.

### Added
- Native Computer Use backends for Linux X11, Linux Wayland portals, Windows and macOS, with screenshot, display, pointer, keyboard, permission and emergency-stop support.
- Reusable Wayland ScreenCast/RemoteDesktop sessions with optional OS-managed restore-token persistence, plus an optional system-wide GNOME Shell activity indicator.
- In-memory screenshot delivery to compatible multimodal models without persistence in session history.

### Fixed
- The desktop GUI now creates its initial session before submitting a message from a fresh workspace, and resolves that session inside the isolated project directory.

### Verification and limitations
- See [RELEASE_QUALIFICATION_V0.9.0.md](RELEASE_QUALIFICATION_V0.9.0.md) for final evidence. Windows and macOS Computer Use interaction remains unverified manually. The final live GUI Send check remains unverified.

## v0.8.0 — Native Project Instructions

See RELEASE_NOTES_v0.8.0.md for upgrade notes, compatibility, platform support and limitations.

### Added
- Native root and nested FEATHER.md and AGENTS.md discovery, scoped context refresh and active-file inspection across TUI, GUI and headless execution.
- Explicit precedence for user instructions, nested/root guidance and FEATHER.md over AGENTS.md in the same directory.
- Regression coverage for discovery, scope, refresh, resumed sessions, symlink isolation and permission enforcement.

### Changed
- Application and frontend metadata aligned to v0.8.0. Existing gateway protocol v1 and configuration/session compatibility are preserved.

### Verification and limitations
- See RELEASE_QUALIFICATION_V0.8.0.md for qualification, upgrade and native CI evidence.
- Platform status is unchanged from v0.7.2. No live-provider validation is claimed.

## v0.7.2 — Tool Discovery and Pane Lifecycle

See [RELEASE_NOTES_v0.7.2.md](RELEASE_NOTES_v0.7.2.md).

### Fixed
- Tool panes now finish on completion, failure or cancellation. Late events cannot reopen removed or completed panes, including after restoration.
- Improved pane cleanup and subagent isolation in the terminal and desktop interfaces.
- Retains Issue #7's lazy MCP discovery through `load_tool`, including disabled integration filtering and concurrent-load protection.

### Changed
- Application and frontend version metadata aligned to 0.7.2.

## v0.7.1 — Lazy MCP Integration Discovery

See `RELEASE_NOTES_v0.7.1.md` for upgrade notes, compatibility, platform support and known limitations.

### Fixed
- Removed automatic MCP integration index injection from ordinary system prompts. Configured MCP servers are no longer listed in every prompt; `load_tool` with no name performs explicit on-demand discovery of enabled integrations and returns their names and short descriptions without connecting.
- `load_tool` with a name now connects lazily, discovers server tools and registers them as turn-scoped dynamic tools only when requested.
- Discovery filters out disabled integrations, including when an integration is disabled while discovery or loading is in flight.
- Concurrent `load_tool` calls for the same integration are rejected instead of opening duplicate sessions or registering duplicate tools.
- Disabling an integration during an in-flight authorization or connection aborts the load, closes the session and prevents late tool registration or retained loaded state.
- Updated token benchmark prompt composition and documentation to reflect lazy MCP discovery.
- Includes the completed Issue #7 fix (PR #12, merged commit `85dff3235c572676a2dd03f266d29f1d08b73774`). Issue #8 and unrelated changes are not included.

### Changed
- Application version is v0.7.1; frontend package metadata aligned to 0.7.1; embedded FeatherBrowser provider `User-Agent` identifies `FeatherAgent/0.7.1` while retaining upstream attribution.
- Gateway transport remains protocol `v1`; existing v0.7.0 configuration, credentials, sessions, memories and usage data remain readable without destructive migration.

### Verification and limitations
- See `RELEASE_QUALIFICATION_V0.7.1.md` for local and native CI evidence, distribution artifact checksums and upgrade checks from v0.6.0, v0.6.1 and v0.7.0.
- Platform support is unchanged from v0.7.0: Linux AMD64 and Windows AMD64 are supported; macOS AMD64 and ARM64 remain experimental. No live-provider validation is claimed.

## v0.7.0 — Embedded FeatherBrowser Web Runtime

See `RELEASE_NOTES_v0.7.0.md` for upgrade notes, compatibility, platform support and known limitations.

### Added
- Embedded FeatherBrowser v0.1.0 runtime (`internal/featherbrowser/`, upstream commit `9ec6349e716a1b5a1adfb219870771b936076278`), compiled into the FeatherAgent binary with provenance and notices in `internal/featherbrowser/` and `share/licenses/featherbrowser/`.
- Seven production web tools: `web_search`, `web_extract`, `web_fetch` (compatibility), `web_browse`, `web_crawl`, `web_recall` and `web_capabilities`.
- Keyless multi-provider search with adaptive selection, canonical URL deduplication, deterministic fusion, provider attribution, explicit partial-success status and caching.
- Deterministic HTML/text/Markdown/JSON/XML/CSV/PDF/DOCX/PPTX extraction with `raw`/`full`/`main`/`focused` modes, Unicode character budgets, pagination, section selection, omission metadata and document/revision provenance.
- Isolated HTTP or optional Chromium browse sessions with element references, bounded screenshots (8 MiB per file, 32 retained) and optional explicit form-submission actions.
- Bounded scoped crawl jobs with page/depth/request/byte/worker/duration/output/retry limits and background start/status/pause/resume/cancel control tied to runtime shutdown.
- Local stored-document full-text recall, revisions, diffs and cache statistics, including offline use.
- Embedded `web.*` configuration (`provider`, `engine`, `timeout_seconds`, `cache_seconds`, `cache_dir`, `cache_mode`, `offline`, `allow_private_network`, `max_chars`, `browser_executable`), validated on load and editable in `/settings`.
- Linux distribution `uninstall.sh` and explicit upgrade/uninstall documentation.

### Changed
- Application version is v0.7.0; frontend package metadata aligned to 0.7.0; embedded FeatherBrowser provider `User-Agent` identifies `FeatherAgent/0.7.0` while retaining upstream attribution.
- Production web tools now use the embedded FeatherBrowser runtime instead of the legacy Python DDGS bridge. `web.provider: ddgs` remains accepted as a compatibility label, `web.python` remains accepted for older configuration, and legacy DDGS files remain optional for comparison.
- Runtime web tools no longer require Python; Chromium remains optional for JavaScript browsing, interaction and screenshots.
- Model-facing schemas advertise all supported per-tool arguments; browse output caps changed/removed element lists; recall search/revision compact output honors `max_chars`.
- Includes all v0.6.1 Windows qualification and security fixes (Windows AMD64 supported, PowerShell 5.1 defaults/quoting, detached gateway, junction/reparse-point escape rejection, background descendant cleanup, stale gateway identity cleanup).
- Gateway transport remains protocol `v1`; existing v0.6.0/v0.6.1 session and configuration data remain readable without destructive migration.

### Verification and limitations
- See `RELEASE_QUALIFICATION_V0.7.0.md` for local and native CI evidence, artifact checksums, install/upgrade/uninstall results and the independent audit.
- No paid provider requests or live DDGS search validation were performed. Keyless web providers can rate-limit or fail; partial results and provider errors are reported explicitly. Chromium is optional; native Windows/macOS browser interaction qualification remains outstanding, and macOS AMD64/ARM64 remain experimental.

## v0.6.1 — Windows Qualification Release

See `RELEASE_NOTES_v0.6.1.md` for upgrade notes, platform support, installed-platform requirements and known limitations. No new features and no v0.7.0 work.

### Changed
- Application version is v0.6.1; frontend package metadata aligned to 0.6.1.
- Windows AMD64 promoted from beta to **supported**. The maintainer completed the interactive manual Windows TUI, gateway, desktop GUI, headless and uninstall qualification on Windows 11 Pro AMD64 on December 21, 2026 against the checksummed Windows artifact. Linux AMD64 remains supported; macOS AMD64 and ARM64 remain experimental.
- Windows installer documentation now records the required process-scoped `RemoteSigned` execution policy (or approved equivalent). The installer does not change machine or user execution policy.

### Fixed (Windows compatibility)
- Fixed Windows PowerShell 5.1 parameter defaults in `packaging/windows/build.ps1` and `packaging/windows/setup-ddgs.ps1`; `$PSScriptRoot` defaults are now computed in the script body, with packaged-script regression coverage.
- Fixed Windows PowerShell 5.1 native-argument quoting for the DDGS Python verification command and added exit-status checking.
- Fixed gateway termination when the launching Windows console closes by starting the gateway with `DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP`.
- Fixed skills and filesystem junction/reparse-point escapes, including linked skills roots and linked project/global ancestors, for discovery, reads and mutations.
- Fixed background terminal commands on Windows to attach descendants to the job object and perform full cancel/wait/cleanup on `kill` and process-manager shutdown.
- Fixed stale gateway identity files after Windows `TerminateProcess` and reused-PID handling so a recycled PID is not mistaken for a live or nested gateway.
- Converted platform-specific integration, benchmark, filesystem, terminal, RTK and sandbox fixtures to native Windows PowerShell equivalents without skipping Windows coverage.

### Verification and limitations
- Automated qualification passed on native Windows AMD64 and the retained Linux, Windows and macOS CI targets: Go tests, race tests, `go vet`, frontend tests/checks/build, Wails binding checks, benchmark tests, packaging smoke and package mode checks, DDGS provisioning and final-artifact install/upgrade/uninstall.
- Maintainer-reported interactive Windows qualification passed on December 21, 2026: final-artifact SHA-256 verification, isolated installation, CLI help/version, RTK version, demo and mock TUI, live gateway TUI with localhost-only configuration, gateway survival after PowerShell closure (PID 29568), gateway shutdown and termination, desktop GUI interaction/reconnection/session persistence, headless mock execution/session persistence, and uninstallation. The installer required a process-scoped `RemoteSigned` execution policy.
- Optional manual DDGS provisioning and live DDGS search were skipped because automated provisioning passed. No paid provider requests were made and no live-provider or live DDGS search validation is claimed.
- Native CI is automated qualification only; interactive manual macOS qualification remains outstanding, so macOS stays experimental. See `RELEASE_QUALIFICATION_V0.6.1.md` for complete evidence.

## v0.6.0 — The Efficiency Update

See `RELEASE_NOTES_v0.6.0.md` for compatibility notes, platform support and known limitations.

### Added
- Persistent goal workflows with bounded execution, review, amendments and recovery across TUI, desktop and gateway clients.
- Progressive compaction, protected-fact retention, archive-backed recall and changed-file/repeated-read context tools.
- Session usage persistence and cache-aware accounting that preserves unknown provider cache metrics.
- Controlled local efficiency comparison against frozen v0.5.0, with shared-path and current-only measurements separated.

### Changed
- Application version is v0.6.0; frontend package metadata aligned to 0.6.0.
- Restrict subagent control to parent agents and preserve goal lifecycle and usage persistence across clients.
- Keep gateway transport at protocol `v1`; existing v0.5.0 session data remains readable without destructive migration.

### Verification and limitations
- Local release qualification includes Go tests, race tests, `go vet`, Go builds, frontend tests/type checks/build, Wails binding checks, benchmark tests and host-supported packaging checks.
- Automated Linux package smoke and isolated Full, Terminal, Desktop and Headless mode checks passed. The maintainer reported all seven manual Linux checks passed on Arch Linux GNOME/Wayland using the package from commit `91867c7`; an optional `PySocks` warning during DDGS provisioning did not prevent installation.
- Native CI failures were resolved in sequence: run `50468489190` on `462c17e` failed Windows AMD64 and macOS AMD64/ARM64 (archive handle leak, test path canonicalization, POSIX-only integration test commands and TUI synchronization); run `50489850949` on `9599c52` failed Windows AMD64 and macOS AMD64 on the desktop reconnect test because it waited for a streamed delta instead of terminal turn completion; and run `50494485706` on `c7b93a4` failed Windows AMD64 only on `TestGoalDefaultsJudgeModelUnlimitedRoundsAndPersistsGoalID` because a 5-second total deadline covered a 4.71-second first round under CI contention, not a goal lifecycle defect. Goal lifecycle tests now use bounded 20–30 second waits and the reconnection test subscribes before starting. Native CI run `50496391125` on `0062097` then passed all four native targets for every applicable build, packaging, integration and complete Go test suite check. Milestone 6.8 is complete. Automated checks do not replace interactive manual qualification; Linux manual checks passed, Windows/macOS interactive manual qualification remains outstanding, and labels remain Linux AMD64 supported, Windows AMD64 beta, and macOS AMD64/ARM64 experimental.
- Scripted benchmark token estimates do not establish live-provider behavior, provider cache hits/performance, billed costs/savings, live latency or semantic model quality. No paid provider requests were made.

## v0.5.0 — The Graphical Interface and Gateway Release

See `RELEASE_NOTES_v0.5.0.md` for upgrade notes, compatibility details and known limitations.

### Added
- Native graphical desktop client (`featheragent desktop`) using Wails v3, Svelte/TypeScript and xterm.js, connected to the local gateway with tiled panes, session sidebar/search, settings editor, usage panel, permission/clarification dialogs and personal terminals.
- Local authenticated gateway architecture supporting both GUI and live TUI clients: versioned loopback HTTP/WebSocket transport (`v1`), bearer authentication, compatibility handshake, managed gateway lifecycle (`featheragent gateway start|stop|restart|status`), bounded replay/subscriptions, bounded history paging and automatic reconnection.
- Structured GUI Todo pane with status indicators and progress counters; GUI `/copy` with explicit clipboard failure reporting; GUI `/clear`, `/new`, `/model`, `/permissions`, `/settings` and `/usage` parity within the desktop-supported command subset.
- Bounded history paging/search navigation, presentation subscriptions, session-switch/generation guards, context-usage refresh across model rounds, config-busy guidance, cancellation retry for stalled turns and demo/mock mode reporting fixes.
- Gateway/client/transport/desktop/deployment regression coverage, frontend workspace/App tests, Wails binding identifier integrity test and native packaging compatibility checks.
- Release documentation for graphical installation, gateway lifecycle/configuration/troubleshooting, command differences, history/replay limits and platform compatibility.

### Changed
- Application version is v0.5.0; frontend package metadata aligned to 0.5.0.
- GUI pane management enforces the eight-visible-pane default, never evicts running/protected panes, queues new work at capacity, replaces eligible completed panes immediately when space is needed, starts retention at completion, clears previous ordinary completed tool panes on new prompts and preserves protected panes on `/clear`.
- Removed the obsolete `cmd/rssmeasure` development measurement command from the source tree/production packaging while retaining benchmark documentation and tests.
- Linux packaging/install scripts check GTK4/WebKitGTK 6 graphical runtime dependencies and build prerequisites; distribution payload includes updated documentation.

### Platform support
- Linux AMD64 — supported; graphical runtime requires GTK4/WebKitGTK 6 libraries and a display session.
- Windows AMD64 — beta; graphical runtime requires WebView2 (typically present on current Windows).
- macOS AMD64 and ARM64 — experimental; no manual macOS qualification.

## v0.4.0 — The Orchestration Update

Release candidate: prerelease; see `RELEASE_NOTES_v0.4.0.md`.

### Added
- Configurable Maximum Panes in `/settings` and YAML (`max_panes`), default 8 and range 1–32; effective capacity adapts to terminal dimensions. Changes apply immediately, eligible queued work resumes, and running/protected panes are not evicted.
- `/clear` removes completed ordinary tool panes from the visible layout without clearing conversation context/history; chat, todo/clarification, running tool, and subagent panes remain protected.
- Delegation supplies concise active assignment awareness to newly delegated tasks when explicit context is omitted; deliberately parallel assignments remain allowed.

### Reliability and verification
- Release reserved subagent concurrency when manager shutdown races with worker factory completion.
- Added regressions for pane clear/capacity/resize and subagent assignment/shutdown handling.
- Existing limitations: concurrent subagents share a project working tree and writes to the same file are not automatically serialized; coordinate file ownership. The lifecycle event stream is best-effort, while terminal completion reports use the parent mailbox. Subagents remain disposable, bounded-concurrency workers and cannot delegate recursively.

### Platform support
- Linux AMD64 — supported.
- Windows AMD64 — beta.
- macOS AMD64 and ARM64 — experimental.
- See `RELEASE_NOTES_v0.4.0.md`; classifications unchanged.

## v0.3.1 — The Reliability Update

### Reliability
- Pane retention timers now begin only after tool execution finishes, giving users the full configured duration to inspect output.
- Automatically recover from interrupted provider streams without duplicating completed tool calls.
- Bound recovery from repeated identical tool calls instead of immediately terminating the turn.
- Enforce pane capacity consistently when persistent panes and queued tools interact; running tools are preserved and queued requests resume as capacity becomes available.
- Make `/usage` scrollable and constrain it to terminal dimensions, including on resize.

### Regression coverage
- Added context-compaction coverage for long, tool-heavy histories and continuation. No compaction defect was confirmed.
- Added deterministic pane-limit and usage-overlay regressions.

### Platform support
- Linux AMD64 — supported.
- Windows AMD64 — beta.
- macOS AMD64 and ARM64 — experimental.
- See `RELEASE_NOTES_v0.3.1.md`; platform classifications are unchanged from v0.3.0.

## v0.3.0 — The Cross-Platform Update

### Added
- Native Linux AMD64, Windows AMD64, macOS AMD64 and macOS ARM64 distributions, packaging and platform-aware install paths.
- Windows user-local ZIP install/uninstall scripts with user PATH configuration; optional DDGS provisioning.
- Native ConPTY foreground terminal support on Windows and native process/terminal handling across targets.

### Verification and support limits
- Native CI passed on all four targets, including full Go tests and platform package verification.
- Linux AMD64 is supported; Windows AMD64 is beta. Manual beta testing confirmed application launch only; comprehensive manual testing was not completed.
- macOS AMD64 and ARM64 are experimental; manual macOS testing was unavailable. Automated CI is not manual interactive qualification.
- See `RELEASE_NOTES_v0.3.0.md` and `CROSS_PLATFORM.md`.

## v0.2.0 (pre-alpha) — Subagent and TUI refinements

### Added

- Added the `/copy` slash command to copy chat content to the clipboard.
- Parent agents automatically resume when a subagent finishes, including when waiting for worker completion.
- Subagent messages are isolated by session, preventing messages from leaking across sessions.
- Added regression tests for `/copy`, automatic parent resumption, and subagent-message session isolation.

## v0.1.0 (pre-alpha) — Milestone 10

First public release candidate, built on the Milestone 1–9 runtime and the Milestone 10A/B deployment and live-testing fixes.

### Readiness status

This release was prepared from branch `milestone-10b-overnight`, including the final process-ID reliability improvements. The ancestor of the publishable history is `origin/main` head `fe29c33` (“feat: complete milestone 10A - installation and setup”).

### Implemented

- Core runtime, OpenAI-compatible provider, YAML configuration and JSONL sessions (Milestones 1–2).
- Terminal, file and process tools with cancellation, budgeting, deduplication and sandbox prep (Milestone 3).
- Fullscreen tiling TUI with recursive BSP layout, chat anchoring, eight-pane capacity, tool renderers, input history, mouse selection/copy, slash overlays and keyboard/mouse navigation (Milestone 4).
- Plan/Manual/Auto/Bypass permissions, local RTK compression, fail-closed Bubblewrap sandbox prep, and disabled Plan-mode terminal execution pending sandbox hardening (Milestone 5).
- Reactive/manual context compaction, session search, `/usage` analytics, token/cost budgets, retry/overflow/repeat detection, and `cl100k_base` fallback token counting (Milestone 6).
- DDGS web search and safe page extraction, on-demand memory, Agent Skills, persistent todos, and interactive clarification (Milestone 7).
- Configurable subagents with independent contexts, delegate/message messaging, nested client rendering, parent/child messaging and worker lifecycle (Milestone 8).
- User integration directories, lazy `load_tool`, MCP stdio and Streamable HTTP transports, permission enforcement and turn-scoped dynamic tools (Milestone 9).
- One-command development setup, interactive `featheragent setup` wizard, self-contained Arch Linux x86-64 distribution, installer, launcher, credential-file loading, trusted DDGS discovery, restored-session rendering, dynamic layout/chat invariants, pane lifecycle cleanup, rendering fixes, interactive permission/session/model/provider/settings overlays, activity indicator, and copy/selection fixes (Milestones 10A/B).
- Deterministic token benchmark suite and static overhead reductions (Milestone 10C).
- Deterministic TUI benchmark suite and regressions for chat/Markdown caching, viewport-only rendering, adaptive pane capacity, queue-on-shrink/grow-to-admit, and idle-tick reduction (Milestone 10D).

- Live provider activity and tool generation progress.
- Improved terminal/process output retrieval guidance.
- Removed arbitrary static prompt and tool-schema token ceilings.
- Preliminary live token and idle RAM comparisons.

- Shorter process IDs to improve model reliability and reduce token overhead.
- Verified failed-command output recovery with a live provider.
- Verified isolated installation and reinstall data preservation.

### Known limitations

- Pre-alpha. Targeted at Arch Linux x86-64 only. macOS/Windows packaging is deferred.
- Extended real-provider testing, live terminal escape-sequence behavior, live HTTP/stdio MCP edge cases, live web redirect/SSRF behavior, live cancellation/mobile disconnects, live subagent orchestration, and long-session compaction against real providers are pending.
- Plan-mode terminal execution remains disabled pending sandbox hardening; filesystem Unix sockets outside the private `/run` are not isolated.
- The bundled DDGS environment works only when its interpreter and pinned packages run on the target machine; otherwise the installer rebuilds it from pinned requirements, which needs network access.
- Ctrl+Shift+C can be intercepted by some terminal emulators; Alt+C is the portable copy fallback.
- Web-search URL absolutization is still pending; DDGS may return scheme-less or redirect-href URLs.
- `credentials.sh` is parsed only for `export NAME=value` lines.
- Offline verification used deterministic harnesses. Live provider benchmarks were also conducted; see LIVE_BENCHMARK.md.

### Verification

Release preparation ran the complete offline verification suite (`gofmt`, `go vet`, `go build`, `go test -count=1`, `go test -race`, and `git diff --check`), repeated the race-enabled suite, and added regression coverage for the behavioral changes in Milestones 10B, 10C and 10D. Real-provider and platform-specific items remain explicitly pending.

### Release artifacts

- `dist/featheragent-arch-x86_64.tar.gz`
- `dist/featheragent-arch-x86_64.tar.gz.sha256`

See `RELEASE_CHECKLIST.md` for the underlying readiness notes and remaining pending items.
