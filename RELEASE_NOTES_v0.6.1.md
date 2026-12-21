# FeatherAgent v0.6.1 — Windows Qualification Release

FeatherAgent v0.6.1 promotes Windows AMD64 to **supported** after native automated qualification and maintainer-reported interactive manual qualification. It contains Windows compatibility and reliability fixes, documentation and packaging updates, and version alignment. It adds no new features and does not begin v0.7.0.

## Highlights

- **Windows AMD64 promoted to supported.** The maintainer completed the interactive Windows TUI, gateway, desktop GUI, headless and uninstall checklist on Windows 11 Pro AMD64 on December 21, 2026 against the checksummed Windows artifact. Windows AMD64 is no longer beta.
- **Windows installer execution policy documented.** The Windows installer requires a process-scoped `RemoteSigned` execution policy (or an approved equivalent). The installer does not change machine or user execution policy. See the installer section below.
- **Windows compatibility fixes.** Background terminal descendants, skills root/ancestor junction escapes, stale gateway identity files on reused PIDs, gateway detachment from the launching console, PowerShell 5.1 script defaults and DDGS quoting were found and fixed on Windows, with regression coverage.
- **Version alignment.** Application and frontend package metadata report `v0.6.1`. Gateway protocol `v1` compatibility and existing v0.6.0/v0.5.0 session data remain unchanged.

## Platform support

- **Linux AMD64 — supported.** Desktop mode requires GTK4, WebKitGTK 6 and a graphical session. Automated checks and maintainer-reported manual Linux TUI/desktop checks passed for v0.6.0; v0.6.1 was verified with the native Linux CI target.
- **Windows AMD64 — supported.** Desktop mode requires Microsoft Edge WebView2 (normally present on current Windows). Interactive manual qualification was completed by the maintainer on Windows 11 Pro AMD64 on December 21, 2026. The package is unsigned; do not bypass security warnings or weaken system security controls.
- **macOS AMD64 and ARM64 — experimental.** Native automated build and package checks exist, but interactive manual macOS qualification remains unavailable. macOS stays experimental.

Automated CI is not a substitute for interactive manual testing. Only Linux and Windows have maintainer-reported interactive manual qualification.

## Windows installer: execution policy requirement

On a default-restricted Windows PowerShell configuration, the installer scripts require a process-scoped `RemoteSigned` execution policy. Run one of these from the extracted `FeatherAgent` folder:

```powershell
Set-ExecutionPolicy -Scope Process -ExecutionPolicy RemoteSigned
.\install.ps1
```

or:

```powershell
powershell -NoProfile -ExecutionPolicy RemoteSigned -File .\install.ps1
```

This changes only the current PowerShell process. It does not change the `LocalMachine` or `CurrentUser` policy and does not need administrator access. Follow your organization's approved process if local policy blocks scripts. Do not weaken machine-wide security settings. The installer and the built scripts do not themselves modify execution policy.

## Windows compatibility fixes

- **PowerShell 5.1 parameter defaults:** `packaging/windows/build.ps1` and `packaging/windows/setup-ddgs.ps1` evaluated `$PSScriptRoot` inside `param()` defaults, which Windows PowerShell 5.1 leaves empty. Defaults now resolve in the script body. Regression coverage checks all packaged Windows scripts and runs `setup-ddgs.ps1` with its default `VenvPath`.
- **PowerShell 5.1 DDGS verification quoting:** `setup-ddgs.ps1` passed Python `-c` code containing embedded double quotes through a single-quoted native argument, which Windows PowerShell 5.1 mangled. The command now uses a double-quoted string with single quotes inside and checks the verification exit status.
- **Gateway survival after console closure:** A gateway started from a Windows TUI inherited the client console or job and could terminate when the terminal closed. The Windows gateway now starts detached (`DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP`), and the native check confirms the gateway remains running after the TUI exits and stops only on `gateway stop`.
- **Junction and reparse-point escapes:** Filesystem and skills resolution now reject reparse points and links that could escape the skill, workspace, root or ancestor directory on Windows, including a linked skills root or project/global ancestor. Regression tests cover reads, listings, mutations and process-level path resolution.
- **Background terminal descendant cleanup:** Background terminal commands now use the same Windows job-object lifecycle hook as foreground commands, so `kill` and process-manager cleanup stop child processes instead of leaving them running. Real Windows child-process regression tests verify completion markers are not created after cleanup.
- **Stale gateway identity files and reused PIDs:** Windows gateway stop uses `TerminateProcess`, so deferred identity cleanup could leave `%TEMP%\featheragent-gateway-<pid>.identity` files behind and a recycled PID could be mistaken for a live or nested gateway. Stop, stale-metadata cleanup and confirmed-dead cleanup now remove the matching identity file, and the gateway verifies the in-process service before refusing a nested start.
- **Native Windows test fixtures:** Integration, benchmark, filesystem, terminal, RTK and sandbox fixtures use native Windows PowerShell commands and Windows path/ACL behavior without skipping Windows coverage. No test was weakened or made Linux-only to obtain a pass.

Earlier v0.6.0 Windows compatibility changes remain in place: archive handle release on each append/compaction, canonical test path handling, native Windows credential ACLs, directory-sync handling, ConPTY terminal support, Windows `.exe` RTK resolution and native Windows packaging.

## Compatibility and upgrade

- The gateway transport remains protocol `v1`. Upgrade clients and gateway together when either side reports an incompatible build.
- Existing v0.5.0 and v0.6.0 sessions remain readable without destructive migration.
- Reinstalling the Windows package preserves existing configuration, credentials, sessions, memories and usage data. Uninstall removes the install directory and its matching user `PATH` entry; back up data stored inside the install directory first.
- No paid provider calls, live DDGS searches, release tags or publications were part of v0.6.1 qualification.

## Verification status

- Native Windows AMD64 automated qualification passed on the final code: Go suite, race suite, `go vet`, frontend tests/checks/build, native RTK build, package verification, installer install/upgrade/uninstall, DDGS provisioning, and isolated Full, Terminal, Desktop and Headless package checks.
- Maintainer-reported interactive Windows qualification passed on December 21, 2026: artifact SHA-256 verification, isolated installation, CLI help/version, RTK version, demo and mock TUI, live gateway TUI with localhost-only configuration, gateway survival after PowerShell closure (retained PID 29568), gateway shutdown and termination, desktop GUI interaction/reconnection/session persistence, headless mock execution/session persistence, and uninstallation. Optional manual DDGS provisioning and live DDGS search were skipped because automated provisioning passed.
- The maintainer ran the installer with a process-scoped `RemoteSigned` execution policy, which is now documented above.
- Native cross-platform CI runs on Linux AMD64, Windows AMD64, macOS AMD64 and macOS ARM64 using the workflow in `.github/workflows/cross-platform.yml`. Native CI is automated qualification only.
- See [RELEASE_QUALIFICATION_V0.6.1.md](RELEASE_QUALIFICATION_V0.6.1.md) for full evidence, the rebuilt artifact path and its SHA-256 checksum, and [CHANGELOG.md](CHANGELOG.md) for the change summary.

## Known limitations

- **No live-provider validation.** No paid provider requests were made. Live-provider behavior, provider cache behavior, billed cost and semantic model quality remain unverified.
- **No live DDGS search validation.** DDGS provisioning and local HTML extraction passed automated checks; live DDGS search was not tested. Optional manual DDGS provisioning was skipped. The non-blocking `PySocks` warning during provisioning remains.
- **PowerShell 7:** Windows PowerShell 5.1 parsing and execution passed locally; PowerShell 7 coverage depends on native CI.
- **Windows service manager:** No native Windows service-manager integration is implemented or tested; the supported lifecycle is `gateway start|stop|restart|status`.
- **macOS:** Automated native builds and tests do not replace interactive manual qualification. macOS remains experimental.
- **Unsigned package:** Windows and macOS packages are unsigned. Do not disable security controls.
- **Subagents:** Workers share a working tree; concurrent same-file edits still need coordination.
- **Benchmarks:** Scripted benchmark estimates are not billed provider usage, cache-hit measurements or general savings claims.
