# FeatherAgent

**Lightweight by design. Powerful by choice.**

A token-efficient, modular AI coding agent with a Hyprland-inspired tiling terminal interface. Inspired by the lightweight experience of [Claude Code](https://github.com/anthropics/claude-code), the capabilities of [Hermes Agent](https://github.com/NousResearch/hermes-agent), and the dynamic tiling of [Hyprland](https://github.com/hyprwm/Hyprland).


## Performance

In three preliminary live development benchmarks:

| Agent | Total reported tokens | Average idle RAM |
|---|---:|---:|
| **FeatherAgent** | **131,804** | **37.2 MiB** |
| Codex | 1,056,504 | 260.6 MiB |
| Hermes | 734,637 | 270.1 MiB |

FeatherAgent used **87.5% fewer reported tokens than Codex**
and **82.1% fewer than Hermes** across these workloads.

See [live benchmark results and methodology](LIVE_BENCHMARK.md)
for correctness checks, configurations and limitations.
These are preliminary measurements, not guaranteed savings
or equivalent billing comparisons.


> **Current public release: v0.3.1 — The Reliability Update.** FeatherAgent v0.4.0 is the current development prerelease (pending final publication). Linux AMD64 is supported. Windows AMD64 is beta; manual beta testing confirmed launch, but comprehensive interactive qualification was not completed. macOS AMD64 and ARM64 are experimental; manual macOS testing is unavailable. Native CI exercises builds, package/install paths and full Go suites on all four targets, but does not establish complete interactive platform qualification. See [release notes](RELEASE_NOTES_v0.3.1.md) and [platform installation instructions](BETA_TESTING.md).

## FeatherAgent v0.4.0 — The Orchestration Update

This development prerelease adds configurable Maximum Panes (1–32, default 8), a visual `/clear` command for completed ordinary tool panes, and concise active-assignment awareness when delegating subagent tasks. `/clear` does not remove conversation history or model context; it preserves chat, todo/clarification panes, running tools and subagents. Pane capacity adapts to terminal dimensions and settings changes apply immediately.

Subagents continue to share the project working tree: simultaneous writes to the same file are not automatically coordinated, so assign distinct file ownership for parallel changes. Lifecycle events are best-effort; completion reports use the parent mailbox. Subagents remain disposable, bounded-concurrency workers and cannot recursively delegate. Platform classifications are unchanged: Linux AMD64 supported, Windows AMD64 beta, macOS AMD64/ARM64 experimental. See `RELEASE_NOTES_v0.4.0.md`.

## v0.3.1 platform support

- **Linux AMD64 — supported.** Native build/package and full Go suite passed.
- **Windows AMD64 — beta.** Native CI and extracted-package installer checks passed. Manual beta testing confirmed that the application launches; comprehensive manual testing was not completed.
- **macOS AMD64 — experimental.** Native CI/build checks passed; manual testing unavailable.
- **macOS ARM64 — experimental.** Native CI/build checks passed; manual testing unavailable.

Automated native verification is not equivalent to manual interactive qualification. See [installation instructions](BETA_TESTING.md), [release notes](RELEASE_NOTES_v0.3.1.md) and [cross-platform qualification evidence](CROSS_PLATFORM.md).

### Reliability updates in v0.3.1

- Pane retention timers begin only after tool execution finishes, giving users the full configured duration to inspect output.
- Interrupted provider streams recover automatically without duplicating completed tool calls; repeated identical calls use bounded recovery instead of immediately terminating the turn.
- Pane capacity accounts for persistent panes and queued tools, preserving running tools and resuming queued work when space is available.
- `/usage` is scrollable and constrained to terminal dimensions, including during resize.
- Additional context-compaction regression coverage was added; no compaction defect was confirmed.


## Installation (Arch Linux x86-64)

For development, from the repository root:

```sh
./setup.sh          # build FeatherAgent and RTK, provision the DDGS environment
./setup.sh --verify # additionally run the complete verification suite
./setup.sh --dist   # additionally assemble dist/featheragent and its tarball
```

The assembled distribution is self-contained and needs no Go, Rust, Node.js or
Python package installs from the user:

```sh
tar -xzf dist/featheragent-arch-x86_64.tar.gz
cd featheragent
./install.sh        # installs to ~/.local by default (FEATHERAGENT_PREFIX overrides)
featheragent setup  # one-time interactive configuration
featheragent        # live fullscreen TUI (bare prompt runs one live turn headless)
```

`install.sh` checks platform dependencies, asks before invoking `pacman`, and
re-running it updates the binaries while preserving configuration, credentials,
memories, sessions and usage data. The launcher resolves bundled components
relative to the installation. Both the launcher and the standalone binary load
`~/.config/featheragent/credentials.sh` through the safe parser, so it can be
run from any working directory. The wizard writes validated YAML to
`~/.config/featheragent/config.yaml` (backing up any previous file to
`config.yaml.bak`) and stores the API key only in the private `credentials.sh`
(`0600`), referenced from YAML through `api_key_env`. Existing prompt files are
never overwritten.

## At a glance

- **Implemented token efficiency:** RTK output compression with token-based savings, reactive and `/compact` context compaction, bounded `session_search`, on-demand memory and skill indexes, and `/usage` analytics.
- **Roadmap — terminal desktop:** Fullscreen TUI, automatic tiling, live tool output, code viewers, diffs and nested subagent clients.
- **Implemented foundation:** Go runtime, OpenAI-compatible provider, YAML configuration, JSONL sessions and an append-only local usage log.
- **Implemented MCP:** global/project integration directories, lazy `load_tool`, stdio and Streamable HTTP transports, permission enforcement, turn-scoped dynamic tools and `/mcp` management.
- **Implemented safety and resilience:** Plan, Manual, Auto and Bypass permissions, opt-in RTK compression, fail-closed Plan-mode read tools, cancellable retries, overflow recovery and budget approval; Plan-mode terminal execution remains disabled pending sandbox hardening.
- **Roadmap — flexible agents:** User-defined subagents, independent contexts, bidirectional messaging and configurable internal models.
- **Implemented state:** Local configuration, JSONL sessions, context compaction, usage persistence, `.featheragent/MEMORY.md`, `.featheragent/todos.json` and global/project Agent Skills. Model requests and web content may use remote services.

## Development TODOs

Milestone 1 provides an independently runnable Go runtime, OpenAI-compatible streaming adapter, and mock-only terminal client. Provider-neutral options outside this milestone—such as vision, native prompt-cache controls and provider-specific parameters—remain unsupported; stable prefixes allow automatic prefix caching where the provider offers it.

### Milestone 1 — Core runtime
- [x] Initialize Go module and modular package structure.
- [x] Implement independent agent loop and typed event/control interface.
- [x] Implement unified model provider interface and OpenAI-compatible adapter.
- [x] Support streamed text and tool calls, sequential tool execution and cancellation.
- [x] Add a minimal runnable client and mock-provider tests.

### Milestone 2 — Configuration and sessions
- [x] Implement YAML configuration, role-specific models and separate credentials.
- [x] Add append-only JSONL event history and session recovery/resume.
- [x] Resolve working directory and project configuration.
- [x] Add plain-text core prompt and global `SOUL.md` loading.

### Milestone 3 — Terminal and file tools
- [x] Implement `terminal` and `process`, including cancellation, a service-classification interface and process ownership.
- [x] Implement `read_file`, pagination, output budgets and context-generation invalidation for deduplication.
- [x] Implement `edit_file` and `write_file`, exact matching, stale-state checks, shared locks and atomic writes.
- [x] Verify file and process behavior in controlled local tests; keep terminal execution disabled by default until permissions exist.

Milestone 3 passed `go test ./...`, `go test -race ./...`, `go vet ./...` and mock CLI smoke tests. Terminal commands remain disabled by default until Milestone 5 permissions; tests explicitly enable them. Full process output is retained in a temporary disk spool, while inline/model-facing output is capped at 4 MiB. `process` supports bounded byte and line retrieval; spools are removed when the owning manager closes. Service classification uses a typed interface and a configurable model-based classifier when the `service_check` role is available. `FileSystem.InvalidateReads` advances the deduplication generation; Milestone 6 now calls it after successful automatic or manual compaction.

### Milestone 4 — Fullscreen tiling TUI
- [x] Implement chat, input, streamed Markdown, keyboard/mouse navigation and status area.
- [x] Build recursive largest-pane splitting, bottom-left chat placement and resize/reflow.
- [x] Add eight-pane capacity, 300-second visibility timeout, FIFO eviction and waiting queue.
- [x] Implement terminal, code, unified diff and generic pane renderers.
- [x] Add slash-command overlays, input history, message queue, `/btw`, `/steer` and cancellation controls.
- [x] Test simulated nested clients and pane lifecycle edge cases.
- [x] Add per-pane mouse scrolling, text selection with Ctrl+Shift+C copy, and chat input selection editing.

Milestone 4 passed `gofmt -l .`, `go vet ./...`, `go build ./...`, `go test ./...` and `go test -race ./...`. The TUI ships SGR mouse input reassembled across split read buffers (escape bytes no longer leak into the chat input), wheel scrolling of the pane under the cursor without changing keyboard focus, independent per-pane vertical and horizontal scroll offsets, click-drag selection in read-only pane bodies with Ctrl+Shift+C copy, and editor-style selection in the chat input (shift+arrows, Ctrl+A, cut/copy/paste, delete-replaces-selection) while Ctrl+C remains the exit shortcut. **Known performance issue:** slow mouse/touchpad panning — every drag event re-derives pane body sources and re-renders the full fixed-size view, so fast panning stutters on large buffers; deferred to Milestone 10 for profiling and optimization. **Unfinished regression tests:** dedicated tests for the new interaction layer were not written before the milestone closed — split/complete SGR mouse parsing with an empty input, wheel routing with focus invariance, shift-wheel horizontal scroll, selection coordinate mapping and ANSI/padding-free extraction (including horizontal scroll and chrome exclusion), input click-to-cursor geometry, shift-arrow/Ctrl+A selection, editable input vs. read-only pane content, Ctrl+C quit vs. Ctrl+Shift+C copy against a fake clipboard, and CSI-u/modifyOtherKeys key parsing. Existing coverage only exercises chat scroll tracking, focus cycling with mouse selection, independent pane scrolling, gutter-fixed horizontal scrolling, the renderers, pane lifecycle and exact viewport sizes. **Deferred:** unifying `paneBodyAt` and `paneBodySource` (a selection triggers a second glamour render of the chat body); enhanced-key reporting is disabled on VTE terminals, so modified combinations such as Ctrl+Shift+C fall back to plain control bytes there and Alt+C is the portable copy binding (Milestone 10B); pasted text that equals a binding name (for example `tab`) can still trigger that binding, a pre-existing limitation left unchanged.

### Milestone 5 — Permissions and RTK
- [x] Implement Plan, Manual, Auto and Bypass modes with runtime enforcement.
- [x] Fork RTK, strip unneeded features and build the Rust companion binary locally.
- [x] Integrate compression while preserving authorized raw output for the UI.
- [x] Test read-only isolation, approval flows, compression and error paths.
- [x] Implement a fail-closed Bubblewrap sandbox and disable Plan-mode terminal execution until Unix-socket isolation is hardened.

Milestone 5 passed `gofmt`, `go build ./...`, `go test ./...`, `go test -race ./...`, `go vet ./...` and `git diff --check`. Plan-mode terminal execution is disabled by default: the permission layer denies every `terminal` call before execution, including harmless inspection commands, while `read_file` and read-only `process` actions remain available. A fail-closed Bubblewrap backend is implemented and tested but is not reachable from Plan mode until the hardening item below is resolved. Manual, Auto and Bypass keep their existing approval/classification behavior. **Remaining sandbox hardening requirement:** filesystem Unix sockets outside the private `/run` (for example some sockets under `/tmp` or a home directory) are not isolated; Plan-mode terminal execution must remain disabled until that is addressed. The sandbox also intentionally exposes readable host files through a read-only mount. `bwrap` is an optional Linux-only system dependency reserved for future enablement; no Go dependency was added for sandboxing.

### Milestone 6 — Context and usage
- [x] Implement reactive/manual compaction, original-history preservation and stable cache-aware prompt assembly.
- [x] Implement `session_search` over JSONL history.
- [x] Add `/usage`, model/role breakdowns, token/cost budgets and RTK savings estimates.
- [x] Add GPT-4-compatible `cl100k_base` fallback token counting.
- [x] Implement retry, overflow recovery and repeated-call detection.

Milestone 6 passed `gofmt -l .`, `go build ./...`, `go test -count=1 ./...`, `go test -race ./...`, `go vet ./...` and `git diff --check`. Provider-reported usage wins whenever present; the embedded `cl100k_base` tokenizer is the fallback and also supplies request breakdowns. The original JSONL history is never rewritten: compaction appends a replacement-context record and replay starts from the latest one. Unchanged prompt prefixes are preserved between rounds and turns; OpenAI-compatible automatic prefix caching benefits from that stability, but no provider cache metrics are invented. Usage is stored at `~/.config/featheragent/usage/events.jsonl` (or under `XDG_CONFIG_HOME`) for current-session, today and lifetime totals. Retries cover transient/429/5xx/network failures up to three times with cancellable backoff and `Retry-After` guidance; context overflow gets one compaction recovery; repeated identical tool calls stop before a fourth execution; side-effecting tools are never replayed automatically. **Remaining limitations:** reactive compaction needs a configured context window; session search is keyword-only and the tool currently reports project-scope errors if no working directory is available; costs stay unknown unless both input and output prices are configured; cache/reasoning fields remain unknown when the provider omits them; budget approval persists for the current turn; subagent usage is attributed per worker and included in aggregate totals; prompt-cache statistics are not reported by providers and are not fabricated.

### Milestone 7 — Web, memory, skills and interactions
- [x] Integrate DDGS through an isolated Python environment.
- [x] Implement `web_search` and `web_fetch` with their read-only panes.
- [x] Implement on-demand project memory and Agent Skills support.
- [x] Add the bundled `featheragent` skill and approval-protected persistent skill changes.
- [x] Implement `todo` with persistent checklist pane and `ask_user` with focused question pane.

Milestone 7 passed `gofmt -l .`, `go build ./...`, `go test -count=1 ./...`, `go test -race ./...`, `go vet ./...` and `git diff --check`. DDGS runs through `integrations/ddgs/setup.sh`, which creates a local virtual environment from pinned `ddgs` and `trafilatura` versions; each search or extraction starts a one-shot Python process and no background service is left running. `web_search` returns deduplicated titles, URLs and snippets, supports 0–365-day recency, caches results for a configurable TTL and never fetches result pages automatically. `web_fetch` accepts one public HTTP(S) URL, rejects credentials, non-default ports, private/loopback/link-local/multicast destinations and unsafe redirects at validation, DNS resolution and connection time, then extracts clean Markdown and paginates the model-facing output while keeping the full page in a read-only pane. Web content is labelled untrusted and is never summarized by an LLM. Search result URLs are clickable in the pane.

Memory lives at `.featheragent/MEMORY.md` and is read only on demand; a missing file reads as empty and mutations use the shared stale-state checks and atomic writer. Skills use standard `SKILL.md` frontmatter, with project skills taking precedence over global skills and the bundled `featheragent` skill available everywhere. Only names and descriptions enter ordinary prompts, in deterministic order; full instructions and reference files load through the `skill` tool or `/skills <name>`. Installed skills can be invoked as `/skill-name`, while built-in command names win. Persistent create/update/delete operations require an explicit approval independent of permission mode, and bundled skills are read-only. Scripts inside skills are never executed automatically.

Todo state is stored outside the conversation with a revision number (an owner-scoped file per session or agent, with the legacy `.featheragent/todos.json` fallback), so it survives compaction and session recovery without sharing between agents. The `todo` tool supports read, replacement and ID-based merge with `pending`, `in_progress`, `completed` and `cancelled` statuses. Its protected pane is excluded from ordinary pane capacity, FIFO eviction and visibility expiry, is updated in place, and closes once every task is completed or cancelled; unfinished tasks remain stored. `ask_user` accepts one to five questions with optional choices and recommendations, always accepts custom text, pauses the turn for a focused protected pane, and fails closed without an interactive client or when cancelled. The TUI adds `/skills`, the skills overlay, todo restoration, sequential clarification answers and clickable search URLs.

**Milestone 7 limitations:**

- **Web setup and coverage.** Live web access requires Python 3.10+, `integrations/ddgs/setup.sh` and the pinned Python packages; each request starts a fresh Python process, so startup and extraction add latency. DDGS is the only implemented search provider, and its recency argument is mapped to day/week/month/year buckets rather than exact dates. Fetching covers public HTTP(S) HTML, XHTML and plain text only; JavaScript-heavy sites, authenticated pages, cookies, anti-bot challenges, PDFs and office documents are not supported, and extraction fidelity varies by site. The conservative DNS and redirect checks can also reject otherwise reachable hosts, and proxy environment settings are intentionally ignored.
- **Web and network limits.** Page downloads are capped at 5 MiB, bridge responses at 8 MiB, and extraction/search processes default to a 30-second timeout. Redirects are limited to 10, only default HTTP/HTTPS ports are accepted, and URL credentials are rejected. Search output is capped at 12 KiB, fetched pages at 64 KiB per request (up to 2,000 lines), and read-only page panes at 200,000 bytes of extracted Markdown. The 64-entry search/fetch cache is in memory, process-local and lost on exit; there is no persistent web cache or full-page archive, and a configured TTL of zero selects the 15-minute default rather than disabling caching.
- **Untrusted content.** SSRF checks constrain network destinations, not page content. Extracted text is labelled untrusted and is never summarized by an LLM, but prompt injection or misleading content can still influence the model. Markdown cleanup removes inline base64 image payloads; there is no general HTML sanitizer or content-attestation layer. Search-result URLs are opened through `xdg-open` on the host desktop.
- **Project memory.** Memory is limited to `.featheragent/MEMORY.md`; there is no global, session or subagent memory, automatic retrieval/injection, semantic search, summarization or structured merge. Files are plaintext, capped at 32 MiB, and model-facing reads are capped at 32 KiB with a truncation marker. Concurrent external edits are detected through stale-state checks and must be retried after rereading.
- **Agent Skills.** Discovery covers local global/project directories and the bundled skill; there is no remote registry, package manager or automatic update channel. Skills are instructions only: scripts and other executable resources are never run automatically. Skill names and descriptions are indexed (descriptions are shortened to 300 bytes), reference reads are capped at 1 MiB, model-facing skill reads at 32 KiB, and approval previews at 4 KiB. Persistent create/update/delete always requires an interactive approval independent of permission mode, including Bypass. Mutations replace files atomically without merging concurrent external edits, and the prompt-visible skill index is assembled at runtime creation, so newly changed skill metadata appears only in the next session/restart (the `/skills` overlay reads the live directory).
- **Todo ownership.** Interactive sessions use an owner-scoped checklist under `.featheragent/todos/<owner>.json` (the legacy project file remains the fallback when a caller supplies no owner); each subagent gets its own owner file, so parallel workers do not share task state. There are no priorities, tags, assignments, timestamps, undo history or cross-process merge (conflicting writers receive a stale-state error). Model-facing checklist output is capped at 32 KiB, and the state file is plaintext. A protected TUI pane remains open while tasks are unfinished and closes when all tasks are completed or cancelled.
- **Clarification workflow.** `ask_user` is available only with the interactive TUI; CLI/noninteractive execution fails closed. It supports one to five questions, up to nine choices per question, recommendations and always-available custom text, but choices are single-select with no default preselection. Questions are shown sequentially; a pending request blocks the turn until answered or cancelled, with no timeout and no restart persistence for an unanswered pane.
- **TUI integration.** `/skills` and `/skills <name>` view installed skills and installed skill names can be invoked as slash commands, but the overlay does not edit skills; persistent changes go through the approval-protected `skill` tool. Installed skill names are not added to slash-command autocomplete. Web-search URLs are clickable, while fetched-page links are rendered as Markdown rather than opened by the pane.

The Milestone 7 permission boundary is explicit: Plan mode permits read-only `web_search`, `web_fetch`, `memory` reads, `skill` reads, `todo` reads and `ask_user`, while memory mutations, todo mutations, skill mutations and other side effects are denied. Every persistent skill mutation also requires the separate approval above, even in Bypass mode. Plan-mode terminal execution remains disabled pending sandbox hardening.

### Milestone 8 — Subagents
- [x] Implement configurable, description-selected subagent profiles.
- [x] Give each independent session and subagent its own todo checklist, or an explicitly scoped shared checklist, instead of the single project-scoped `.featheragent/todos.json`; define ownership, persistence, concurrency and cleanup for nested clients.
- [x] Implement `delegate`, `message_agent`, independent contexts and disposable parallel workers.
- [x] Render complete nested FeatherAgent clients with an independent eight-pane limit, including chat.
- [x] Support parent/child messaging, cancellation, process handoff, concise final reports and cleanup.

Milestone 8 passed `gofmt -l .`, `go build ./...`, `go test -count=1 ./...`, `go test -race ./...`, `go vet ./...` and `git diff --check`. Configured `subagents` profiles are exposed to the parent as names and descriptions, and `delegate` starts disposable asynchronous workers with fresh contexts; the parent keeps working and receives concise completion reports through its mailbox at the next model-round boundary. `message_agent` allows parent-to-active-child and child-to-parent messages only, rejects completed/unknown/sibling recipients, and never interrupts an executing tool. Workers inherit the project directory, authorized capabilities, live permission mode and shared budgets, but use a forked filesystem read state, forked approval broker, independent compaction/read deduplication, owner-scoped todo checklist and per-agent usage attribution. The worker registry deliberately omits `delegate`, and the manager also rejects a factory that exposes it.

Maximum Panes defaults to 8 and is configurable in `/settings` or with `max_panes` in configuration (valid values 1–32). An unset value uses 8. Capacity is additionally bounded by the current terminal dimensions; queued pane requests resume as room becomes available. Running and persistent panes are protected when reducing the limit. `/clear` visually removes completed ordinary tool panes while preserving chat, context, running work, todo/clarification panes and subagents.

Subagent concurrency defaults to 2 and is configurable with `subagent_concurrency` (0–32; 0 selects the default); the manager also caps retained workers at 1,000. Each worker appears as a complete nested TUI client with its own chat, input, recursive tiling, eight-pane capacity, streaming output, scrolling, focus, todo/clarification panes and usage status. `Ctrl+Tab` moves parent focus back out of a nested client, while clicks and keys are translated into the focused client. Running subagent panes are protected from timeout and FIFO eviction; completed panes become ordinary expirable panes. A nested `/cancel` stops only that worker, while cancelling the parent turn stops all active workers; application exit waits briefly for cleanup before releasing unhanded child processes. Equal-area splits prefer ordinary tool panes, then subagent client panes, then chat, while preserving the bottom-left chat placement and chat-size invariant. JSONL history records spawns, messages, lifecycle events and completion reports with an `agent_id`, and the existing keyword session search can retrieve them. **Limitations:** workers are disposable and cannot be resumed; only two workers run concurrently by default; there is no automatic waiting strategy or workspace removal; nested clients are independently sized but share the parent session store, and additional workers beyond pane capacity remain attached but wait for a visible pane slot; a late completion report that arrives after the parent turn has fully finished remains queued until the parent's next turn; subagent panes are not separately persisted for crash recovery beyond their JSONL events.

### Milestone 9 — MCP and dynamic tools
- [x] Implement user integration directory and `load_tool`.
- [x] Initialize MCP connections lazily and expose schemas on demand.
- [x] Preserve permission boundaries and output budgets for loaded tools.
- [x] Connect loaded tools to generic pane rendering.

Milestone 9 uses the official Go MCP SDK (`github.com/modelcontextprotocol/go-sdk`). Integrations are discovered from `~/.config/featheragent/integrations` and `<project>/.featheragent/integrations`; each YAML file names one integration. Ordinary model context receives only integration names and short descriptions. The `load_tool` tool initializes an integration on demand, lists its tools, and registers them for the current turn only; dynamic tool names are namespaced as `mcp__<integration>__<tool>`. Duplicate loads are rejected, tool-name collisions fail registration, and all dynamically loaded tools are removed when the turn ends, including on cancellation or load failure. Local stdio launches require explicit user authorization through a trust store that records only command/argument/env-reference signatures, never secret values. Credential-bearing `env` and HTTP `headers` values must use `env:VAR` references. Server-provided read-only annotations are hints only; permission classification still applies to `load_tool` and every dynamically loaded tool. MCP output is bounded for model context while full authorized output remains available through tool events/panes.

Verification covers output bounding, credential resolution, connection errors/timeouts/cancellation, mandatory local stdio authorization (including modified project configurations), subagent permission inheritance with independent registry cleanup, and a token-overhead baseline for 0, 10, and 100 configured integrations. Unloaded tool schemas do not increase schema overhead: the schema overhead is 52 for all three counts. The total context overhead, which additionally includes the integration name/description index, is 52 for 0, 115 for 10, and 655 for 100 configured integrations.

### Milestone 10 — Personal deployment and release preparation
- [x] Build development setup script and interactive `featheragent setup` wizard.
- [ ] Run end-to-end smoke tests and real-provider coding tests.
- [ ] Profile prompt and tool token costs; optimize based on measurements.
- [ ] Profile and fix slow mouse/touchpad panning in the TUI (known Milestone 4 performance issue).
- [ ] Add usage-log rotation and retention for long-lived installations.
- [ ] Add session-runtime integration tests for automatic compaction persistence and resume, plus additional failure/cancellation compaction coverage.
- [x] Test personal Arch Linux deployment (isolated install with a mock OpenAI-compatible provider).
- [x] Prepare installation instructions, licensing and upstream attribution for public release.

#### Milestone 10A — One-command install and first run

`setup.sh` builds the Go binary with debug symbols stripped, builds the
`feather-rtk` companion when Cargo is present, provisions the pinned DDGS
virtual environment and can assemble the distribution. `pack-dist.sh` bundles
`featheragent`, `feather-rtk`, the DDGS bridge and provisioned interpreter
environment, licenses and `install.sh`/`INSTALL.md` under
`dist/featheragent/`, producing `dist/featheragent-arch-x86_64.tar.gz` plus a
SHA-256 checksum. Measured on this machine: 98 MB unpacked and 32 MB
compressed.

The installer writes a launcher at `$FEATHERAGENT_PREFIX/bin/featheragent`
and the payload under `$FEATHERAGENT_PREFIX/lib/featheragent/`. The launcher
resolves the bundled RTK binary and DDGS interpreter from its own real path,
sets `FEATHERAGENT_RTK_BIN`, `FEATHERAGENT_DDGS_PYTHON` and
`FEATHERAGENT_DDGS_SCRIPT`, sources the optional credential file, and then
executes the bundled binary. Installation, repeated installation, config
generation, mock-provider live headless turns, mock/demo modes and bare TUI
startup were exercised in isolated temporary prefixes and XDG directories.

`featheragent setup` (also accepted as `--setup`) prompts for an
OpenAI-compatible provider name, base URL and API-key environment variable,
the main model and its reasoning effort, optional internal role models
(`compaction`, `permissions`, `service_check`), context and output limits, and
the default permission mode. Optional prompt files are written only when they
do not already exist. Credentials are never written into YAML; a repeat run
with an empty key keeps the previously stored secret. The complete verification
suite (`gofmt`, `go vet`, `go build`, `go test -count=1`, `go test -race` and
`git diff --check`) passes.

Limitations: the distribution currently targets Arch Linux x86-64 only; the
bundled DDGS environment is reused only when its interpreter and packages work
on the target machine and is otherwise rebuilt from pinned requirements (which
needs network access); the installer offers `pacman` only; and the smoke tests
used a local mock provider, not a paid real-provider coding session.
Interactive provider/model discovery, graphical installers and macOS/Windows
packaging remain deferred.

#### Milestone 10B — Live-testing defect fixes

- Installed and development binaries load
  `~/.config/featheragent/credentials.sh` through the same safe parser; the
  distribution launcher no longer sources the file in its shell. The parser
  accepts only `export NAME=value` lines, skips variables already present in
  the environment, ignores a missing file and refuses a group/world-readable
  file with an actionable `chmod 600` message. No shell is invoked, so the
  launcher and the standalone binary behave the same.
- DDGS discovery is now restricted to trusted installation paths. The bridge and
  its interpreter are resolved only from the real executable's directory and
  parents (walking up to five levels), plus `FEATHERAGENT_DDGS_PYTHON` and
  `FEATHERAGENT_DDGS_SCRIPT` overrides. The working directory is deliberately
  not searched, so a bridge dropped into an untrusted directory is never/executed.
- Resumed TUI sessions render their restored history immediately instead of
  showing an empty chat pane; the stored JSONL data is unchanged.
- The layout keeps chat bottom-left and at least tied for the largest pane.
  Splitting stops touching chat when the remaining half would be smaller than
  the largest tool pane, odd widths give the left child the larger half, and
  equal-area splits still prefer ordinary tool panes, then subagent panes, then
  chat. A regression test walks 16 additions at six terminal sizes.
- A new user turn clears finished ordinary tool panes (and never-started queued
  ordinary panes) while keeping chat, history, persistent todo/clarification
  panes, subagent clients and running background panes. Queued user messages are
  still consumed only when a turn starts processing.
- Markdown renders at the pane's own width with no document margin, so wide
  panes no longer wrap at 80 columns and copied text has no renderer padding.
  Read-file panes use the real source line number from the numbered output and
  render non-numbered metadata without a fabricated gutter. Failed tool and
  process panes show the actual error text. The status bar reports context usage
  as tokens used / window size plus a percentage.
- The permissions overlay now supports an interactive mode-selection mode: with
  no argument, `/permissions` opens a navigable option list (plan / manual / auto
  / bypass) driven by up/down/Enter/Esc. With an argument it still parses and
  applies the mode directly. The permissions overlay also highlights
  Approve/Deny and accepts arrows, Enter, `y`/`n`, Esc and Ctrl+C.
- A prominent color-coded agent status indicator is shown above the status bar:
  READY, THINKING, WORKING, WAITING, COMPLETED, FAILED and CANCELLED, with an
  animated busy-spinner while the agent is THINKING or WORKING.
- New TUI slash commands are implemented: `/new` creates a fresh session;
  `/sessions` opens an interactive list of stored sessions (Enter resumes);
  `/model` opens an interactive list of configured role→profile mappings (Enter
  applies the chosen model and effort); `/providers` shows provider and credential
  enrollment status; `/settings` shows effective configuration.
- Dragging a selection to the top or bottom body edge auto-scrolls the pane and
  keeps selection endpoints in document coordinates, so selections extend
  beyond the viewport and copy complete rows. `Alt+C` is a portable copy
  binding for terminals that cannot report Ctrl+Shift+C distinctly; Ctrl+C
  still cancels and exits.

Remaining limitations: Ctrl+Shift+C is still reserved by some terminal
emulators before it reaches FeatherAgent, so `Alt+C` is the reliable fallback
there. Selection auto-scroll runs only while pointer motion continues at the
body edge; it does not animate on its own. The credentials parser intentionally
supports only the `export NAME=value` subset that the setup wizard writes, not
arbitrary shell syntax. The distribution and real-provider smoke-test limits
from 10A still apply. Web search result URL absolutization is still pending:
the DDGS bridge may return scheme-less or redirect-href URLs, and a Go-side
resolver has not yet been added.

### Future / deferred
- [ ] Native graphical client using the same runtime and tiling principles.
- [ ] macOS and Windows compatibility.
- [ ] Native adapters for additional model providers.
- [ ] Custom integration pane renderers.
- [ ] Consider semantic session search and document extraction if useful.

## Technical design

The following sections preserve roadmap designs and open decisions. They describe intended behavior, not shipped functionality unless the Milestone status above says otherwise.

### 1. Vision and priorities

FeatherAgent is planned as a coding-first agent built from scratch, using existing projects as design references rather than inheriting their architecture. General-purpose capabilities remain extensible.

Priority order:

1. Low token consumption, while retaining functionality and reliability.
2. Clean, responsive interface.
3. Runtime performance and other optimizations.

Use as many tokens as necessary, but as few as possible. Implement functionality first, measure actual token consumption, then optimize the largest contributors. Avoid imposing a prescribed coding workflow on the model. User preferences belong in SOUL.md and skills; runtime safety, permissions and tool contracts remain enforced independently of prompt instructions.

### 2. Architecture and dependencies

- Go modular monolith; one primary application and Go module.
- Fullscreen TUI first; graphical desktop client later, using the same runtime interface.
- Agent runtime independent of the interface; headless execution must be possible without a graphical client.
- Native Go channels and typed events connect runtime and interface. UI commands are sent back through an explicit control interface.
- Independently loadable optional capabilities; avoid unnecessary services and abstraction layers.
- OpenAI-compatible provider implementation first, behind a unified provider interface. Native provider adapters can be added later.
- Keep dependencies minimal: prefer the Go standard library and add a module only when it removes more complexity than it introduces. Milestone 6 added `github.com/tiktoken-go/tokenizer` with its embedded `cl100k_base` vocabulary (no runtime download), which brings `github.com/dlclark/regexp2/v2`. Milestone 7 added no Go module for web access: it uses `net/http` plus the existing `gopkg.in/yaml.v3`. Python 3.10+ is required only for the optional DDGS integration, whose `ddgs` and `trafilatura` versions are pinned by `requirements.txt` and `requirements.lock`. Sandboxing invokes Bubblewrap directly without an abstraction layer. `bwrap` is an optional Linux system dependency reserved for re-enabling Plan-mode terminal execution after hardening; until then Plan terminal is denied regardless of whether `bwrap` is installed.
- Maintain RTK locally at `integrations/rtk/` as a stripped-down source tree rather than depending on a separate GitHub fork. Build the Rust companion with Cargo, keep command-specific filters, and preserve the upstream Apache-2.0 `LICENSE` and `ATTRIBUTION.md`. Do not reimplement its compression logic in Go by default.
- DDGS as initial web-search backend, integrated through an isolated Python environment (`integrations/ddgs/`) and a one-shot Go-to-Python bridge. Keep provider interfaces interchangeable; run `integrations/ddgs/setup.sh` before live web use.
- Development `setup.sh` installs/builds required components, and the Arch Linux x86-64 distribution bundles them behind a one-command `install.sh`. The interactive `featheragent setup` wizard configures providers, models, limits and permissions without hand-editing environment files; API keys live in a private credential file referenced by `api_key_env`.
- Arch Linux first. Public-release usability, macOS and Windows support are deferred.

**Dependency philosophy:** prefer the Go standard library and small, direct integrations over frameworks or wrapper layers. Add a Go module only for a concrete capability the standard library cannot reasonably provide. External binaries are optional, discovered at runtime and never required for core operation; RTK is locally maintained source under `integrations/rtk/`, and Bubblewrap is an optional system tool reserved for future Plan-terminal enablement.

**Dependency and distribution requirements:** Dependencies are acceptable when they provide meaningful functionality. All dependencies required for built-in FeatherAgent functionality must be bundled or automatically provisioned by the installer. Users must not have to manually run pip install, npm install, npx, cargo install or similar commands to enable built-in features. Prefer precompiled binaries, embedded resources and isolated runtime environments. Installation should require one command. Avoid requiring compilers on end-user machines. User-installed third-party MCP servers are exempt from this requirement. Implementation of these distribution requirements belongs to Milestone 10.

#### Proposed repository layout

```text
featheragent/
├── cmd/
├── internal/
│   ├── agent/
│   ├── providers/
│   ├── tools/
│   ├── context/
│   ├── sessions/
│   ├── permissions/
│   ├── subagents/
│   ├── skills/
│   ├── usage/
│   ├── config/
│   ├── events/
│   └── tui/
│       ├── layout/
│       ├── panes/
│       ├── overlays/
│       └── components/
├── integrations/
│   ├── rtk/
│   └── ddgs/
├── skills/
│   └── featheragent/
│       └── SKILL.md
├── docs/
├── go.mod
├── go.sum
└── README.md
```

Folder names are a proposed starting structure, not a requirement to introduce empty abstractions.

#### Event interface

Example events: `agent.started`, `agent.message.delta`, `agent.completed`, `tool.started`, `tool.output.delta`, `tool.completed`, `tool.failed`, `subagent.spawned`, `subagent.message`, `subagent.completed`, `permission.requested`, `permission.resolved`, `context.compacted`, `usage.updated`, `todo.updated`. Include ownership/agent and call identifiers where needed. Do not make the core depend on a pane renderer. Critical state transitions must not be lost when the UI is slow.

### 3. Agent runtime and providers

A turn begins with a user request. Stream model text and tool calls. Execute all calls from a model response **sequentially in the requested order**; return their results together in the next model request. Continue until completion, cancellation, a blocker or a configured budget pause. Background services and independent subagents are exceptions to blocking execution, not a change to the per-agent sequential tool-call policy.

Support streaming responses/tool calls, configurable reasoning effort, vision attachments, reasoning summaries where exposed by the provider, provider-specific parameters, prompt caching where supported, cancellation, configurable context window and output-token maximum. Handle unsupported features gracefully; do not invent provider usage fields.

No hard model-round limit by default. Optional token and cost budgets; ask the user when configured limits are reached. Detect repeated tool-call loops. Compact context as needed. Retry transient failures with exponential backoff, respecting provider retry guidance; retry network errors up to three times. Invalid credentials stop the request with an actionable error. Context overflow triggers compaction and retry where feasible. Tool failures return to the model for recovery. No automatic model fallback unless explicitly configured. All retries are visible and cancellable.

#### Role-specific models and subagent selection

Main, compaction, permissions and service-check models are configurable independently; missing roles fall back to the main model. Subagents are user-defined profiles with a model, effort and natural-language description. The main agent selects profiles from their descriptions; the runtime does not hardcode a task-to-model hierarchy.

Illustrative configuration (model names/efforts are user examples; not validated API identifiers):

```yaml
models:
  main: luna
  compaction: luna-light
  permissions: luna-light
  service_check: luna-light
context:
  window_tokens: 128000
  max_output_tokens: 8192
  compact_at: 0.8
  keep_recent: 8
budget:
  max_tokens: 200000
  max_cost_usd: 2.00
subagent_concurrency: 2
subagents:
  luna-light:
    model: gpt-6-luna
    effort: low
    description: Simple edits, renaming and codebase exploration.
    input_per_mtok: 1.00
    output_per_mtok: 2.00
  luna:
    model: gpt-6-luna
    effort: max
    description: General-purpose coding, implementation and debugging.
    context_window: 128000
    max_output_tokens: 8192
    input_per_mtok: 1.00
    output_per_mtok: 2.00
    cached_per_mtok: 0.25
  sol:
    model: gpt-6-sol
    effort: medium
    description: Complex tasks Luna cannot solve.
  astra:
    model: gpt-6-astra
    effort: medium
    description: Exceptionally difficult tasks Sol cannot solve.
```

Prices and model identifiers above are illustrative; configure values for the providers you actually use. `subagent_concurrency` caps simultaneously running workers (0–32, with 0 selecting the default of 2). `context.window_tokens`/`max_output_tokens` are global fallbacks, while `context_window` and `max_output_tokens` on a subagent profile take precedence. `compact_at` is a fraction of the context window (default `0.8`) and `keep_recent` is the target number of recent messages (default `8`). A zero budget disables that limit. Pricing requires both `input_per_mtok` and `output_per_mtok`; `cached_per_mtok` is additionally required to price cached tokens.

### 4. Configuration, context and persistence

#### Configuration

YAML global configuration under `~/.config/featheragent/`, with optional `.featheragent/` project overrides. Keep API credentials separate from project configuration. Core system prompt exists as an editable plain-text file; no dedicated prompt-editing command. The precise configuration schema, secret store and prompt filename are implementation decisions.

Milestone 7 adds an optional `web` section; omitted values use the DDGS bridge and its defaults:

```yaml
web:
  provider: ddgs          # the only implemented provider; other names are rejected
  python: /path/to/python # optional override for the integrations/ddgs/.venv interpreter
  timeout_seconds: 30     # 0–300, per search/extraction process
  cache_seconds: 900      # 0–86400, in-memory result cache
```

Paths are also discoverable through `FEATHERAGENT_DDGS_PYTHON` and `FEATHERAGENT_DDGS_SCRIPT`. If the virtual environment or bridge is missing, the web tools return an actionable setup error and the rest of the runtime continues to work.

`featheragent` uses the current working directory; `featheragent /path/to/project` selects a directory; resuming restores the session's working directory. Project config, memory and skills resolve against that directory.

#### Prompt assembly and context

Use stable prompt sections to improve cache reuse: core prompt, SOUL.md, system tool definitions, user integration names and short descriptions, skill names and short descriptions, subagent profiles, and environment information. Full project memory, skills and user tool definitions load only on demand. Keep required runtime instructions concise, but do not force an arbitrary 2,000-token budget.

Reactive compaction at a configurable context threshold, with manual `/compact`. Preserve original session history. Use a configurable compaction model and make prior messages retrievable. Track when compaction invalidates cached read knowledge; do not return deduplication stubs referencing content that is no longer available. Prefer stable prompt/cache prefixes and avoid unnecessary compaction.

**Implemented:** compaction triggers only when a context window and token counter are configured; manual `/compact` is available in the TUI. The compactor cuts at a user-message boundary, keeps recent turns, repairs tool-call/result pairings and asks the configured compaction role (falling back to main) for a summary. Success appends a `compaction` JSONL record with a complete replacement context; failures and cancellations leave the active context and original records untouched. `FileSystem.InvalidateReads` runs after successful compaction. The runtime avoids duplicating an already-present system prompt and appends rather than reorders unchanged message prefixes.

#### Persistence and memory

- Append-only JSONL session files: user/assistant messages, tool calls and results, compaction events, subagent reports and other necessary state. Support crash recovery and resuming. Keep raw output separately where needed, referenced from session events. Never confuse a compressed prompt with the original transcript.
- `SOUL.md`: global identity, communication preferences and instructions; always loaded. Agent modification requires user approval.
- `.featheragent/MEMORY.md`: human-readable, agent-managed project memory, loaded only when explicitly requested. No automatic project-memory injection on quick tasks.
- Session history: actual conversation and event history, with on-demand retrieval of compacted or past content.
- Search JSONL files initially with keywords, not embeddings or a database. Semantic search is a possible future improvement, not a requirement.

#### Tool output and usage

Use the RTK fork for terminal compression. Shared output management limits model-visible output, stores oversized output locally, and provides references/pagination for retrieval. Full authorized output remains inspectable in the TUI. Foreground terminal output is capped at 32 KiB model-facing after compression; `process` wait/poll/log pages use the same 32 KiB bound with offset pagination. Native tools and MCP responses need their own output limiting even when RTK cannot handle them. Repeated identical reads of unchanged file content return a short marker instead of another full copy while the prior content remains in context; changed content, different ranges and post-compaction reads return full text. Do not summarize source files automatically.

`/usage` tracks provider-reported input, output, cached and reasoning tokens when available; per-model/subagent totals; estimated costs; context utilization; estimated breakdown of prompt/tool definitions/tool output/history; estimated RTK savings; and internal calls (compaction, permissions, service checks and `/btw`). Include current session, today and lifetime ranges. Use GPT-4's `cl100k_base` tokenizer (tiktoken or a compatible Go implementation) as the fallback for estimates; label estimates clearly. Pricing not available from the provider/configuration should be shown as unknown, not zero.

**Implemented:** the `/usage` overlay renders current-session, today and lifetime totals, per-model rows, internal-call counts, request breakdowns and RTK token savings. Cached and reasoning tokens are subset fields and are never added again to input/output totals. The usage log is append-only and reloaded on startup; RTK savings use token-counted original/compressed output rather than byte lengths. Optional `budget.max_tokens`/`budget.max_cost_usd` limits pause the turn through the existing TUI approval broker; denial or cancellation stops the turn without discarding completed work. Unknown prices and unavailable cached/reasoning fields are labelled unknown, and unknown cost triggers budget approval instead of being treated as zero.

`TOKEN_BENCHMARK.md` documents the deterministic ten-workload benchmark, static overhead survey, audit and before/after results. The suite uses scripted providers and local `cl100k_base` estimates; provider-reported usage remains authoritative when available. Run it with `go test -count=1 -run TestTokenBenchmark -v ./internal/benchmark`. `TUI_BENCHMARK.md` documents the TUI render and idle-tick benchmarks and the regression coverage added in Milestone 10D. Both reports are local/deterministic and do not claim live-provider or competitor measurements.

### 5. Permission modes

| Mode | Behaviour |
|---|---|
| Plan | Read-only. File inspection and web research allowed; writes, edits and other side effects blocked. Enforce at runtime, including commands and MCP tools; when read-only status cannot be verified, refuse the operation. |
| Manual | Ask the user to approve every tool call. |
| Auto | Determine whether an operation is safe and whether human approval is needed, using a configurable model. Deterministic checks can handle obvious cases and reduce model calls. Uncertain or failed classifications require user approval rather than silently proceeding. |
| Bypass permissions | No interactive permission checks. Explicitly selected by the user. Does not remove tool correctness checks, process ownership or structural runtime constraints. |

Permissions propagate to subagents and loaded tools; subagents cannot independently elevate their authority. Persistent skill and SOUL changes require user approval as separately agreed. Permission checks are not merely system prompt instructions. Plan-mode terminal execution is currently disabled at the permission layer because the Bubblewrap sandbox does not yet isolate filesystem Unix sockets outside private runtime paths. Native read-only tools remain available. The sandbox itself is implemented with a read-only host mount, private writable paths, unshared user/PID/network/IPC/UTS/cgroup namespaces and fail-closed initialization, but it is not exposed through Plan mode until that hardening requirement is resolved.

### 6. Fullscreen TUI

Feels like a normal desktop GUI inside the terminal. Mouse support, keyboard navigation, scrollable panes, overlays, command palette/autocomplete, multiline input, input history, streamed Markdown and syntax highlighting. Status area shows model, mode, context and cost. Bubble Tea/Lip Gloss are suggested candidates, not finalized dependencies.

#### Recursive tiling

- Main chat is always bottom-left and at least tied for the largest pane.
- Start with a single chat pane. Each new tiled pane splits the largest existing pane into two equal halves along its longer dimension: if wider than tall, divide into left/right; if taller than wide, divide into top/bottom.
- Keep chat in the left or bottom child when it must split. For equal-area candidates prefer splitting non-chat panes to preserve chat space.
- Use a recursive binary space partitioning tree. Removing a pane allows its sibling to reclaim the space; maintain chat positioning/size invariants when recomputing layout.
- Compare rendered physical dimensions, accounting for terminal cell aspect ratio. Equal-area splits prefer ordinary tool panes, then subagent client panes, then chat.
- Subagent panes contain a complete nested FeatherAgent client, with their own chat and independent eight-pane total capacity (up to seven ordinary tool panes). No recursive subagents.
- Tool-specific renderers reuse common primitives; generic renderer for loaded integrations. Tool logic never renders directly.

#### Pane lifecycle

- Default maximum: eight capacity-counted panes per client, including permanent main chat and up to seven ordinary tool panes; configurable. Persistent todo pane remains excluded from ordinary pane capacity and lifecycle eviction.
- Default pane visibility timeout: 300 seconds, configured by runtime/user, never a model-provided tool argument. It begins when the pane becomes visible. Keep execution timeout separate.
- Two normal removal mechanisms: visibility timeout or FIFO overflow. Evict the oldest non-running eligible pane when adding would exceed capacity. Preserve outputs in session history.
- When all eligible slots are running, queue new pane requests. They become visible only when a slot is available, then start their own timer. Running panes should not be interrupted merely to evict them.
- Todo pane persists until all tasks are completed/cancelled; unfinished tasks remain visible if the agent stops early. No timeout or FIFO eviction.
- Clarification pane is protected while waiting, grabs focus, closes when answered.
- Ordinary tool panes do not steal keyboard focus while the user is typing. Completed subagent panes can be inspected after the runtime is disposed, subject to applicable pane lifecycle policy.

#### Interaction and cancellation

- Normal input + Enter: queue until the current task finishes; then send as an ordinary new user message.
- `/btw <prompt>`: independent, tool-free model request using a snapshot of the main agent's active context. Neither question nor answer enters the main context. Show the answer separately; count usage.
- `/steer <prompt>`: add a message to the next model round, without canceling the ongoing workflow.
- Double Esc: cancel current task, retain completed work and context, return to idle. Ctrl+C exits FeatherAgent.
- Cancellation must propagate to active model/foreground tool calls and unblock waiting UI interactions. Background service survival policy on exit remains to be finalized.

#### Slash commands

| Command | Function |
|---|---|
| `/help` | List commands |
| `/new` | Start a session |
| `/sessions` | Browse/resume sessions |
| `/model` | Model and reasoning effort |
| `/providers` | Manage providers |
| `/compact` | Force compaction |
| `/permissions` | Change mode |
| `/skills` | Manage skills |
| `/mcp` | Manage MCP integrations |
| `/btw` | Tool-free side question |
| `/steer` | Steer active workflow |
| `/usage` | Usage, cost and context analytics |
| `/settings` | Settings overlay |

Management commands open TUI overlays. Implemented today: `/help`, `/permissions`, `/btw`, `/steer`, `/compact`, `/usage`, `/skills`, `/cancel` and `/quit`; the remaining commands above are roadmap items. Installed skills can be invoked as slash commands (e.g. `/grilling`); built-in command names always win. No `/prompt` command; use the plain-text file directly.

### 7. Proposed system tool catalog

This is the proposed tool catalog, not the full current registry. Milestone 3 implements `terminal`, `process`, `read_file`, `edit_file` and `write_file`; live terminal execution is enabled in Manual, Auto and Bypass under Milestone 5 permissions, while each caller still controls the tool's `Enabled` field. Milestone 6 implements `session_search`. Milestone 7 implements `web_search`, `web_fetch`, `memory`, `skill`, `todo` and `ask_user`. Other tools and the interface behaviors below remain roadmap items.

#### 1. `terminal`

| Parameter | Type | Default |
|---|---|---|
| command | string | required |
| timeout | integer (seconds) | 120 |
| workdir | string | session working directory |
| pty | boolean | false |

Current behavior uses the configured shell, supports cancellation/timeouts, and returns output metadata. Calls require explicit `Enabled: true`; a positive `ServiceClassifier` result backgrounds commands over 600 seconds. Full output stays in a disk spool until manager cleanup; model-facing output is capped at 4 MiB. RTK compression and runtime permission checks are implemented. Plan mode currently denies all terminal commands at the permission layer pending Unix-socket sandbox hardening; the Bubblewrap backend is retained for future enablement. Native read-only tools remain available. The live TUI pane below remains planned.

**Pane:** Read-only terminal emulator, ANSI colors, live scrollable output, command and cwd, running/completed/failed status, duration/exit code, visibility expiration. No interactive typing into ordinary terminal pane; process input is handled separately.

#### 2. `process`

| Parameter | Type | Default |
|---|---|---|
| action | enum | required |
| process_id | string | required except list |
| data | string | optional |
| timeout | integer (seconds) | 120 |
| offset | integer | optional |
| limit | integer | 200 log lines |

Roadmap intent: the listed actions and ownership behavior. Milestone 3 implements all listed actions, unique ID prefixes, process-manager ownership, parent handoff and cleanup. Completed output remains available until the owning manager closes; cleanup removes its spool.

**Pane:** None.

#### 3. `read_file`

| Parameter | Type | Default |
|---|---|---|
| path | string | required |
| offset | integer | 1 |
| limit | integer | 500 lines |

Absolute/relative paths, line numbers, negative offsets for tail reads, total lines and file size, truncation and next_offset. Character/token caps apply to formatted output. Deduplicate unchanged identical regions only when the content remains in active context; warn on third consecutive identical read and block the fourth if still applicable. File changes invalidate stale dedup entries. `FileSystem.InvalidateReads` provides explicit context-generation invalidation and is called after successful automatic or manual compaction. Reject unsupported binaries, devices, FIFOs, sockets and unsafe special paths. Protect sensitive credentials/internal files; identify unresolved Git conflict markers. Vision-supported image input where available. Document extraction deferred.

**Pane:** Read-only code editor, language highlighting, line numbers, horizontal/vertical scrolling, requested section; image preview where terminal supports it.

#### 4. `edit_file`

| Parameter | Type | Default |
|---|---|---|
| path | string | required |
| old_string | string | required |
| new_string | string | required |
| replace_all | boolean | false |

Exact matching only initially. Reject absent/ambiguous matches unless replace_all permits multiple matches. Require relevant prior read, detect stale file state, lock per resolved path, write atomically, return actual absolute path and compact diff. After three failed matches, instruct rereading. Update/invalidate read tracking. No fuzzy matching or V4A patches initially.

**Pane:** Read-only unified Git-style diff, red removals, green additions, syntax highlighting, context lines, scrolling and approval controls when needed. Full diff in UI.

#### 5. `write_file`

| Parameter | Type | Default |
|---|---|---|
| path | string | required |
| content | string | required |

Create missing parents. For existing files require full-file knowledge and verify SHA-256 baseline; reject stale overwrites. Atomic writes, shared file locking, sensitive file protection, binary overwrite rejection, guard against accidentally copying read_file line-number prefixes. Successful own write establishes a current full-file baseline. Hint to use edit_file for small edits. Return success, resolved path, created/overwritten state and write statistics; do not echo supplied content.

**Pane:** Reuse unified diff renderer; new files show all additions, existing files show changes.

#### 6. `web_search`

| Parameter | Type | Default |
|---|---|---|
| query | string | required, non-empty |
| limit | integer | 5 |
| recency | integer (days) | unrestricted |

DDGS initial backend; provider abstraction. Return title, URL and short snippet. Deduplicate, cache and bound output. No auto-fetch or LLM summary. Recency must be honored when backend supports it; report lack of support rather than inventing filtering. Configurable providers via YAML.

**Pane:** Scrollable read-only Google-style results, query, titles, URLs, snippets and status; URLs open in user's browser.

#### 7. `web_fetch`

| Parameter | Type | Default |
|---|---|---|
| url | string | required |
| offset | integer | 1 |
| limit | integer | 500 lines |

One URL per call, clean Markdown reader content (headings, links, tables, code when extractable). Remove navigation/clutter, no LLM summarization, cache and paginate, bound output. Validate public HTTP(S) URLs, block private/internal network access including redirect destinations, avoid leaking URL credentials, replace inline base64 image payloads with safe text/placeholders, treat content as untrusted. DDGS extraction is a candidate; backend may need a dedicated extractor for Markdown fidelity.

**Pane:** Read-only browser reader mode, URL and rendered Markdown with scrolling.

#### 8. `todo`

| Parameter | Type | Default |
|---|---|---|
| todos | array of task objects | omitted = read |
| merge | boolean | false |

Task object: id, content, status (`pending`, `in_progress`, `completed`, `cancelled`). Omission reads current list; supplied array replaces it unless merge is true (update by ID). Return list, revision and status counts. Persist across compaction.

**Pane:** One persistent checklist per client, progress bar, task states and counts. Updates in place. No timeout, eviction or tool-pane quota usage. Closes when all tasks are completed/cancelled. Unfinished tasks stay visible on early stop.

#### 9. `ask_user`

Model-visible shape: list of 1–5 questions, each with question text, optional choices and optional recommendation. Exact field names to be finalized. Always support custom free text, even for multiple choice. Pause workflow, return answers, handle cancellation.

**Pane:** Focused question dialog inside a pane, questions shown sequentially, radio-style choices or text field, optional recommendation, waiting state. No expiration/eviction while awaiting input; closes on response.

#### 10. `memory`

| Parameter | Type | Default |
|---|---|---|
| action | enum: read, write, append | required |
| content | string | optional (required for mutations) |

Project memory only, `.featheragent/MEMORY.md`. Missing file reads as empty. Respect permissions, use shared safe file operations. No automatic prompt injection.

**Pane:** Read-only Markdown viewer for reads; unified diff for writes/append.

#### 11. `session_search`

| Parameter | Type | Default |
|---|---|---|
| query | string | required for search |
| scope | enum: current, project, global | project |
| limit | integer | 5 |
| session_id | string | optional |
| around_message_id | message identifier | optional |
| window | integer | 5 surrounding messages |

Keyword search JSONL session history, return excerpts, IDs, timestamps and message references. Support retrieving surrounding messages by reference without requiring a keyword. Bound outputs, include compacted history in current-session search, keep session access scoped to user-authorized records.

**Implemented:** `session_search` uses case-insensitive substring matching over local JSONL records, supports `current`, `project` and `global` scopes, clamps results to 20 and output to roughly 12,000 characters, and returns stable record IDs for `around_message_id` retrieval. Compacted replacement contexts are searched too. It is classified as a deterministic read-only tool in Plan/Auto and has no dedicated TUI pane. No embeddings, vector database or extra service is used.

**Pane:** None; subtle conversation indication sufficient.

#### 12. `skill`

| Parameter | Type | Default |
|---|---|---|
| action | enum: read, create, update, delete | required |
| name | string | required |
| content | string | optional |
| scope | enum: global, project | global |
| file | string | SKILL.md |

Standard Agent Skills format. Global skills in `~/.config/featheragent/skills/`, project skills in `.featheragent/skills/`. Include names/descriptions every request, read full instructions or reference files on demand. Validate frontmatter and file paths; support reference files and scripts without automatically executing them. Creation/update/deletion requires explicit user approval. Ship a bundled `featheragent` skill documenting functionality and configuration. Installed skills may be invoked by slash command.

**Pane:** None for reads; diff viewer and approval UI for persistent changes.

#### 13. `load_tool`

| Parameter | Type | Default |
|---|---|---|
| name | string | required |

Load a user integration (primarily MCP) lazily, exposing full schemas/instructions for subsequent model rounds of the current turn. Connections initialize on demand; duplicate loads do not duplicate schemas. Concise errors; permission checks apply to resulting tools.

**Pane:** None for loading. Executing loaded tools can open generic panes for arguments/progress/results; custom renderers deferred.

#### 14. `delegate`

| Parameter | Type | Default |
|---|---|---|
| agent | string | required configured profile name |
| task | string | required |
| context | string | optional |

Spawn asynchronous independent agent with fresh context, configured model/effort, inherited working directory and applicable permissions, selected tools/skills. Parent can keep working and cancel subagent. Bidirectional messaging; concise final report delivered automatically. Flat hierarchy: no delegation by subagents. Disposable: no resume; retain results/history for inspection, release runtime resources. Parallel subagents allowed, with configurable resource/concurrency limits. Return a unique subagent identifier so the parent can address it.

**Pane:** Nested FeatherAgent client within a tiled pane, independent chat and eight-pane total capacity (up to seven ordinary tool panes), own live output and usage. Completed runtime disposed, pane available for inspection until lifecycle removal.

#### 15. `message_agent`

| Parameter | Type | Default |
|---|---|---|
| recipient | string | required |
| message | string | required |

Parent sends to running subagents; subagents send to parent only. Queue message for recipient's next model round without interrupting current tools. Progress, clarification and discoveries can be communicated during execution. Do not inject entire subagent transcripts into parent context. Automatic completion report is separate.

**Pane:** None; show messages in agent chats with clear sender labels.

### 8. Development milestones

| # | Deliverable | Minimum acceptance checkpoint |
|---|---|---|
| 1 | Core loop + provider interface | Mock provider exercises streaming, multi-call sequential execution and cancellation; minimal runnable client. |
| 2 | YAML config + JSONL sessions | Load config; append and replay session; resume restores cwd. |
| 3 | Terminal and file tools | Correct output, read/write/edit, pagination, staleness, locking and cancellation tests. |
| 4 | Fullscreen TUI + recursive layout | Dynamic pane creation, resizing, FIFO/timeouts, queueing, renderer reuse and simulated nested panes. |
| 5 | Permissions + RTK fork | Mode enforcement; authorized raw/compressed output separation; compression tests and safe failure paths. |
| 6 | Context management + usage (complete) | Reactive/manual compaction, history retrieval, token fallback, cache-aware behavior, usage totals, budgets and recovery. |
| 7 | Web, memory, skills + remaining local interactions | DDGS bridge, reader extraction, memory/skill persistence, todo and clarification workflows. |
| 8 | Subagents + messaging | Profile selection, parallel workers, nested clients, independent session/subagent todo state, steering, disposal, service ownership and final reports. |
| 9 | MCP + lazy loading | Integrations discoverable, schemas loaded once per turn, permissions preserved, generic panes. |
| 10 | Installation, release tests, optimization | Setup wizard, end-to-end smoke tests, measured token optimization, personal deployment; public polish when ready. |

These checkpoints are proposed testable deliverables. Build and test incrementally. Early milestones use controlled local testing; tool execution must have appropriate protections before general use even though the full permissions subsystem is milestone 5.

#### Testing

Use Go's standard test framework. Unit tests for tools, config, usage and permissions; integration tests for model loop, persistence and compaction; deterministic mock provider to avoid spending API credits; TUI layout tests for split, resize, nested layout, eviction and timers; manual live-provider coding tasks when necessary. Each milestone must pass its tests before moving on. External dependencies should have controlled test fixtures where practical.

### 9. Remaining implementation details (not yet decided)

Resolve these details as the relevant milestones are implemented.

- Exact Go TUI dependencies, module paths, event/control schemas, configuration keys and defaults not explicitly agreed, storage paths for logs/usage, and prompt filename.
- Exact layout tie-breaks, resize/reflow behavior and handling narrow nested panes. Equal splits naturally make chat tied for largest at times; enforce bottom-left placement when rebuilding after eviction. Determine if special clarification panes count against the normal capacity and how to handle capacity when waiting for user input.
- Running-pane expiration semantics: the timer starts on visibility and running panes are protected from FIFO eviction; whether a running pane is protected against timeout eviction is still open. No model pane_timeout argument (later decision supersedes early suggestion).
- Raw output capture before RTK filtering, RTK fork scope/build strategy and retrieval references; inspect the upstream implementation during integration.
- DDGS bridge protocol and lifecycle, extraction fidelity, supported recency filters, request caching policy and URL safety implementation.
- Sensitive data redaction, file concurrency guarantees against external edits and safe command/process cancellation. Plan-mode terminal execution remains disabled until Bubblewrap can isolate filesystem Unix sockets outside private runtime paths; the read-only host mount intentionally permits inspection. Runtime guarantees should not depend on a model's judgment alone.
- Process lifetimes on session exit/resume, exact service timeout semantics, and duplicate completion event handling. Decide whether any explicit service override is needed later; not part of the current terminal schema.
- Subagent cancellation is per-worker (`/cancel` in a nested client or `process`/manager cancellation), completed panes remain inspectable until ordinary pane expiry, and late reports enter the parent mailbox at the next model round. The default concurrency is 2 (maximum 32); there is no automatic waiting strategy and workspaces are not removed, because workers only use the shared project directory.
- Skill name collisions, exact ask_user schema, session search matching semantics, token/cost reporting details and model-specific API support.
- No code has been implemented or tested as part of this design document. Upstream repository references and supplied snippets informed design discussions; this is not a dependency audit or a guarantee of current upstream APIs.

### 10. Design references

These are references discussed during planning, not mandatory dependencies other than the selected RTK fork and DDGS backend. Upstream behavior must be checked when implementing relevant milestones.

- RTK: https://github.com/rtk-ai/rtk
- Grilling skill: https://github.com/mattpocock/skills/blob/main/skills/productivity/grilling/SKILL.md
- Hermes SOUL: https://hermes-agent.nousresearch.com/docs/guides/use-soul-with-hermes
- Hermes skills: https://hermes-agent.nousresearch.com/docs/user-guide/features/skills
- Hermes self-knowledge skill: https://hermes-agent.nousresearch.com/docs/user-guide/skills/bundled/autonomous-ai-agents/autonomous-ai-agents-hermes-agent
- Hermes tool implementations consulted during design: terminal, process, file read/edit/write, web search/extraction, todo, clarify, memory, session search. Use as design references; do not assume Python implementation details transfer directly to Go.
