# Cross-platform compatibility tracker

## Current status — v0.9.1

Windows Computer Use manual acceptance passed for text replacement, multiline input, screenshot interpretation, overlay transparency, emergency Stop, cleanup and GUI responsiveness. Stop remains latched until gateway restart. Active-typing cancellation and additional DPI configurations remain unverified. See [v0.9.1 qualification](RELEASE_QUALIFICATION_V0.9.1.md).

## Previous status — v0.9.0

- **Linux AMD64 — supported.** Native automated qualification includes Linux package installation, upgrade and X11 fixture checks. GNOME Wayland portal capture, authorized input, persistent authorization across Gateway restart and the system-wide indicator were exercised on a controlled Arch Linux fixture. A live GUI Send check after the latest fix remains unverified.
- **Windows AMD64 — supported.** Native tests and packaging checks pass. Computer Use uses native Windows APIs, but interactive Computer Use acceptance has not been completed on Windows 11. The installer requires a process-scoped `RemoteSigned` execution policy (or an approved equivalent).
- **macOS AMD64 and ARM64 — experimental.** Native compilation and automated tests pass. Interactive Computer Use acceptance remains unverified, and the macOS app packages are unsigned. Screen Recording and Accessibility permissions may be required.
- **v0.9.0** adds the native `computer_use` tool, multimodal screenshot delivery, authorization-aware Wayland portal sessions, optional GNOME activity indicator and first-message initialization in fresh GUI workspaces.
- **v0.7.1** fixes Issue #7 by making MCP integration discovery lazy on demand through `load_tool`, removing automatic MCP index injection from ordinary system prompts, filtering disabled integrations, and protecting against concurrent loading and disable-during-load races. v0.7.2 also includes Issue #8 tool pane lifecycle fixes across the terminal and desktop.
- **v0.7.0** embeds FeatherBrowser v0.1.0 (`internal/featherbrowser/`, upstream commit `9ec6349`) as the runtime web backend with seven web tools; no separate FeatherBrowser installation or Python is required. See [docs/featherbrowser-integration.md](docs/featherbrowser-integration.md).
- Computer Use qualification and remaining limitations are in [RELEASE_QUALIFICATION_V0.9.0.md](RELEASE_QUALIFICATION_V0.9.0.md) and [COMPUTER_USE.md](COMPUTER_USE.md). Historical release status remains in the earlier qualification documents and changelog.

---

**Target release (historical milestone record):** FeatherAgent v0.3.0 (no version change in this work)

**Targets:** Linux AMD64 (regression baseline), Windows AMD64, macOS AMD64, macOS ARM64.

This document tracks the six planned milestones. Implementation proceeds independently of temporarily blocked native verification; targeted milestone tests and the full suite both remain enabled. Platform-specific limitations below are recorded, not claimed as fixed.

## GitHub-hosted runner availability

The CI workflow uses native runners rather than cross-compiling on one host:

| Target | Runner label | Expected native Go target | Availability notes |
|---|---|---|---|
| Linux AMD64 | `ubuntu-24.04` | `linux/amd64` | Standard GitHub-hosted image. |
| Windows AMD64 | `windows-2025` | `windows/amd64` | Windows Server 2025 hosted image. |
| macOS AMD64 | `macos-15-intel` | `darwin/amd64` | Dedicated Intel macOS 15 label; announced as available through August 2027. |
| macOS ARM64 | `macos-15` | `darwin/arm64` | Native Apple Silicon image; workflow verifies actual Go OS/architecture before tests. |

Runner availability is controlled by GitHub and account/repository eligibility. The workflow fails explicitly if a runner's actual `go env GOOS` or `GOARCH` differs from the target, rather than silently testing under emulation. Runner labels and availability were checked against GitHub-hosted runner documentation and the runner-images notice for macOS Intel (`macos-15-intel`).

## Latest native CI — Milestone 3 remains in progress

Latest native run [#48753710268](https://github.com/ZianConradie/FeatherAgent/actions/runs/48753710268), commit `f13ce10`; preceding run [#48747939465](https://github.com/ZianConradie/FeatherAgent/actions/runs/48747939465), commit `7ccea31`: Linux AMD64 passed. Windows AMD64, macOS AMD64, and macOS ARM64 failed. Windows credential setup/loading checks passed. The bundled-skill lookup and Windows Unix-mode assertion were Milestone 2 issues and are fixed in commit `f13ce10` and passed in the latest run: Windows bundled skill lookup now succeeds and memory storage no longer asserts Unix mode semantics there. Other failures are assigned below: shell/executable fixtures to Milestone 3; terminal/process cancellation lifecycle tests to Milestone 4; RTK helper fixtures to Milestone 5. macOS path-alias failures are resolved. Keep all tests enabled. Milestone 2 is complete; Milestone 3 remains in progress pending native validation.

Earlier run [#48745171639](https://github.com/ZianConradie/FeatherAgent/actions/runs/48745171639) exposed macOS `/var`/`/private/var` aliases and Windows inherited credential ACL rejection. Commits `bbf406c`, `4e5ca73`, and `7ccea31` added protected owner/SYSTEM/Administrators Windows credential ACL creation and validation, canonical path handling, and fixture adjustments. Later native runs confirmed Windows credential checks pass and macOS path equality failures disappeared. Preserve the protected DACL policy; do not weaken credential security to silence tests.

Milestone 2 is marked complete based on native verification of its specific requirements in run #48753710268. Failures assigned to Milestones 3–5 remain enabled and do not negate the completed Milestone 2 criteria.

## Native failure milestone assignments

| Test/failure | Platform | Milestone | Reason |
|---|---|---|---|
| `TestDistributionLauncherDoesNotSourceCredentials` (tries executing a Unix fixture) | Windows | 3 | Shell/launcher executable fixture; keep test enabled and provide native fixture. |
| `TestTerminalRepeatedAfterSourceChangesSucceeds`, `TestTerminalIdenticalCallWithoutProgressStops` | Windows | 4 | Terminal lifecycle and completion. |
| `TestForegroundCancellationStopsChildProcess`, `TestForegroundTimeoutStopsChildProcess` | macOS AMD64/ARM64 | 4 | Process cancellation/descendant lifecycle. |
| `TestCompressAppliesCommandFilter`, `TestCompressUnavailableAndTimeout` | Windows | 5 | RTK helper executable integration. |
| `TestSkillsValidateMutationsAndBundledReadOnly` (bundled skill not found) | Windows | 2 | Embed FS path separator bug; fixed in current changes with slash-separated `io/fs` paths. |
| `TestMemoryReadsMissingFileAsEmptyAndRoundTripsWrites` (Unix permission bits asserted) | Windows | 2 | Invalid Windows ACL inference from `FileMode.Perm`; assertion now applies only on Unix, storage round-trip remains active. |
| `TestMockCLIListAndResume` path-text mismatch | Windows | 2 | OS-specific path display assertion; compare stable path component. |
| Credential ACL / macOS canonical path checks | Windows/macOS | 2 | Passed in run #48747939465. |
| `TestProcessDocumentedActionsAndHandoff`, `TestTerminalKeepsCompleteOutputBeyondModelLimit` (shell startup) | Windows | 3 | Shell invocation and Unix command fixtures. |
| `TestProcessManagerCleanupStopsProcessesAndRemovesSpools` | Windows | 4 | Process/terminal lifecycle cleanup. |
| `TestTerminalRTKCompressionKeepsFullOutput`, `TestTerminalRTKReportsTokenSavings` | Windows | 5 | RTK terminal integration fixtures. |
| `TestProcessDocumentedActionsAndHandoff`, `TestTerminalKeepsCompleteOutputBeyondModelLimit` (shell startup) | Windows | 3 | Shell invocation and Unix command fixtures. |
| `TestProcessManagerCleanupStopsProcessesAndRemovesSpools` | Windows | 4 | Process/terminal lifecycle cleanup. |
| `TestTerminalRTKCompressionKeepsFullOutput`, `TestTerminalRTKReportsTokenSavings` | Windows | 5 | RTK terminal integration fixtures. |
| Remaining POSIX tool/shell fixtures, where failure is shell startup/command semantics | Windows | 3 | Shell execution portability; keep enabled with native equivalents. |
| PTY/terminal process cleanup and cancellation | macOS/Windows | 4 | Terminal lifecycle/process tree behavior. |

No tests are skipped. Native failures assigned to later milestones do not block Milestone 2 completion once Milestone 2-specific requirements pass on all four native targets.

## CI results — Milestone 1

Workflow: `.github/workflows/cross-platform.yml`. It runs `go test -count=1 ./...` natively on all four targets for pushes, pull requests, and manual dispatch. Initial run [#48738277637](https://github.com/ZianConradie/FeatherAgent/actions/runs/48738277637) used commit `5a4884b`; documentation-update rerun [#48739355200](https://github.com/ZianConradie/FeatherAgent/actions/runs/48739355200) used `2633cb2`. Both runs failed overall: Linux AMD64 passed; Windows AMD64, macOS AMD64, and macOS ARM64 failed tests. All runner architecture checks passed. The second run confirms failures persist after documentation-only changes. Initial job times: Linux 58s, Windows 1m27s, macOS AMD64 3m8s, macOS ARM64 1m3s. Findings are grouped below by root cause.

Local host: Linux AMD64, Go `go1.27.4-X:nodwarf5`.

| Target | `GOOS=… GOARCH=… go build ./...` | Cross-target test compilation | Native runtime tests |
|---|---|---|---|
| Linux AMD64 | Passed | Covered by Linux test run | Local `./verify.sh` and native CI passed. |
| Windows AMD64 | Passed | `GOOS=windows GOARCH=amd64 go test -exec=true ./...` compiled test packages only. | Native CI failed; findings above. |
| macOS AMD64 | Passed | `GOOS=darwin GOARCH=amd64 go test -exec=true ./...` compiled test packages only. | Native CI failed; findings above. |
| macOS ARM64 | Passed | `GOOS=darwin GOARCH=arm64 go test -exec=true ./...` compiled test packages only. | Native CI failed; findings above. |

**Cross-compilation interpretation:** `go build ./...` passed for all four target tuples. An initial plain `GOOS=windows GOARCH=amd64 go test ./...` compiled tests but then failed trying to execute Windows `.exe` test binaries on Linux (`exec format error`). Likewise `GOOS=darwin GOARCH=arm64 go test -run '^$' ./...` failed at runtime with `exec format error`. These are host execution limitations, not compile failures. The later `-exec=true` invocations compile test binaries and use a no-op executor; their `ok` lines do not mean tests ran. No emulator was used.

### Windows AMD64 native failures

The full native Windows job failed; the findings below are grouped by evidence/root cause, not dismissed:

**Application compatibility issues:**
- `internal/tools/process_command.go` selects `/bin/sh` and passes `-lc`. Failures across `internal/tools/terminal_test.go`, `process_lifecycle_test.go`, `rtk_terminal_test.go`, `sandbox_test.go`, and agent/tool integration tests repeatedly report `exec: "/bin/sh": executable file not found in %PATH%`. Some commands are also Unix-specific, but production shell selection itself is incompatible.
- `internal/config/credentials.go` rejects Windows credentials with mode `0666` and `chmod 600` guidance. Unix mode-bit reasoning is not a Windows ACL check; implement a Windows-appropriate privacy policy.
- Directory `File.Sync` calls fail with `Access is denied` in filesystem, memory and todo tests (`internal/tools/filesystem_test.go`, `memory_test.go`, `todo_test.go`, `internal/subagents/subagents_test.go`, and TUI todo tests). Directory fsync is unsupported on Windows; make directory sync platform-aware without suppressing file-sync errors.
- `TestSessionSwitchingAllowedWhenIdle` cannot remove a temp directory because files remain open. This may reflect resource/process cleanup, potentially downstream of shell launch failures; retest after process behavior is corrected.
- RTK tests cannot launch fixtures because they create `feather-rtk` rather than Windows `feather-rtk.exe`. Production helper resolution/packaging must support Windows naming; tests also need target-native fixtures.
- Web trust tests assume Unix world-writable mode bits and do not validate Windows ACL security. Implement and test target-appropriate trust behavior.

**Platform-specific test assumptions:**
- `cmd/featheragent/launcher_test.go:TestDistributionLauncherDoesNotSourceCredentials` runs a Unix shell stub named `featheragent`; Windows cannot execute it. Add a Windows launcher equivalent while retaining Unix execution coverage.
- `cmd/featheragent/setup_test.go` assumes XDG paths and invokes Bash to source `credentials.sh`; native Windows uses a different config directory and does not provide Bash. Test against the OS user-config root and validate quoting with supported shell-specific tests or direct format assertions.
- Tool tests embed Unix commands (`sh`, `sleep`, `cat`, `head`, `tr`, `/dev/zero`, background `&`, `true`). Replace with portable helpers or PowerShell equivalents; do not skip behavior.
- `internal/web/ddgs_test.go` compares raw temp path strings: actual path used `C:\\Users\\runneradmin\\...`, expected used `C:\\Users\\RUNNER~1\\...`. Compare canonical/volume-aware paths.
- Agent tests in `internal/agent/reread_test.go` and `internal/tools/runtime_integration_test.go` depend on terminal completion and appear downstream of `/bin/sh` startup failure; rerun after portable terminal tests are in place.
- `TestProviderMenuPreventsRemovingReferencedProvider` displays `provider "mockprovider" is inherited from global configuration and cannot be removed`, apparently the intended result. Verify/correct its test assertion if confirmed.

### macOS AMD64 and ARM64 native failures

Both architectures failed with substantially identical output.

**Application compatibility issue:**
- `internal/tools/process_command_other.go:killProcess` kills only the direct shell. `TestForegroundCancellationStopsChildProcess` and `TestForegroundTimeoutStopsChildProcess` fail on both runners: descendants survive and create marker files. Implement process-group termination on macOS and retain these behavioral assertions.

**Platform-specific test assumptions (correct and rerun):**
- Setup/config tests set `XDG_CONFIG_HOME`, but macOS `os.UserConfigDir` uses native Application Support conventions. Tests inspect a different directory from the application. Isolate the native config root or inject it; do not write into runner user config.
- `cmd/featheragent/setup_test.go:TestSetupWizardQuotesCredentialSpecialCharacters` invokes Bash and reports an empty sourced value. Use a deliberately selected compatible shell and verify credential output; this alone does not demonstrate application failure.
- `internal/web/ddgs_test.go` raw path equality fails because macOS resolves `/var/...` as `/private/var/...`; normalize paths or compare filesystem identity. Distribution layout discovery shows the same alias mismatch.
- `TestDemoRoutesToSafeTUIAndRejectsConflicts` and `TestMockCLIListAndResume` fail launch/path assertions; resume reports `/private/var/...` where expected is `/var/...`. Investigate path normalization and fixture setup before attributing to production behavior.
- Config merge/credential/context/prompt/provider/MCP failures share native config-dir setup mismatch and must be rerun with isolated native paths.
- `TestProviderMenuPreventsRemovingReferencedProvider` displays the inherited-provider denial message while failing its assertion; verify expected test state/message.

No tests were skipped to obtain a green result. Keep full native runs in CI and preserve equivalent behavior coverage when changing test helpers.

### Known platform limitations / failures to resolve

- `internal/tools/pty_linux.go` implements PTYs with Linux `/dev/ptmx`, `/dev/pts` and ioctl calls. `internal/tools/pty_other.go` explicitly reports PTYs are Linux-only. Native Windows interactive PTY is a required later deliverable; macOS PTY support is also outstanding.
- `internal/tools/process_command_linux.go` terminates a Linux process group. `internal/tools/process_command_other.go` kills only the direct child, risking orphaned child processes on macOS and Windows.
- `internal/tools/process_command.go` selects `$SHELL` or `/bin/sh` and passes `-lc`, which is not the native Windows PowerShell invocation model.
- `cmd/featheragent/setup_test.go` invokes Bash to validate the shell credential file; test portability on Windows is outstanding and should be fixed without dropping credential quoting coverage.
- `internal/tools/process_lifecycle_test.go` assumes Unix shells, Unix commands and `/dev/zero`; those behavioral tests need portable test helpers or equivalent OS-specific tests, not blanket skipping.
- `internal/config/credentials.go` uses Unix mode bits and `chmod 600` guidance. Windows credential privacy/ACL behavior remains to be designed and tested.
- `integrations/ddgs/.venv` and its native extensions are host-specific; it cannot be treated as a cross-platform bundled environment.
- `setup.sh`, `pack-dist.sh`, and the generated `dist/featheragent/install.sh` are shell/Arch Linux-specific. Windows and macOS release packaging is not part of Milestone 1.
- RTK is currently built/package-checked as a Linux helper. **Requirement for the eventual implementation:** RTK must be supported on all four target tuples, while retaining the current Linux behavior.
- Linux Bubblewrap sandbox support remains Linux-specific and must retain its current policy/behavior; it is not a substitute for cross-platform sandboxing.

## Six-milestone plan

### 1. Platform baseline and CI — in progress

- [x] Add native GitHub Actions jobs for Linux AMD64, Windows AMD64, macOS AMD64, and macOS ARM64.
- [x] Assert actual native runner `GOOS`/`GOARCH`.
- [x] Cross-build application packages locally for all four tuples.
- [x] Compile test packages locally for Windows and both macOS targets without claiming runtime execution.
- [x] Run Linux verification: local `./verify.sh` and native Linux job passed.
- [x] Trigger and inspect native workflow run #48738277637; document failures above.
- [ ] Resolve remaining failures assigned to later milestones; keep tests enabled.

### 2. Paths, configuration, storage, and permissions — complete

- [x] Add a native-user-config-root override for isolated tests while preserving `os.UserConfigDir()` defaults and project-local `.featheragent`.
- [x] Introduce Unix mode validation and protected Windows ACL creation/validation; credential checks passed in native run #48747939465.
- [x] Make directory sync unsupported on Windows only; file sync errors remain meaningful.
- [x] Reject tool filesystem absolute paths and paths escaping the work root through traversal or symlinks.
- [x] Correct and natively verify Windows credential ACL privacy (native credential tests passed).
- [x] Fix bundled-skill embed path resolution using slash-separated `io/fs` paths.
- [x] Keep storage behavior tested on Windows while limiting Unix permission-bit assertions to Unix.
- [x] Classify remaining shell/terminal/RTK native failures to Milestones 3/4/5 without disabling tests.
- [x] Native run #48753710268 verified Milestone 2-specific checks on all targets: Linux passed; Windows skills and storage tests passed; macOS config/skills/storage passed, with only M4 cancellation tests failing. Credential ACL checks passed in #48747939465 and remained passing.

Local Linux `go test ./... -count=1` and `./verify.sh` passed. Native run #48753710268 passed Linux and showed Milestone 2-specific checks passing on Windows and both macOS targets. Remaining failures are classified to later milestones above. Cross-target compilation is not runtime verification.

### 3. Shell and process execution — complete

- [x] Native shell discovery and argument construction (PowerShell on Windows); preserve Unix behavior.
- [x] Explicit `FEATHERAGENT_SHELL` override; Windows defaults prefer PowerShell 7 then Windows PowerShell, Unix honors `SHELL` then `/bin/sh`.
- [x] Preserve MCP stdio as direct executable plus arguments, never implicit shell parsing.
- [x] Native system prompt reports OS, chosen shell/syntax, cwd, and exit behavior.
- [x] Targeted shell CI passed on Linux AMD64, Windows AMD64, macOS AMD64, and macOS ARM64 in run [#48810697396](https://github.com/ZianConradie/FeatherAgent/actions/runs/48810697396). The full suite remains enabled and fails on deferred M4 cancellation tests (macOS), Windows RTK/TUI tests, and other tracked issues; these do not invalidate the specific targeted M3 result.

Native shell integration checks cover shell selection and PowerShell command behavior including pipelines, spaces, environment/cwd, stdout/stderr, and exit status. Shell/executable fixtures remain enabled. M4 owns descendant cancellation and interactive PTY; M5 owns RTK portability.

### 4. Native interactive terminals — complete (automated qualification)

- [x] macOS native PTY setup and process-group termination code is present. Full native macOS AMD64 and ARM64 suites passed in [#48869830528](https://github.com/ZianConradie/FeatherAgent/actions/runs/48869830528) and [#48873721598](https://github.com/ZianConradie/FeatherAgent/actions/runs/48873721598).
- [x] Windows ConPTY is integrated into foreground PTY terminal execution. Native Windows tests cover startup/completion, ASCII and UTF-8 interactive input/output, resize, numeric exit status, cancellation/repeated cleanup, context cancellation, plus ordinary non-PTY execution. All native ConPTY and lifecycle targeted steps passed in #48873721598.
- [x] The M4 process lifecycle step runs `TestControlLoopRejectsBusyAndCancels`, foreground cancellation/timeout, and idle session switching where applicable. Linux AMD64, Windows AMD64, macOS AMD64, and macOS ARM64 targeted lifecycle steps passed in #48873721598.
- [x] Investigated the Linux `TestControlLoopRejectsBusyAndCancels` failure. The cancellation terminal event could be lost when the event buffer was full while its consumer concurrently consumed; delivery is now preserved. Verified 500 race-enabled repetitions locally and native lifecycle tests pass.
- [x] Investigated Windows `TestSessionSwitchingAllowedWhenIdle`. Its test changed process-wide cwd without restoring it; on Windows, TempDir cleanup could then fail trying to remove the current directory. Added scoped `t.Chdir` restoration, verified 100 race-enabled repetitions locally, and observed native targeted test success. This was a test cleanup issue, not an application session-switching regression.
- [x] Windows complete-suite failures are limited to missing `feather-rtk` fixture executables and are deferred to Milestone 5, not treated as M4 blockers. In #48873721598, the full suites passed on Linux and both macOS architectures; native targeted Windows ConPTY and M4 lifecycle steps passed.

Manual interactive smoke testing (Windows and both macOS architectures, including real terminal resize/process-tree cancellation and ConPTY availability/minimum OS behavior) belongs to Milestone 6 and is not a gate for M4 automated completion.

### 5. Helpers, dependencies, and packaging — in progress (5.1 RTK complete locally)

**5.1 Cross-platform RTK support:** Implemented locally, awaiting native CI. RTK lookup now uses Go executable resolution (including Windows `PATHEXT`) for PATH names and configured paths, and chooses the `.exe` development artifact on Windows. Native CI builds the Rust companion from its locked manifest on Linux AMD64, Windows AMD64 and both macOS architectures, checks the expected artifact, exercises its `pipe` interface, and runs RTK compression fixtures. Existing compression/fallback and token-saving behavior remains covered. Fixtures use native `.cmd` files on Windows; added tests exercise argument vector forwarding, cwd preservation, and executable/work paths with spaces. No Python provisioning, installers, or packaging changes are included in this sub-milestone. Linux full `go test ./... -count=1` passed locally after a cancellation-event delivery race was reproduced and fixed (100 race-enabled repetitions passed); four-target Go cross-compilation passed. Rust/cargo is unavailable locally, so no RTK native build evidence exists yet. First native CI run #48876340153 verified Linux end-to-end but exposed follow-ups: both macOS jobs showed the temporary cwd symlink alias in an exact-path fixture assertion (assertion now checks the meaningful spaced suffix); Windows RTK fixture output included cmd.exe line endings (fixtures now avoid newline for compression payloads), and native Rust compilation exposed a missing direct Windows API dependency (`windows-sys`). Added that target-specific dependency with the Win32 feature set used by existing code. Re-run the complete native matrix before declaring 5.1 qualified.

**5.2 Cross-platform DDGS provisioning:** Implemented locally, awaiting native CI. `integrations/ddgs/setup.sh` discovers Python 3.10+ on the host (including the Windows `py -3` launcher), creates a target-local virtual environment using `bin/python` or `Scripts/python.exe`, and installs the pinned requirements lock. `PYTHON`, `FEATHERAGENT_DDGS_PYTHON`, and `FEATHERAGENT_DDGS_VENV` permit explicit interpreter/environment and paths with spaces. The root development setup treats DDGS as optional and warns instead of failing a core build. Runtime discovery supports Windows venv layout. Provisioning tests use a fake interpreter and never issue network requests; bridge integration tests use fixtures. No venv is committed/distributed. Native matrix verification remains pending.

**5.3 Windows AMD64 distribution:** Added a native Windows ZIP builder (`packaging/windows/build.ps1`) that emits precompiled Go and Rust executables, bundled skill payload, DDGS bridge/lock/provisioner, and FeatherAgent/RTK license and attribution notices. `install.ps1` installs to a user-local path (including paths with spaces), appends to user PATH without replacing existing entries, and preserves credentials/configuration/session data during upgrades. The user-facing install requires only PowerShell; no Go, Rust, Git Bash, or WSL. DDGS is opt-in and Python remains optional. No execution policy is changed. Uninstall instructions/script remove the matching user PATH entry and installed files. CI builds the actual archive on native Windows, installs/upgrades it in an isolated spaced path, checks packaged files, launches the executable, and uninstalls. macOS packaging remains out of scope. Linux and both macOS behavior retain the existing full Go test matrix.

**Resolution status:** the previous Windows RTK failures were traced to Unix shell scripts used as executable fixtures. The fixtures are now native Windows `.cmd` scripts, and lookup handles Windows extension/path conventions. Native CI now runs those tests rather than deferring failures. Do not mark 5.1 complete until the matrix succeeds.

### 6. Release qualification and documentation — planned

Run native automated suites and manual TUI/terminal smoke tests for all targets; verify each release archive, helper, installer, checksums, and first-run experience. Update supported-platform documentation only to match verified capabilities. Preserve Linux regression results. Do not release or bump version as part of this tracker.

## Acceptance principles

- No blanket test skips to achieve passing CI; every platform-specific test needs equivalent meaningful coverage.
- Cross-compilation is not runtime validation.
- Windows interactive PTY and RTK support across every target are release requirements.
- Linux behavior remains a regression gate throughout implementation.
- Prefer standard library/shared code and minimal dependencies where practical.


## Milestone 3 — native shell execution (complete)

Targeted native shell CI in run [#48810697396](https://github.com/ZianConradie/FeatherAgent/actions/runs/48810697396) passed on Linux AMD64, Windows AMD64, macOS AMD64, and macOS ARM64. Each job's `Targeted Milestone 3 shell tests` step succeeded. Full-suite steps remain enabled: Linux passed; Windows and macOS full suites failed on unrelated/deferred tests (M4 process cancellation on macOS, M5 RTK and TUI cleanup on Windows, plus separately tracked suite issues). Individual targeted step outcomes, not overall workflow status, are the M3 evidence.

Terminal foreground and background execution share the platform shell resolver. `FEATHERAGENT_SHELL` explicitly selects a shell; otherwise Windows prefers PowerShell 7 (`pwsh`) and falls back to Windows PowerShell, while Unix honors `SHELL` and then uses `/bin/sh`. MCP integrations continue to launch configured executables and argument vectors directly, never through this shell. The system prompt reports OS, selected shell and syntax, working-directory semantics, and exit-code reporting. PowerShell native executable exit status is propagated where available; PowerShell script errors follow the shell's native non-terminating-error behavior.

Portable fixtures cover shell selection, native PowerShell environment/working-directory behavior, paths with spaces, pipeline execution, stdout/stderr, and nonzero exit propagation. Local `go test ./internal/tools -count=1` and `./verify.sh` passed; Windows cross-target test-package compilation passed (compile-only, not runtime evidence). Native Windows PowerShell integration passed in #48760488309. macOS runs do not use PowerShell and show only deferred M4 failures in the current run. Still required: verify custom shell selection and all shell-specific launcher fixtures natively, and resolve any M3-specific findings before marking complete. Process-tree cancellation, PTY semantics, and RTK portability remain deferred to Milestones 4 and 5. No tests are disabled.

## Milestone 5.4 — native macOS distribution

Added native-host package builder `packaging/macos/build.sh`, producing distinct Intel
(AMD64) and Apple Silicon (ARM64) ZIPs with checksums, precompiled FeatherAgent and
RTK helpers, bundled skills (Go embedded), DDGS bridge/provisioning files, and
license notices. The user-local installer defaults to `~/.local` (override with
`FEATHERAGENT_PREFIX`), works with spaced paths, wires the runtime RTK/DDGS helpers,
and does not modify shell startup files or PATH. PATH guidance is printed instead.
DDGS provisioning remains optional. Upgrade preserves configuration, credentials,
sessions and memory; uninstall removes installed app payload (review guidance calls
out data stored inside that directory).

Native macOS CI now builds and tests both architecture packages, verifies checksums,
installs into spaced paths, launches the executable, checks upgrade preservation,
and uninstalls. Archives are unsigned/not notarized; Gatekeeper warnings or blocking
may occur. Documentation advises users not to weaken security controls, and the
installer does not strip quarantine or bypass Gatekeeper. Completion awaits successful
CI for both native macOS architectures and the retained Linux/Windows suites.

Milestone 5.4 native qualification passed: [workflow #48947070222](https://github.com/ZianConradie/FeatherAgent/actions/runs/48947070222) succeeded on Linux AMD64, Windows AMD64, macOS AMD64, and macOS ARM64; both native macOS package smoke-test steps passed.

## Milestone 5 — cross-platform distribution and packaging (complete)

Milestone 5.5 native qualification passed in [workflow #48953388947](https://github.com/ZianConradie/FeatherAgent/actions/runs/48953388947): Linux AMD64, Windows AMD64, macOS AMD64, and macOS ARM64 jobs all succeeded with the complete Go test suite retained. Linux package qualification includes an isolated spaced-prefix install, launch from outside the source tree, RTK compression, upgrade preservation, archive checks, and uninstall. Windows verifies packaged launch/install/upgrade/uninstall and RTK compression; both macOS architectures verify native executable architecture, archive contents/checksum, isolated install/launch/upgrade/uninstall and RTK compression. Bundled skills and DDGS provisioning files are checked, and Linux excludes host virtualenvs. Each matrix job uploads its package artifacts (30-day retention); these are CI artifacts, not releases.

## Milestone 5.5 — automated package verification (complete)

Latest verification: [workflow #48953388947](https://github.com/ZianConradie/FeatherAgent/actions/runs/48953388947) passed all four targets. Linux packaging reuses `pack-dist.sh`, preserving the existing Arch Linux install experience; Linux package verification now performs installation from the extracted archive into a spaced user-local prefix, runs outside the source tree, exercises the RTK helper, upgrades while preserving test credentials/sessions, and removes the installation. Native package checks confirm architecture and package payload on macOS, Windows and Linux. All jobs retain and pass the full Go test matrix.

Verified package artifacts (download the named artifact from each run's **Artifacts** section):
- [Windows AMD64 beta package](https://github.com/ZianConradie/FeatherAgent/actions/runs/48953388947) (`featheragent-windows-amd64`, includes SHA-256 sidecar)
- [Linux AMD64](https://github.com/ZianConradie/FeatherAgent/actions/runs/48953388947) (`featheragent-linux-amd64`)
- [macOS AMD64](https://github.com/ZianConradie/FeatherAgent/actions/runs/48953388947) (`featheragent-darwin-amd64`)
- [macOS ARM64](https://github.com/ZianConradie/FeatherAgent/actions/runs/48953388947) (`featheragent-darwin-arm64`)

Packages are temporary CI artifacts, not a release.

## Milestone 6.1 — automated release qualification (complete; manual qualification pending)

Focused security/lifecycle review confirmed the existing credential protections: Unix rejects group/world-readable credential files; Windows creates and validates a protected DACL for the current user and system administrators. Do not weaken these controls. Existing process cancellation, bounded output/spool cleanup, terminal context handling and ConPTY lifecycle coverage were reviewed; no confirmed release-blocking production defect was found. Linux's existing package/install path and complete Go suite remain qualification gates. Package CI tests actual native archives, checksums, architecture/payload, spaced-path install, launch, upgrade-preservation, helper execution and uninstall. The current evidence did not justify dependency removal or refactoring; preserve RTK compression/savings and existing stable prompt-prefix/token optimizations.

Latest complete native verification is workflow [#48954050997](https://github.com/ZianConradie/FeatherAgent/actions/runs/48954050997), passing all jobs on Linux AMD64, Windows AMD64, macOS AMD64 and macOS ARM64, with full Go suites and native packaging checks. Focused local `go test -race` passed for `internal/tools`, `internal/agent`, `internal/tui`, `internal/rtk`, `internal/web`, `internal/config` and `internal/usage`. Automated tests and package smoke tests do not establish interactive/manual behavior.

Manual Windows beta testing remains pending. Manual macOS testing is unavailable; macOS must remain **experimental** despite passing native CI. No manual testing is marked complete. Beta package downloads (temporary Actions artifacts, not releases) are linked from [run #48954050997](https://github.com/ZianConradie/FeatherAgent/actions/runs/48954050997): `featheragent-linux-amd64`, `featheragent-windows-amd64`, `featheragent-darwin-amd64`, and `featheragent-darwin-arm64`. Windows tester instructions and reporting template: [BETA_TESTING.md](BETA_TESTING.md). Draft notes: [RELEASE_NOTES_v0.3.0.md](RELEASE_NOTES_v0.3.0.md).


### Windows beta artifact packaging correction

Windows testers identified that the prior downloadable artifact omitted the installer/uninstaller scripts. Commit `384aad2` places those scripts and the PowerShell DDGS provisioner inside the Windows ZIP, and fixes PowerShell 5.1-incompatible null conditional syntax. Windows native CI now extracts the actual final archive, runs script parser checks under both Windows PowerShell 5.1 (`powershell.exe`) and PowerShell 7 (`pwsh.exe`), and performs install/upgrade/launch/uninstall solely using the extracted package scripts and uploaded ZIP/checksum files. The native matrix, including this artifact-only test, passed in [run #48964672461](https://github.com/ZianConradie/FeatherAgent/actions/runs/48964672461). Download the newly verified `featheragent-windows-amd64` artifact from that run; older artifacts do not contain the fix.
