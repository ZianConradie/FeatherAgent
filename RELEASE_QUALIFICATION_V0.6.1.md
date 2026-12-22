# FeatherAgent v0.6.1 release qualification

## Scope and status

Qualifies the v0.6.1 release candidate on branch `v0.6.1-windows-qualification`, based on the v0.6.0 code plus the native Windows fixes in commits `08ee5cb` and `bf4fe38`. v0.6.1 adds no new features and does not begin v0.7.0. No paid provider requests, live DDGS searches, merge to `main`, release tag or publication were performed.

- **Windows AMD64 — supported.** Promoted from beta. Native automated qualification passed, and the maintainer completed the interactive Windows TUI, gateway, desktop GUI, headless and uninstall checklist on Windows 11 Pro AMD64 on December 21, 2026. The installer requires a process-scoped `RemoteSigned` execution policy, which is now documented in the release notes, README and Windows package instructions.
- **Linux AMD64 — supported.** Retained supported status. v0.6.0 passed automated Linux checks and maintainer-reported manual Linux TUI/desktop checks on Arch Linux GNOME/Wayland; v0.6.1 passed the native Linux CI target.
- **macOS AMD64 and ARM64 — experimental.** Retained experimental status. Native automated builds and tests pass, but interactive manual macOS qualification remains unavailable and is not claimed.

Automated native CI is not interactive manual qualification. This qualification does not claim live-provider or live DDGS search validation.

## Changes in this release candidate

- Version references aligned to `v0.6.1`: application version, frontend package metadata, Linux smoke checks and packaging tests.
- Windows AMD64 promoted from beta to supported in the README, release notes, changelog, cross-platform tracker, Windows package README and testing instructions.
- Added `RELEASE_NOTES_v0.6.1.md` and the v0.6.1 changelog entry documenting all Windows compatibility fixes and the installer execution-policy requirement.
- Fixed seven pre-existing `gofmt` alignment issues in `internal/cacheeconomics`, `internal/contextengine` and `internal/runtimebuild` that the verification formatting gate reported. These are formatting-only changes.
- No production behavior changed after the manual qualification artifact except the version string, documentation and formatting-only code alignment.

## Windows compatibility fixes documented

1. Windows PowerShell 5.1 parameter defaults evaluated `$PSScriptRoot` too early in `packaging/windows/build.ps1` and `packaging/windows/setup-ddgs.ps1`.
2. Windows PowerShell 5.1 mangled embedded double quotes in the DDGS Python verification command; verification now checks the exit status.
3. A gateway started from a Windows TUI could terminate when the launching console closed; the gateway now starts detached with `DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP`.
4. Filesystem and skills resolution now reject junction/reparse-point escapes, including linked skills roots and project/global ancestors.
5. Background terminal commands now attach descendants to the Windows job object and perform cancel/wait/cleanup on `kill` and process-manager shutdown.
6. Stale gateway identity files left by Windows `TerminateProcess` are cleaned up, and a recycled PID is no longer mistaken for a live or nested gateway.
7. Platform-specific integration, benchmark, filesystem, terminal, RTK and sandbox tests now use native Windows PowerShell fixtures without skipping Windows coverage.

Earlier v0.6.0 Windows fixes remain in place: archive handle release, path canonicalization, native Windows credential ACLs, directory-sync handling, ConPTY terminals, Windows `.exe` RTK resolution and native Windows packaging. Full details and regression coverage are in [RELEASE_QUALIFICATION_V0.6.0.md](RELEASE_QUALIFICATION_V0.6.0.md) and [RELEASE_NOTES_v0.6.1.md](RELEASE_NOTES_v0.6.1.md).

## Maintainer-reported manual Windows qualification

The maintainer completed the interactive Windows checklist on December 21, 2026 on Windows 11 Pro AMD64 against the checksummed artifact built from commit `bf4fe38` (artifact SHA-256 `182e31943458fb3641197742bad3bf79966b90d38edb7f84c8b8fa26417f865b`). The results are maintainer-reported and are separate from the agent-run automated checks.

| Manual check | Result |
|---|---|
| Final artifact SHA-256 verification | Passed |
| Isolated installation, CLI help and version checks | Passed |
| RTK version verification | Passed (`feather-rtk 0.1.0`) |
| Demo TUI | Passed |
| Mock TUI | Passed |
| Live gateway TUI with localhost-only configuration | Passed; no provider request made |
| Gateway survival after complete PowerShell closure | Passed; gateway remained running with PID `29568` |
| Gateway shutdown and process termination | Passed |
| Desktop GUI interaction, reconnection and session persistence | Passed |
| Headless mock execution and session persistence | Passed |
| Uninstallation | Passed |
| Optional manual DDGS provisioning | Skipped because automated provisioning passed |
| Live provider and live DDGS search validation | Not performed and not claimed |

The maintainer reported that the installer required a process-scoped `RemoteSigned` execution policy. This requirement is documented in [RELEASE_NOTES_v0.6.1.md](RELEASE_NOTES_v0.6.1.md), [README.md](README.md), [packaging/windows/README.md](packaging/windows/README.md) and [BETA_TESTING.md](BETA_TESTING.md). The installer and packaged scripts do not change machine or user execution policy.

## Automated verification (agent-run, v0.6.1)

Environment: Windows 11 Pro AMD64 (`10.0.26300`), Go 1.27.5 windows/amd64, Windows PowerShell 5.1, Node/npm, Rust 1.100.1 and winlibs MinGW. PowerShell 7 (`pwsh`) is not installed locally; PowerShell 7 coverage depends on native CI.

| Gate | Result |
|---|---|
| `gofmt` formatting gate | Passed. The local checkout uses CRLF line endings, so the gate was run on LF-normalized copies of all tracked Go files; no files needed formatting after the seven alignment fixes. Git stores LF, so native CI formatting checks use the committed files. |
| `go vet ./...` | Passed |
| `go build ./...` | Passed |
| `go test -count=1 ./...` | Passed; all packages, 0 failures |
| `go test -race -count=1 ./...` | Passed; all packages, 0 failures, no data races |
| `git diff --check` | Passed |
| Frontend `npm test -- --run` | Passed; 88 tests in 2 files |
| Frontend `npm run check` | Passed; 0 errors, 0 warnings |
| Frontend `npm run build` | Passed; 218 modules transformed |
| Native Windows RTK build (`cargo build --release --locked`) | Passed; `feather-rtk 0.1.0` |
| Native Windows ZIP build (`packaging/windows/build.ps1`) | Passed; new archive and SHA-256 sidecar created |
| `packaging/windows/verify-package.ps1` | Passed against the new artifact; payload, install, launch/help, upgrade data preservation, unchanged user PATH with `-NoPath`, and uninstall |
| Extracted final artifact checks | Passed; `featheragent.exe --version` reports `v0.6.1`, `feather-rtk.exe --version` reports `feather-rtk 0.1.0`, and the package contains `RELEASE_NOTES_v0.6.1.md`, the v0.6.1 changelog and updated README |

### Final Windows AMD64 artifact

- Path: `C:\Users\zianc\AppData\Local\Temp\opencode\windows-qualification\v0.6.1\Feather Agent Distribution\FeatherAgent-windows-amd64.zip`
- Size: `15,240,561` bytes
- SHA-256: `4ccfdd22d5375ab23484db8573ce2ad737a256622ee0bb4311858945c015cc97`
- Sidecar: matching `FeatherAgent-windows-amd64.zip.sha256`

### Prior detailed automated qualification

The full native Windows automated qualification on the same code (commit `bf4fe38`) passed `1,021` test/subtest checks (`910` top-level tests, `31` test-bearing packages of `41` listed packages, `20` platform-specific skips, `0` failures) in both standard and race suites, plus `go vet`, frontend tests/checks/build, native RTK build, `verify-package.ps1`, artifact install/upgrade/uninstall, DDGS provisioning and isolated Full, Terminal, Desktop and Headless mode checks against artifact SHA-256 `182e31943458fb3641197742bad3bf79966b90d38edb7f84c8b8fa26417f865b`. The v0.6.1 rebuild changed only the version string, documentation, formatting alignment and version-aligned tests; the new artifact was verified for checksum, package contents, version and RTK, install/help/upgrade-preservation/uninstall. Full evidence is retained in [RELEASE_QUALIFICATION_V0.6.0.md](RELEASE_QUALIFICATION_V0.6.0.md).

## Native cross-platform CI

Native CI runs `.github/workflows/cross-platform.yml` on Linux AMD64, Windows AMD64, macOS AMD64 and macOS ARM64 for pushes and pull requests. CI status represents automated build, packaging, integration and Go test suite checks only; it is not interactive manual qualification.

- Workflow run: [50779899537](https://github.com/ZianConradie/FeatherAgent/actions/runs/50779899537) — **passed**
- Commit: `564765ea7fc1ee2b4144a80c520e9ee5e486bc3b`
- Result: All four native jobs completed with conclusion `success`: Linux AMD64, Windows AMD64, macOS AMD64 and macOS ARM64. No CI failure required resolution.
- Follow-up: this qualification record was updated in a documentation-only commit after the run; no code, packaging input or platform label changed.

## Remaining limitations and unverified areas

- **No live-provider validation.** No paid provider calls were made. Live-provider behavior, billing, cache hits, latency and semantic quality remain unverified.
- **No live DDGS search validation.** Provisioning and local HTML extraction passed automated checks; live search was not tested. Optional manual DDGS provisioning was skipped. The non-blocking `PySocks` warning remains.
- **PowerShell 7** is not installed locally; styled/parse checks for PowerShell 7 depend on native CI.
- **macOS AMD64 and ARM64** remain experimental; interactive manual macOS qualification is unavailable.
- **Windows service manager:** No native Windows service-manager integration is implemented or tested; the supported lifecycle is `gateway start|stop|restart|status`.
- Windows and macOS packages are unsigned. Users must not bypass security warnings or weaken security controls.
- Subagents share a working tree; concurrent same-file edits still need coordination.

## Release readiness

The v0.6.1 release candidate is ready for maintainer review after the final native cross-platform CI run passes. Windows AMD64 is promoted to supported based on native automated qualification and maintainer-reported interactive manual qualification. Linux AMD64 remains supported. macOS AMD64/ARM64 remain experimental. No release tag, publication, merge to `main`, version bump beyond v0.6.1, live-provider validation or live DDGS search validation is included.
