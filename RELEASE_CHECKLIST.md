# FeatherAgent 0.1.0 Pre-alpha Release Checklist

This checklist records the readiness work for the first public release. Items below are what has been verified locally; Extended verification is deferred beyond the initial pre-alpha release.

## Repository state
- Branch: `milestone-10b-overnight`
- Ancestor of published releases: `origin/main` head is `fe29c33` (Milestone 10A)
- Release source: final verified v0.1.0 source tree.
- Local verification script: `GIT_PAGER=cat bash verify.sh`

## 1. Release readiness audit
- [x] `go vet ./...` clean
- [x] `go build ./...` clean
- [x] `go test ./...` passes
- [x] `go test -race ./...` passes
- [x] `git diff --check` clean
- [x] Reviewed error paths for process/web/tool shutdown: `internal/tools/terminal.go`, `internal/web/web.go`, `internal/tools/sandbox.go`
- [x] Reviewed resource cleanup: output spools, process entries, nested clients / pane cleanup, provider stream close
- [x] No hardcoded development paths found in main sources (checked `cmd` and `internal`)
- [x] No persistent credential/secret files committed (checked `.gitignore` and repo tree)
- [x] No debug-only code paths consumed at runtime (checked for pprof import, GODEBUG usage, debug logging imports)
- [x] `localhost` references are security checks, not dev wiring (`internal/web/fetch.go`)
- [x] Sensitive file protection enforced in filesystem tool (`internal/tools/filesystem.go`)
- [x] Cryptography / external deps: no new crypto or network dependency added in this branch

## 2. Installation and distribution
- [x] Distribution archive rebuilt from current source: `dist/featheragent-arch-x86_64.tar.gz`
- [x] SHA-256 file regenerated and verified against the rebuilt archive
- [x] Archive contents: `featheragent/` tree including `bin/featheragent`, `bin/feather-rtk`, `install.sh`, `INSTALL.md`, `LICENSE`, `README.md`, `LICENSE-rtk`, `rtk-ATTRIBUTION.md`, `share/ddgs/`
- [x] Bundled RTK present and executable in archive: `feather-rtk 0.1.0`
- [x] Bundled DDGS environment present in archive: `share/ddgs/`
- [x] Executable permissions preserved through archive extraction
- [x] `install.sh` runs from the extracted archive and installs to an isolated prefix controlled by `HOME`, `XDG_CONFIG_HOME`/`XDG_DATA_HOME` and `FEATHERAGENT_PREFIX`
- [x] Installed launcher resolves bundled RTK and DDGS from its own install tree
- [x] Installed standalone binary is a runnable ELF x86-64 binary and responds to `--help`
- [x] Re-running `install.sh` preserves existing `config.yaml`, `credentials.sh` and payload files in the isolated prefix
- [x] Re-running `install.sh` preserves installed payload files byte-for-byte, except regenerated Python bytecode files
- [x] Verified reinstall preservation of runtime configuration, credentials, sessions, usage history and project memory.
- [x] Reinstall tests were re-run inside isolated `HOME`/`XDG`/prefix directories; the previous isolated-test note was corrected because earlier runs did not set `FEATHERAGENT_PREFIX` and therefore modified the real `~/.local` installation
- [x] Mac/PC packages are explicitly out of scope for this release

## 3. Documentation
- [x] README covers installation, provider configuration, tools, keyboard shortcuts, troubleshooting and limitations
- [x] README states supported platform: Arch Linux x86-64, pre-alpha status
- [x] README includes measured token benchmark summary and references `TOKEN_BENCHMARK.md`
- [x] TUI benchmark report exists: `TUI_BENCHMARK.md`
- [x] Token benchmark report exists: `TOKEN_BENCHMARK.md`
- [x] ROADMAP.md updated with 10D status and 10E release-verification tracking
- [x] Bundled skill docs reviewed and in place; SKILL.md references TUI performance work

## 4. Repository hygiene
- [x] Generated artifacts and credential files are excluded; untracked project state is excluded from the release commit
- [x] No existing untracked files deleted
- [x] License present: `LICENSE` (GPLv3), `LICENSE-rtk`, `rtk-ATTRIBUTION.md`
- [x] Third-party attribution for RTK present in the distribution payload

## 5. 10D measurements from the user’s machine

Documented in `TUI_BENCHMARK.md` as short-duration observations, not proof of long-term memory stability. Recorded on 2026-12-09:

- Host: 13th Gen Intel(R) Core(TM) i3-1315U, linux/amd64
- Approximately 40.2 MiB RSS while the TUI was idle in the working tree
- Approximately 0.9% average utilization of one logical CPU over a ten-second measurement window
- RSS increased by only about 4 KiB during that measurement window

These numbers are brief snapshots from one idle run. They are a real-machine reference point; they are not a long-running stability measurement and should not be read as evidence that memory or CPU behavior stays flat over hours or days.

## 6. Verification
- [x] Full offline verification suite passed: `GIT_PAGER=cat bash verify.sh`
- [x] `go test -race ./...` passed repeatedly
- [x] Targeted TUI regressions passed: adaptive capacity, resize queue/admission, chat-size invariant, render-cache invalidation, viewport equivalence, long-chat streaming/resize/selection stress, idle-tick interval, repeated resize state preservation

## Deferred verification and publication steps
- Extended real-provider tests: exposed reasoning, retries/rate limits and cost reporting
- Live terminal escape-sequence behavior: modifyOtherKeys/CSI-u, paste handling, Ctrl+Shift+C vs Alt+C fallback, alt-screen behavior, mouse edge auto-scroll
- Live HTTP MCP endpoints and additional real stdio MCP process/authorization edge cases
- Live web search/fetch: redirects, scheme-less destinations, SSRF/trust boundaries and network-failure behavior
- Cancellation and mid-stream disconnects against a real provider with realistic latency
- Subagent orchestration with live models, nested steering and process handoff
- Long-session automatic compaction against a real model and large contexts
- Installed-distribution upgrade paths and setup-wizard restart/permission edge cases in additional real shells
- Platform-specific behavior on macOS and Windows
- Changelog file and release tag/sign/notes workflow for the actual publish step
- Final reviewer confirmation that release notes, install diagnostics and supported-platform wording are ready

## Notes
- This repository is public, so no access check is required for publication. The remaining pending items are behavioral verification against live providers and platforms, not repository visibility.
- Offline verification required no API credits. Live benchmarks and smoke tests used the configured provider.
- Do not commit, push, publish a release, modify credentials, or change personal configuration during remaining verification unless explicitly asked.

## Final pre-alpha verification — 2026-12-10

- [x] Full offline verification suite passed after final code changes.
- [x] Live token benchmarks against Codex and Hermes.
- [x] Interactive idle RAM measurements.
- [x] Benchmark results and limitations documented in LIVE_BENCHMARK.md.
- [x] Isolated distribution installation and reinstall preservation.
- [x] Live model streaming, terminal and file operations.
- [x] Live web search and page extraction.
- [x] Failed-command output recovery with shorter process IDs.
- [x] Random ownership identifiers and existing permission checks retained.
- [x] Race-enabled tests passed.

Extended live MCP, subagent, compaction, cancellation and
cross-platform verification remain pending for future releases.
The supported release target remains Arch Linux x86-64.

Live benchmarks are preliminary and were collected across
pre-release builds, rather than exclusively from the final archive.


## v0.3.0 cross-platform beta qualification (automated complete; manual pending)

- [x] Native CI run [#48954050997](https://github.com/ZianConradie/FeatherAgent/actions/runs/48954050997) passed Linux AMD64, Windows AMD64, macOS AMD64 and macOS ARM64, including full Go tests and native package verification.
- [x] Focused race tests passed for tools, agent, TUI, RTK, web, config and usage packages.
- [x] Reviewed credential protection, process cancellation/cleanup, Linux regression gate, archive/install/upgrade behavior, dependency scope and token-optimization preservation; no confirmed release-blocking production fix identified.
- [x] Beta instructions/template and draft v0.3.0 notes added; links point to temporary CI artifacts only.
- [ ] Manual Windows interactive beta testing and user feedback.
- [ ] Manual macOS testing unavailable; keep macOS support experimental and do not claim manual qualification.
- [ ] Before actual publication, rerun/confirm latest CI, review beta feedback and create release assets only with explicit release authorization. No tag, merge or publication is part of this qualification.
