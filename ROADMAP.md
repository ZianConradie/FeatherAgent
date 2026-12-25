# FeatherAgent Roadmap

Status below reflects the README and `OVERNIGHT_REPORT.md`, plus the regression coverage added during this work. Milestone 10B's core implementation is complete and finalized; release-specific verification is tracked under Milestone 10E.

## Completed

- Milestones 1–9: core runtime, configuration/sessions, tools, tiling TUI, permissions/RTK, context/usage, web/memory/skills/interactions, subagents and MCP/dynamic tools (see README for detail).
- Milestone 10A: install and first-run setup as documented in README.
- Documented 10B foundations: credential-file loading, trusted DDGS discovery, restored-session rendering, dynamic BSP layout and chat anchoring, pane lifecycle cleanup, rendering fixes, interactive permission controls, activity indicator, and session/model/provider/settings commands.
- Milestone 10B tasks 1, 2 and 5 are implemented. Task 1 preserves combined command output and exit status; task 2 covers credential loading/trusted DDGS discovery; task 5 filters destinations to absolute HTTP(S) URLs.
- Live automatic compaction was verified: approximately 400k characters of context were reduced to 40k characters (about a 90% reduction), and the TUI context usage indicator refreshed from the compacted context.
- Todo lists are now scoped to the session ID instead of the working directory. The live runtime had fallen back to the shared `.featheragent/todos.json`; it now binds an owner-scoped checklist, and resumed/switched sessions rebind at the session boundary. New sessions start empty with no todo pane, resumed and switched sessions restore only their own checklist, and subagents keep independent todo files. The fix also recovers legacy sessions from their persisted `todo_updated` records when an owner-scoped file does not exist yet, without deleting session data.
- Session switching is guarded: `/new` and session resumption are refused while the parent turn is active or subagents are still running, and the status bar explains why. Browsing `/sessions` remains available, blocked attempts never cancel active work, and they leave the runtime, working directory, todo ownership and subagent persistence callbacks unchanged. Regression tests cover active parent turns, active subagents and successful switching when idle.
- Milestone 10B task 8 is implemented: `/providers` and `/settings` are interactive overlays with arrow-key navigation, Enter to edit or run an action, and Escape to cancel. Providers can be added, edited (name, base URL, API key environment variable) and removed; credential values are never read or displayed, and removal is refused when a model profile references the provider. Settings cover the context window, token/cost budgets, web and RTK options, permission mode and subagent concurrency, validate before saving, and mark each value as immediately applied or restart-required. Saves are atomic, target the project config layer, and preserve unrelated keys. Regression tests cover persistence, validation, provider reference protection, secret non-disclosure and mutation blocking.
- Configuration scope is fixed: project-level provider edits never rewrite global configuration, unchanged inherited providers are not copied into the project layer, and removing an inherited provider is refused instead of deleting it globally. Configuration mutations (settings saves and provider add/edit/remove) are blocked while the parent turn or any subagent is active; regression tests cover both cases.
- Milestone 10B task 9 is implemented: `/sessions` is a searchable, scrollable browser showing session IDs, titles, local timestamps, working directories and conversation previews. Typing filters titles, paths and previews; arrows, PgUp/PgDn, Home and End navigate; the selected row is highlighted; and resumption still goes through the existing session-switch guards, so browsing remains available during active work while Enter is blocked with a clear notification. Regression tests cover metadata and preview search, scrolling/highlighting, and guarded resumption.
- Milestone 10B task 10 automated integration coverage is in place: real session turns are streamed, cancelled and steered through the session store with resume checks; permission approval and denial run end-to-end through the TUI overlay and a real runtime tool; queued messages start a real runtime turn; `/mcp enable|disable` loads and unloads dynamic tools; pane capacity, queue admission and resize are driven through tool events; subagent spawn/completion recovery attaches nested clients and finalizes panes; and the delegate/message tools are covered across the worker lifecycle. A reproducible bug where `/mcp enable` and `/mcp disable` toggled the opposite state was fixed.
- Live-testing fixes from the 10B session:
  - **Session isolation:** `/new` and session resumption now release the previous session's nested subagent clients, event subscriptions and call-pane bookkeeping, reset focus to the chat pane, and remove finished workers from the manager. Late spawn events and the periodic sync can no longer recreate old panes. Persisted chat history restoration and the active-turn/active-subagent switching guards are unchanged.
  - **DDGS discovery:** the bridge is now discovered beside an explicitly configured Python interpreter (repo and distribution `share/ddgs` layouts) as well as from trusted executable roots, so a binary run outside the checkout (including `/tmp/featheragent`) works without setting both environment variables. `setup.sh` re-provisions when `ddgs` or `trafilatura` is missing, diagnostics name the resolved python/script and override variables, and transient bridge failures are retried once. Trusted-root checks, URL validation and SSRF protections are unchanged.
  - **Failed tool rendering:** failed `web_search`, `web_fetch` and other tool panes now render the tool error even when no output was streamed; process failures include the exit code.
  - **Session browser:** search covers the entire session transcript while previews stay short; rows are truncated to one terminal line and the visible-row budget accounts for the header, search field, navigation footer, notice and close line, keeping header, selection and controls on screen at small sizes.
  - **Cancellation:** cancelled or failed turns finalize running ordinary tool panes as failed so the next turn can clean them up; subagent, persistent todo and detached background-process lifecycles are preserved. A Linux regression test confirms the cancelled foreground process group actually exits.
  - **Todo inactivity:** each client hides its todo pane after 30 minutes without checklist activity, never while its owning agent is busy, preserves the checklist and progress, and reopens the pane on the next todo event. Parent and nested subagent clients keep independent timers.
  - **MCP authorization:** human launch approval waits on the caller's context while connection/initialization keeps the configured timeout. Expired or cancelled approvals cannot authorize execution or create trust records; existing trust signatures and first-launch approval are preserved.
  - These fixes are covered by regression tests, including simulated clocks for timed todo expiry and deadline-aware MCP/broker approvals. `GIT_PAGER=cat bash verify.sh` passed (`gofmt`, `go vet`, build, normal tests, race tests and `git diff --check`).
- The distribution launcher no longer sources `credentials.sh` in its shell. Both installed and development binaries load that file through the existing safe parser, so existing environment variables keep precedence and credential contents are never evaluated as shell code. Launcher regression coverage checks that the generated wrapper does not source the file and forwards the caller's environment and arguments.

### Confirmed 10B live test results

- Session isolation and subagent cleanup: `/new` and session switching released previous-session panes and clients without stale reattachment.
- Full-transcript session search and browser resizing: searches matched content beyond the preview, and the header, selection and controls stayed visible across terminal sizes.
- Terminal cancellation and failed tool rendering: cancelled foreground work stopped, detached background work survived, and failed tools showed their errors.
- MCP discovery, execution, `enable`/`disable` and delayed authorization: real integrations loaded, ran tools, respected toggles, and waited for human approval without losing the connection timeout.
- Clipboard selection and copying: mouse selection and the copy path worked in a live terminal.
- Web search and fetch with automatic DDGS discovery: both worked from an installed/out-of-tree binary without manually setting both DDGS paths.
- Distribution installation and setup wizard: installation and first-run configuration completed in a real shell.
- Configuration persistence and credential permissions: saved settings survived restart, and `credentials.sh` was created with `0600` permissions.

## Milestone 9 — Embedded FeatherBrowser integration

**Status: complete through v0.9.0.** v0.7.0 integrates FeatherBrowser; v0.7.1 adds the Issue #7 lazy MCP discovery fix; v0.7.2 fixes Issue #8 tool-pane lifecycle handling; v0.8.0 adds Issue #9 scoped project instructions; and v0.9.0 adds Issue #2 native Computer Use (see `RELEASE_QUALIFICATION_V0.9.0.md`).

## Milestone 11 — Native Computer Use

- Added a replaceable backend interface and integrated the `computer_use` tool into the registered runtime with capability discovery, screenshots, display bounds, pointer/keyboard actions, coordinate checks, cancellation and emergency stop.
- Added Linux X11, XDG Wayland portal/PipeWire, Windows and macOS backends. Screenshots are delivered in memory to multimodal providers and are excluded from persisted session history.
- Added opt-in OS-managed Wayland portal restore-token storage and an optional GNOME system-wide indicator with a Stop control. Native OS permissions and compositor consent remain authoritative.
- Fixed fresh-workspace GUI message submission and session directory resolution. Local tests and native CI pass; Windows/macOS Computer Use interaction and the latest live GUI Send check remain unverified.


- FeatherBrowser v0.1.0 components were copied and adapted into `internal/featherbrowser/` at upstream commit `9ec6349e716a1b5a1adfb219870771b936076278`; provenance and local changes are recorded in `internal/featherbrowser/UPSTREAM.md`. Users do not install FeatherBrowser separately.
- Runtime tools now include `web_search`, `web_extract`, `web_fetch` (compatibility), `web_browse`, `web_crawl`, `web_recall` and `web_capabilities`. State lives under the FeatherAgent application data directory by default and is configurable via `web.*` settings (engine, cache dir/mode, offline, private-network trust, character budget and browser executable).
- Permissions, cancellation, concurrency limits, offline/private-network enforcement, isolated browser sessions, screenshot output limits and bounded background crawl ownership are enforced through the existing FeatherAgent runtime.
- Comparative evidence in FeatherBrowser `docs/milestone9-report.md` supports replacing the runtime DDGS search/extraction path with embedded FeatherBrowser; legacy DDGS bridge/provisioning code and the `ddgs` configuration label remain for compatibility.
- Integration and security evidence, including deterministic tests and remaining limitations, is recorded in `docs/featherbrowser-integration.md` and FeatherBrowser `docs/milestone9-report.md`.

## Milestone 10C — Token efficiency and benchmarking

- A deterministic, local-only benchmark suite now covers ten workloads: simple conversation, source reading, edit-and-test, multi-file investigation, large terminal output, repeated reads, a ten-round coding session, subagent delegation, context compaction and dynamic MCP loading. It runs the real runtime, tools, usage tracker and lifecycle with scripted providers; no paid API credits or network calls are used. See `TOKEN_BENCHMARK.md` and `go test -run TestTokenBenchmark -v ./internal/benchmark`.
- Static request overhead was measured separately: initial context fell from 1,451 to 1,284 local-estimated tokens (11.5%), with tool schemas reduced from 1,295 to 1,128 (12.9%) without removing tools, required fields, enums, limits or security arguments.
- Model-facing output is now bounded while full detail remains available locally: foreground terminal output is capped at 32 KiB after RTK compression, and `process` wait/poll/log pages are capped at 32 KiB. Full spool files, TUI pane output, process ids and offset pagination remain available.
- Repeated identical reads of unchanged file content return a short `unchanged` marker instead of another full copy when the earlier content is still in context. Changed files, different ranges, compaction invalidation and the fourth-repeat guard still return/behave as before; pane artifacts keep the full page.
- Before/after deterministic totals: cumulative input 121,117 → 74,846 tokens (−38.2%), large-terminal workload 62,043 → 22,081 (−64.4%), peak context 60,583 → 20,788 (−65.7%), output unchanged at 581. Excluding the synthetic large-output case, cumulative input fell 59,074 → 52,765 (−10.7%). These are local tokenizer estimates, not live-provider claims.
- Regression coverage includes unchanged-read elision and pane preservation, terminal/process bounds, fourth-read blocking, initial-context/schema budgets, determinism, auxiliary permission accounting and provider-reported usage preservation.
- Deferred after the audit: adaptive compaction transcript budgets, subagent-specific prompt/tool profiles, and safe-case permission classification. Real-provider and external competitor measurements require the controlled methodology documented in `TOKEN_BENCHMARK.md`.

## Milestone 10B core implementation — complete

- Milestone 10B tasks 1–10 core implementation is complete. Pane management/layout tests cover the total visible-pane cap including chat/todo, the queued ninth pane, eligible FIFO eviction/protection, deferred persistent panes with latest-content updates, populated-layout resizing, and chat position/area across terminal sizes. Release-specific platform and provider validation is tracked under Milestone 10E.
- Status indicator and spinner activity lifecycle are implemented and regression-tested across agent transitions.

## Known limitations

- Live web search depends on public upstream providers and can still suffer rate limits or upstream failures; embedded FeatherBrowser reports partial success and provider status instead of hiding them. The legacy DDGS bridge remains available but is no longer the runtime web backend.
- Provider-exposed reasoning rendering and persistence are regression-tested but were not verified against a live provider.
- Todo inactivity expiry is covered by automated tests with a simulated clock, but it was not verified manually.
- Other platform-specific and provider-specific behaviors remain unverified, including macOS/Windows packaging and real-provider rate-limit/retry handling.
- Web-search redirect and scheme-less result destinations still need live validation.
- Ctrl+Shift+C can be intercepted by terminal emulators; Alt+C is the fallback. Selection auto-scroll requires continued pointer movement at an edge.
- Credentials parsing intentionally handles only `export NAME=value` lines; other shell syntax is rejected rather than evaluated.

## Milestone 10E — Release verification

Release-specific verification moved out of 10B. These are not open 10B implementation tasks.

- Release artifacts: `CHANGELOG.md` for v0.1.0, `dist/featheragent-arch-x86_64.tar.gz` and its `dist/featheragent-arch-x86_64.tar.gz.sha256` checksum.
- Release notes: this changelog documents implemented work and explicitly leaves real-provider, live-terminal, live-MCP, live-web, live-cancellation, live-subagent, long-session compaction, additional-shell upgrade paths, and macOS/Windows behavior as pending.
- Repository readiness: full offline verification suite passed (`GIT_PAGER=cat bash verify.sh`), `go vet`, `go build`, `go test ./... -count=1` and `go test ./... -race` repeated with no failures, `gofmt`/`git diff --check` clean, no committed credentials, no hardcoded development paths, and no debug-only runtime code paths.
- Distribution checked from current source: archive contents, executable permissions, bundled RTK and DDGS environment, launcher self-resolution, installer behavior, and install/reinstall preservation of configuration, credentials and payload files were verified in isolated prefixes.
- User idle observations recorded in `TUI_BENCHMARK.md` as short-duration measurements, not long-term memory stability proof.

Remaining 10E pending items:

- Real-provider smoke tests (OpenAI-compatible): streaming, tool calls, exposed reasoning, retries/rate limits, usage and cost reporting.
- Real terminal escape-sequence decoding (modifyOtherKeys/CSI-u), paste handling, Ctrl+Shift+C interception vs the Alt+C fallback, alt-screen behavior and mouse edge auto-scroll.
- Live HTTP MCP endpoints and additional real stdio MCP process/authorization edge cases.
- Live web search/fetch redirects, scheme-less destinations, SSRF/trust boundaries and network-failure behavior.
- Cancellation and mid-stream disconnects against a real provider with realistic latency.
- Subagent orchestration with live models, nested steering and process handoff.
- Long-session automatic compaction against a real model and large contexts.
- Installed-distribution upgrade paths and setup-wizard restart/permission edge cases in additional real shells.
- Platform-specific behavior on macOS and Windows.
- Final release-tag/sign/notes workflow for the actual publish step and reviewer confirmation that release notes, install diagnostics and supported-platform wording are ready.

## Planned features

- Milestone 10D: responsive pane limits for nested subagent clients, so child pane capacity and layout adapt to the terminal and pane size.
  - Status: in progress. Deterministic TUI benchmarks and regressions added; chat/Markdown caching, viewport-only rendering, adaptive pane capacity, queue-on-shrink/grow-to-admit, and idle-tick reduction implemented. See `TUI_BENCHMARK.md`.
- `/goal` command — behavior TBD.



- Interactive provider and settings management.
- Native Responses API adapter.
- Detect progress from shell-originated filesystem changes without expensive scanning.
- Continue 10C follow-ups: adaptive compaction budgets, subagent prompt/tool profiles and safe-case permission classification.
- TUI performance work and release preparation.
- Longer term: native graphical client, macOS/Windows compatibility, additional provider adapters, custom integration pane renderers, and semantic session search/document extraction if useful.

## Implemented UI updates

- User messages now display a small “You” label above the message and a subtle full-width contrasting background; assistant messages remain unboxed. Markdown wrapping, pane selection and scrolling, and restored session history use the same chat pipeline. Regression tests cover role distinction (including assistant text containing a standalone “You” line), structured restored history, multiline background coverage, retained Markdown and follow-tail scrolling.
- The status bar no longer repeats the lowercase activity state. Useful notifications and errors remain visible; internal activity state tracking and spinner timing are retained. UI styling and activity-indicator work is complete; full verification is run with `GIT_PAGER=cat bash verify.sh`.

- Milestone 10B task 7 is implemented: provider-exposed reasoning deltas and summaries render chronologically as independent muted blocks; only explicitly exposed reasoning is displayed, blocks expand during streaming, collapse with measured-duration headings, toggle by clicking, and reasoning stays excluded from model context. Persisted `reasoning_block` records restore with their complete content, duration and chronological position, and persisted records are the authoritative display history so startup and session switching no longer duplicate chat. Reasoning is finalized and persisted before later assistant text or tool calls and on cancellation, failure and interrupted streams. Streaming no longer re-renders the whole chat at a fixed width, and viewport anchoring uses the real pane width while preserving visible content. Regression coverage includes actual session restoration, multiple reasoning blocks interleaved with assistant text, duplicate prevention, failure/cancellation persistence, rendering width and scroll anchoring; providers with no exposed reasoning continue unchanged.
- A new user turn now clears completed and failed tool panes and discards queued completed or failed panes while preserving running tools, subagent clients, the chat pane and persistent todo panes; queued user messages defer that cleanup until their turn actually starts. The status bar shows cached estimated token usage against the configured context window (`context 67k/200k tokens (34%)`), colored yellow above 75% and red above 90%, and the cache invalidates on snapshot and compaction changes. Regression tests cover pane cleanup, queued-turn timing, cache reuse, compaction invalidation and warning thresholds.
