# FeatherAgent v0.7.0 release qualification

## Scope and status

Implementation commit `82a9f7471dc20294d9dc71e84e3ff95b7015ea74` passed the [native qualification run](https://github.com/ZianConradie/FeatherAgent/actions/runs/51069311879). The documentation-only commit is identified by `git log -1 --format=%H -- RELEASE_QUALIFICATION_V0.7.0.md` after checkout. Its native run is required before release approval.

Linux AMD64 and Windows AMD64 are supported. macOS AMD64 and ARM64 remain experimental. Automated packaging and terminal checks do not establish interactive desktop qualification. The maintainer-reported v0.6.x interactive Linux and Windows checks remain the latest manual qualification.

No tag, release, merge or distribution publication was performed.

## Implementation and audit

FeatherAgent v0.7.0 embeds FeatherBrowser v0.1.0 from upstream commit `9ec6349e716a1b5a1adfb219870771b936076278`. The production package comparison confirmed the documented application-facing adaptations, including the versioned user agent. The runtime registers `web_search`, `web_extract`, `web_fetch`, `web_browse`, `web_crawl`, `web_recall` and `web_capabilities`. Tests cover schemas, provenance, cancellation, permissions, session isolation and cleanup, compatibility fetch, bounded output, offline and private-network rejection.

The audit corrected missing model-facing argument schemas and bounded browse change/removal lists and compact recall output. Browse interactions and cache clearing require permission. Browser controls are application-level and do not guarantee OS-level network isolation. Fetched content is untrusted.

Native packaging checks exposed an upgrade failure path that could lose user data on macOS and Windows. Installers now leave user-owned paths in place during replacement, and Windows rejects reserved paths in an archive. A regression test exercises macOS copy failure. The qualification workflow also verifies real published v0.6.0 archives and exercises fresh installs, upgrades, uninstalls and external configuration preservation. Linux PTY tests now wait for rendered completion, and history fixtures avoid repeated recovery scans without changing their 1,200-record content. Windows source checkout uses LF for Go formatting and shell scripts.

Native scanning identified standard-library vulnerabilities when CI selected Go 1.27.4. The minimum Go version is now 1.27.5, which includes the fixes. No vulnerability findings were suppressed.

## Local verification

Linux AMD64 with Go 1.27.5, Node 26.15.0, npm 12.2.3 and Rust 1.100.1.

| Check | Result |
|---|---|
| gofmt, go mod verify, go vet, go build | Pass |
| go test -count=1 ./... | Pass |
| go test -race -count=1 ./... | Pass |
| govulncheck v1.11.0 | No vulnerabilities found |
| Frontend checks and production build | Pass |
| Frontend tests | 88 passed |
| npm audit | 0 vulnerabilities |
| git diff --check | Pass |
| Linux archive and SHA-256 verification | Pass |
| Published v0.6.0 Linux installer, upgrade, uninstall | Pass |
| Linux full, terminal, desktop routing/headless error, headless smoke | Pass |

The separate local Linux archive was built before the final toolchain pin. The native artifacts below were built from the exact implementation commit.

## Native qualification

[Run 51069311879](https://github.com/ZianConradie/FeatherAgent/actions/runs/51069311879) completed successfully against `82a9f7471dc20294d9dc71e84e3ff95b7015ea74`.

| Native target | Formatting, modules, vet, build | Tests and race | Vulnerability scan | Frontend | Archive install, upgrade, uninstall |
|---|---|---|---|---|---|
| Linux AMD64 | Pass | Pass | Pass | Pass | Pass |
| Windows AMD64 | Pass | Pass | Pass | Pass | Pass |
| macOS AMD64 | Pass | Pass | Pass | Pass | Pass |
| macOS ARM64 | Pass | Pass | Pass | Pass | Pass |

The workflow checks native architecture, builds the RTK companion, checks package notices and embedded FeatherBrowser licensing, and verifies the pinned SHA-256 of each published v0.6.0 archive before installing it. Windows checks both PowerShell editions. Installations use isolated paths. Uninstall preserves external user configuration. Data inside the installation directory is removed on uninstall and should be backed up.

## Candidate distribution checksums

These archives were built and tested in the native run above. They were not published or uploaded as distribution artifacts. Checksums apply to those specific build outputs and can change when rebuilt.

| Filename | SHA-256 |
|---|---|
| featheragent-linux-amd64.tar.gz | `09b09edafd60243944119ed849ead9c238f46974cc774ce78d97f70ce19ca648` |
| FeatherAgent-windows-amd64.zip | `e153e95f9141a155b1d93d12786a30a41ac559f22f200004245219276406984b` |
| featheragent-darwin-amd64.zip | `95eaf5ee34203bc1eadb5d8bfbe8bc46f7f8b59befd626262295943e2505a823` |
| featheragent-darwin-arm64.zip | `ee6dc95973d34e101d529c2e1107b74410451319fc67e9165412efc741ea3119` |

## Remaining limitations

- No paid-provider or live-provider validation was performed. Public search providers can rate-limit requests.
- Chromium is optional and not bundled. Native Windows/macOS interactive browser qualification remains outstanding.
- Document parsing lacks process isolation. SQLite quotas are logical, and crawl pause/resume and background jobs are process-local.
- macOS interactive desktop qualification remains outstanding. Windows and macOS packages are unsigned.
- The release candidates were tested as built archives. Public download and installation of a v0.7.0 release remain untested because publication is awaiting approval.
