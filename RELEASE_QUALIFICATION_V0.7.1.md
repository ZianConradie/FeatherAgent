# FeatherAgent v0.7.1 release qualification

## Scope and status

FeatherAgent v0.7.1 contains the completed Issue #7 fix: make MCP integration discovery lazy on demand. The qualified implementation is the merge of PR #12 at commit `85dff3235c572676a2dd03f266d29f1d08b73774`, plus release-version and release-documentation preparation. Issue #8 and unrelated changes are not included.

Linux AMD64, Windows AMD64, macOS AMD64 and macOS ARM64 all passed native qualification on the release preparation commit `1044f48fe53ad014747c1377524d9291075f45a1` in [run 51310534635](https://github.com/ZianConradie/FeatherAgent/actions/runs/51310534635). The macOS ARM64 job was rerun after GitHub-hosted macOS arm64 runners were temporarily unavailable; the job passed once a runner was assigned. Its successful job is recorded under attempt 5 of the same run.

## Release changes verified

- Ordinary system prompts no longer include the configured MCP integration index.
- `load_tool` with no name lists enabled MCP integrations without connecting to servers.
- `load_tool` with a name lazily connects, discovers server tools and registers turn-scoped dynamic tools.
- Disabled integrations are filtered from discovery and rejected at load time without connecting.
- Concurrent loads for the same integration are rejected instead of creating duplicate sessions or tools.
- Disabling an integration during authorization or connection aborts the load, closes the session and prevents late registration or retained loaded state.
- Token benchmark prompt composition and documentation reflect lazy MCP discovery.
- Release version metadata is aligned to v0.7.1, including the application, frontend package metadata and embedded FeatherBrowser user agent.
- Upgrade qualification covers published v0.6.0, v0.6.1 and v0.7.0 distributions.

## Local verification

Linux AMD64 with Go 1.27.5, Node 26.15.0, npm 12.2.3 and Rust 1.100.1.

| Check | Result |
|---|---|
| gofmt, git diff --check, go mod verify, go vet, go build | Pass |
| go test -count=1 ./... | Pass |
| go test -race -count=1 ./... | Pass |
| govulncheck v1.11.0 | No vulnerabilities found |
| Frontend check, tests and production build | Pass |
| Frontend tests | 88 passed |
| npm audit --audit-level=high | 0 vulnerabilities |
| Linux archive build and SHA-256 verification | Pass |
| Linux package smoke test | Pass |
| Installed Full, Terminal, Desktop routing/headless and Headless mode checks | Pass |
| Upgrade from published v0.6.0 Linux archive | Pass |
| Upgrade from published v0.6.1 Linux archive | Pass |
| Upgrade from published v0.7.0 Linux archive | Pass |

Local Linux candidate SHA-256 from `packaging/build-linux.sh`: `43ae1c999e73cb9c31c5bddd55a829fa8e6fc0f5fc5c31959f0dcff018759181` (`featheragent-linux-amd64.tar.gz`). Official release artifacts are rebuilt and checksummed from the tagged commit by CI.

## Native qualification

[Run 51310534635](https://github.com/ZianConradie/FeatherAgent/actions/runs/51310534635) completed successfully against `1044f48fe53ad014747c1377524d9291075f45a1`.

| Native target | Formatting, modules, vet, build | Tests and race | Vulnerability scan | Frontend | Package install/upgrade/uninstall |
|---|---|---|---|---|---|
| Linux AMD64 | Pass | Pass | Pass | Pass | Pass |
| Windows AMD64 | Pass | Pass | Pass | Pass | Pass |
| macOS AMD64 | Pass | Pass | Pass | Pass | Pass |
| macOS ARM64 | Pass | Pass | Pass | Pass | Pass |

Each native job verifies its runner OS/architecture, builds the RTK companion, checks package notices and embedded FeatherBrowser licensing, runs package installation and uninstall checks, and verifies upgrades from published v0.6.0, v0.6.1 and v0.7.0 archives with pinned SHA-256 digests. Windows checks both Windows PowerShell 5.1 and PowerShell Core where applicable.

## Remaining limitations

- No paid-provider or live-provider validation was performed.
- Platform classifications are unchanged: Linux AMD64 and Windows AMD64 are supported; macOS AMD64 and ARM64 remain experimental. No new interactive manual macOS qualification is claimed.
- Windows and macOS packages are unsigned.
- The release artifacts are built and staged by the tagged release CI job and are published with SHA-256 checksum sidecars.
